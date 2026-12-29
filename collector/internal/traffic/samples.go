package traffic

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"time"
)

var Beijing = time.FixedZone("CST", 8*3600)

const (
	LiveInterval = 5 * time.Minute
	MinInterval  = LiveInterval - time.Minute
	maxInterval  = time.Hour + time.Minute
)

func LastSample(ctx context.Context, db *sql.DB) (time.Time, error) {
	var stamp sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT max(stamp) FROM samples").Scan(&stamp); err != nil || !stamp.Valid {
		return time.Time{}, err
	}
	return time.Unix(stamp.Int64, 0), nil
}

const sampleSchema = `
CREATE TABLE IF NOT EXISTS baseline(id INTEGER PRIMARY KEY CHECK (id=1), stamp INTEGER NOT NULL, body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS missing_counters(row_key TEXT PRIMARY KEY) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS samples(stamp INTEGER PRIMARY KEY, start INTEGER NOT NULL, kind TEXT NOT NULL, tx INTEGER, rx INTEGER);
CREATE TABLE IF NOT EXISTS usage(stamp INTEGER NOT NULL,id TEXT NOT NULL,mac TEXT NOT NULL,ips TEXT NOT NULL,tx INTEGER NOT NULL,rx INTEGER NOT NULL,conns INTEGER NOT NULL,PRIMARY KEY(stamp,id));
CREATE TABLE IF NOT EXISTS daily(day TEXT NOT NULL,id TEXT NOT NULL,mac TEXT NOT NULL,ips TEXT NOT NULL,tx INTEGER NOT NULL,rx INTEGER NOT NULL,conns INTEGER NOT NULL,PRIMARY KEY(day,id));
CREATE TABLE IF NOT EXISTS coverage(day TEXT PRIMARY KEY, measured INTEGER NOT NULL, missed INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS coverage_seconds(day TEXT PRIMARY KEY, seconds INTEGER NOT NULL);`

// Keep one raw baseline. No sample or roll-up can survive without the matching
// baseline commit. Never divide a long observation into synthetic readings.
func Capture(ctx context.Context, db *sql.DB, stamp time.Time, body []byte, cidrs []*net.IPNet, retention int) error {
	return capture(ctx, db, stamp, body, cidrs, retention, nil)
}

// CaptureWithRates keeps verified zero deltas in memory only. The sparse
// usage tables must not grow with every idle device in the monthly CSV.
func CaptureWithRates(ctx context.Context, db *sql.DB, stamp time.Time, body []byte, cidrs []*net.IPNet, retention int) (map[string]*ClientRate, error) {
	rates := make(map[string]*ClientRate)
	if err := capture(ctx, db, stamp, body, cidrs, retention, rates); err != nil {
		return nil, err
	}
	return rates, nil
}

func capture(ctx context.Context, db *sql.DB, stamp time.Time, body []byte, cidrs []*net.IPNet, retention int, rates map[string]*ClientRate) error {
	if retention < 1 || retention > 366 {
		return ErrRange
	}
	now := stamp.Truncate(time.Second).In(Beijing)
	day := now.Format(time.DateOnly)
	cur, err := parseCSV(bytes.NewReader(body), 0, cidrs)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var prev []byte
	var start int64
	err = tx.QueryRowContext(ctx, "SELECT stamp,body FROM baseline WHERE id=1").Scan(&start, &prev)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	kind := "baseline"
	var up, down *uint64
	g := groups{}
	if len(prev) > 0 {
		before := time.Unix(start, 0).In(Beijing)
		elapsed := now.Sub(before)
		if now.Unix() <= start {
			return errors.New("non-monotonic capture")
		}
		// A sample ending exactly at midnight belongs to the previous day,
		// unless nlbwmon may have switched its monthly source in the meantime.
		if now.Hour() == 0 && now.Minute() == 0 && now.Second() == 0 && before.Month() == now.Month() && elapsed <= maxInterval {
			day = before.Format(time.DateOnly)
		}
		kind = "gap"
		if before.Month() != now.Month() || before.Year() != now.Year() {
			if _, err := tx.ExecContext(ctx, "DELETE FROM missing_counters"); err != nil {
				return err
			}
		} else {
			prior, err := parseCSV(bytes.NewReader(prev), 0, cidrs)
			if err != nil {
				return err
			}
			invalid, err := changedDevices(ctx, tx, prior, cur)
			if err != nil {
				return err
			}
			if elapsed >= MinInterval && elapsed <= maxInterval && before.Format(time.DateOnly) == day {
				var rows []raw
				rows, kind = liveDifference(prior, cur, invalid)
				if len(rows) != 0 {
					// liveDifference removed all devices with discontinuities.
					if rates != nil {
						for key, old := range prior {
							if _, ok := cur[key]; ok && validMAC(old.mac) && rates[old.mac] == nil {
								rates[old.mac] = recentRate(start, now.Unix(), 0, 0)
							}
						}
					}
					up = new(uint64)
					down = new(uint64)
					for _, r := range rows {
						g.add(r)
						*up += r.tx
						*down += r.rx
					}
				}
			}
		}
	}
	if kind != "stale" {
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO baseline VALUES(1,?,?)", now.Unix(), body); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO samples VALUES(?,?,?,?,?)", now.Unix(), start, kind, up, down); err != nil {
		return err
	}
	for _, d := range g.devices(Names{}) {
		if rates != nil && validMAC(d.MAC) {
			rates[d.MAC] = recentRate(start, now.Unix(), d.TX, d.RX)
		}
		ips, _ := json.Marshal(d.IPs)
		if _, err = tx.ExecContext(ctx, "INSERT INTO usage VALUES(?,?,?,?,?,?,?)", now.Unix(), d.ID, d.MAC, string(ips), d.TX, d.RX, d.Conns); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO daily VALUES(?,?,?,?,?,?,?) ON CONFLICT(day,id) DO UPDATE SET tx=tx+excluded.tx,rx=rx+excluded.rx,conns=conns+excluded.conns,ips=excluded.ips`, day, d.ID, d.MAC, string(ips), d.TX, d.RX, d.Conns); err != nil {
			return err
		}
	}
	measured := 0
	if up != nil {
		measured = 1
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO coverage VALUES(?,?,?) ON CONFLICT(day) DO UPDATE SET measured=measured+excluded.measured,missed=missed+excluded.missed`, day, measured, 1-measured); err != nil {
		return err
	}
	if kind == "sample" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO coverage_seconds VALUES(?,?) ON CONFLICT(day) DO UPDATE SET seconds=seconds+excluded.seconds`, day, now.Unix()-start); err != nil {
			return err
		}
	}
	cutoff := now.AddDate(0, 0, -retention).Unix()
	for _, q := range []string{"DELETE FROM usage WHERE stamp<?", "DELETE FROM samples WHERE stamp<?"} {
		if _, err = tx.ExecContext(ctx, q, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClientRate is scoped to one source and one measured interval (Unix ms).
type ClientRate struct {
	Start  int64    `json:"start"`
	End    int64    `json:"end"`
	TxMbps *float64 `json:"txMbps,omitempty"`
	RxMbps *float64 `json:"rxMbps,omitempty"`
}

func recentRate(start, end int64, up, down uint64) *ClientRate {
	bitsPerMbps := 1e6 * float64(end-start)
	tx, rx := float64(up)*8/bitsPerMbps, float64(down)*8/bitsPerMbps
	return &ClientRate{Start: start * 1000, End: end * 1000, TxMbps: &tx, RxMbps: &rx}
}

// LatestClientRates only reads the most recent capture, including when that
// capture is a gap. Missing usage rows are not evidence of zero traffic.
func LatestClientRates(ctx context.Context, db *sql.DB) (map[string]*ClientRate, error) {
	rows, err := db.QueryContext(ctx, `SELECT start,stamp,mac,u.tx,u.rx FROM samples s JOIN usage u USING(stamp)
 WHERE stamp=(SELECT max(stamp) FROM samples) AND kind IN ('sample','incomplete') AND mac<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*ClientRate)
	for rows.Next() {
		var start, end int64
		var mac string
		var up, down uint64
		if err := rows.Scan(&start, &end, &mac, &up, &down); err != nil {
			return nil, err
		}
		elapsed := end - start
		if !validMAC(mac) || elapsed < int64(MinInterval/time.Second) || elapsed > int64(maxInterval/time.Second) {
			continue
		}
		out[mac] = recentRate(start, end, up, down)
	}
	return out, rows.Err()
}

type Sample struct {
	Stamp int64   `json:"stamp"`
	Start int64   `json:"start"`
	Kind  string  `json:"kind"`
	TX    *uint64 `json:"tx"`
	RX    *uint64 `json:"rx"`
}
type Samples struct {
	From    int64    `json:"from"`
	To      int64    `json:"to"`
	Points  []Sample `json:"points"`
	Devices []Device `json:"devices"`
	TX      *uint64  `json:"tx"`
	RX      *uint64  `json:"rx"`
}

func ReadSamples(ctx context.Context, db *sql.DB, from, to int64, n Names) (Samples, error) {
	out := Samples{From: from, To: to, Points: []Sample{}}
	if from <= 0 || to <= from || to-from > 86400 {
		return out, ErrRange
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT stamp,start,kind,tx,rx FROM samples WHERE stamp>? AND stamp<=? ORDER BY stamp", from, to)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Sample
		if err = rows.Scan(&p.Stamp, &p.Start, &p.Kind, &p.TX, &p.RX); err != nil {
			return out, err
		}
		if p.TX != nil && p.Start < from {
			p.Kind = "partial"
			p.TX = nil
			p.RX = nil
		}
		if p.TX != nil {
			if out.TX == nil {
				out.TX = new(uint64)
				out.RX = new(uint64)
			}
			*out.TX += *p.TX
			*out.RX += *p.RX
		}
		out.Points = append(out.Points, p)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT mac,ips,usage.tx,usage.rx,conns FROM usage JOIN samples USING(stamp) WHERE stamp>? AND stamp<=? AND start>=?`, from, to, from)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	g := groups{}
	if err = readUsage(rows, g); err != nil {
		return out, err
	}
	n.IP = nil
	out.Devices = g.devices(n)
	return out, tx.Commit()
}

func readUsage(rows *sql.Rows, g groups) error {
	defer rows.Close()
	for rows.Next() {
		var r raw
		var ips string
		if err := rows.Scan(&r.mac, &ips, &r.tx, &r.rx, &r.conns); err != nil {
			return err
		}
		var list []string
		if err := json.Unmarshal([]byte(ips), &list); err != nil {
			return err
		}
		for _, ip := range list {
			r.ip = ip
			g.add(r)
			r.tx = 0
			r.rx = 0
			r.conns = 0
		}
	}
	return rows.Err()
}

func readDay(ctx context.Context, tx *sql.Tx, day string, g groups) (HistoryPoint, error) {
	p := HistoryPoint{Start: day, Date: day, Kind: "missing"}
	var seconds int
	err := tx.QueryRowContext(ctx, "SELECT measured,coalesce(seconds,0) FROM coverage LEFT JOIN coverage_seconds USING(day) WHERE day=?", day).Scan(&p.Measured, &seconds)
	if err == sql.ErrNoRows {
		return p, nil
	}
	if err != nil || p.Measured == 0 {
		return p, err
	}
	p.Kind = "measured"
	if seconds < int((24 * time.Hour).Seconds()) {
		p.Kind = "incomplete"
	}
	if err = tx.QueryRowContext(ctx, "SELECT sum(tx),sum(rx) FROM daily WHERE day=?", day).Scan(&p.TX, &p.RX); err != nil {
		return p, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT mac,ips,tx,rx,conns FROM daily WHERE day=?", day)
	if err != nil {
		return p, err
	}
	return p, readUsage(rows, g)
}

func LatestHistoryDate(db *sql.DB) (string, error) {
	var date sql.NullString
	err := db.QueryRow("SELECT max(d) FROM (SELECT max(date) AS d FROM snapshots WHERE status='ok' UNION ALL SELECT max(day) FROM coverage)").Scan(&date)
	return date.String, err
}
