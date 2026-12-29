package observe

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strings"
	"time"
)

// Only successful consecutive observations can establish a change. A lease
// disappearing or the collector restarting is not evidence of disconnection.
type Journal struct {
	db, reader  *sql.DB
	days        int
	queue       chan observationBatch
	lastClients map[string]Client
	lastAt      time.Time
}
type portDelta struct {
	id       string
	rx, tx   uint64
	duration float64
}
type observationBatch struct {
	at          time.Time
	clients     []Client
	ports       []portDelta
	interrupted bool
}

type Event struct {
	TS     int64  `json:"ts"`
	Time   string `json:"time"`
	MAC    string `json:"mac"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Band   string `json:"band,omitempty"`
}

func NewJournal(db, reader *sql.DB, days int) (*Journal, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS port_intervals (stamp INTEGER, id TEXT, rx INTEGER, tx INTEGER, duration REAL, PRIMARY KEY(stamp,id)) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS device_events (stamp INTEGER, mac TEXT, kind TEXT, band TEXT, PRIMARY KEY(stamp,mac,kind)) WITHOUT ROWID;
 CREATE INDEX IF NOT EXISTS events_by_mac ON device_events(mac,stamp);
 CREATE TABLE IF NOT EXISTS device_observations(stamp INTEGER PRIMARY KEY);`)
	if err != nil {
		return nil, err
	}
	return &Journal{db: db, reader: reader, days: min(days, 90), queue: make(chan observationBatch, 8)}, nil
}

func (j *Journal) Run(ctx context.Context) {
	if j == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-j.queue:
			if err := j.write(ctx, b); err != nil {
				log.Print("observation history unavailable")
				j.lastClients = nil
			}
		}
	}
}

func (j *Journal) record(b observationBatch) {
	if j == nil || (!b.interrupted && b.clients == nil && len(b.ports) == 0) {
		return
	}
	select {
	case j.queue <- b:
	default:
		log.Print("observation history queue full")
	}
}

func (b *observationBatch) addPort(id string, old, cur *counters) {
	// Long intervals belong to history only, never to the realtime chart.
	if id == "" || old == nil || cur == nil || old.rx > cur.rx || old.tx > cur.tx || !cur.at.After(old.at) || cur.at.Sub(old.at) > sourceMaxAge {
		return
	}
	for _, v := range b.ports {
		if v.id == id {
			return
		}
	}
	b.ports = append(b.ports, portDelta{id, cur.rx - old.rx, cur.tx - old.tx, cur.at.Sub(old.at).Seconds()})
}

func (j *Journal) write(ctx context.Context, b observationBatch) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if b.interrupted {
		j.lastClients = nil
	}
	at := b.at.Unix()
	for _, p := range b.ports {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO port_intervals VALUES(?,?,?,?,?)", at, p.id, p.rx, p.tx, p.duration); err != nil {
			return err
		}
	}
	if b.clients != nil {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO device_observations VALUES(?)", at); err != nil {
			return err
		}
		current := map[string]Client{}
		continuous := j.lastClients != nil && b.at.After(j.lastAt) && b.at.Sub(j.lastAt) <= sourceMaxAge
		for _, c := range b.clients {
			if macID(c.MAC) == "" || c.Online == nil || !*c.Online {
				continue
			}
			current[c.MAC] = c
			if !continuous {
				continue
			}
			old, exists := j.lastClients[c.MAC]
			var kinds []string
			if !exists {
				kinds = append(kinds, "observed")
			} else {
				if old.IP != "" && c.IP != "" && old.IP != c.IP {
					kinds = append(kinds, "ip_change")
				}
				if old.Wireless && c.Wireless && old.Band != "" && c.Band != "" && c.Band != old.Band {
					kinds = append(kinds, "roam")
				}
			}
			for _, kind := range kinds {
				if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO device_events VALUES(?,?,?,?)", at, c.MAC, kind, c.Band); err != nil {
					return err
				}
			}
		}
		j.lastClients = current
		j.lastAt = b.at
	}
	for _, q := range []string{"DELETE FROM device_observations WHERE stamp<?", "DELETE FROM device_events WHERE stamp<?", "DELETE FROM port_intervals WHERE stamp<?"} {
		cutoff := at - int64(j.days)*86400
		if strings.Contains(q, "port_intervals") {
			cutoff = at - 86400
		}
		if _, err = tx.ExecContext(ctx, q, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var ErrNoObservations = errors.New("no observations")

func (j *Journal) Events(ctx context.Context, from, to int64, mac string, limit int, names map[string]string) ([]Event, int64, error) {
	if j == nil {
		return nil, 0, ErrNoObservations
	}
	var first sql.NullInt64
	if err := j.reader.QueryRowContext(ctx, "SELECT (SELECT min(stamp) FROM device_observations) WHERE EXISTS(SELECT 1 FROM device_observations WHERE stamp BETWEEN ? AND ?)", from, to).Scan(&first); err == sql.ErrNoRows {
		return nil, 0, ErrNoObservations
	} else if err != nil {
		return nil, 0, err
	}
	if !first.Valid {
		return nil, 0, ErrNoObservations
	}
	query := "SELECT stamp,mac,kind,band FROM device_events WHERE stamp BETWEEN ? AND ?"
	args := []any{from, to}
	if mac != "" {
		query += " AND mac=?"
		args = append(args, mac)
	}
	rows, err := j.reader.QueryContext(ctx, query+" ORDER BY stamp DESC,mac,kind LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := []Event{}
	for rows.Next() {
		var e Event
		if err = rows.Scan(&e.TS, &e.MAC, &e.Kind, &e.Band); err != nil {
			return nil, 0, err
		}
		e.Time = time.Unix(e.TS, 0).In(proxyTimeZone).Format(time.DateTime)
		e.Name = names[e.MAC]
		if e.Name == "" {
			e.Name = e.MAC
		}
		e.Detail = map[string]string{"ip_change": "地址变化", "roam": "频段变化", "observed": "观测到在线"}[e.Kind]
		list = append(list, e)
	}
	return list, first.Int64, rows.Err()
}

func (j *Journal) Ports(ctx context.Context, now time.Time) (map[string]any, error) {
	if j == nil {
		return nil, ErrNoObservations
	}
	const step = 300
	end := now.Unix() / step * step
	start := end - 287*step
	rows, err := j.reader.QueryContext(ctx, `SELECT id,stamp/300*300,sum(rx),sum(tx),sum(duration),max(rx*0.000008/duration),max(tx*0.000008/duration),max(stamp) FROM port_intervals WHERE stamp BETWEEN ? AND ? AND stamp-duration>=? GROUP BY id,stamp/300 ORDER BY id,stamp/300`, start, now.Unix(), now.Unix()-86400)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type series struct {
		ID     string           `json:"id"`
		RX     int64            `json:"totalRxBytes"`
		TX     int64            `json:"totalTxBytes"`
		PeakRX float64          `json:"peakRxMbps"`
		PeakTX float64          `json:"peakTxMbps"`
		Points []map[string]any `json:"points"`
	}
	ports := []*series{}
	var p *series
	var updated int64
	for rows.Next() {
		var id string
		var stamp, rx, tx, last int64
		var duration, pr, pt float64
		if err = rows.Scan(&id, &stamp, &rx, &tx, &duration, &pr, &pt, &last); err != nil {
			return nil, err
		}
		if p == nil || p.ID != id {
			p = &series{ID: id}
			ports = append(ports, p)
			for t := start; t <= end; t += step {
				p.Points = append(p.Points, map[string]any{"ts": t, "label": time.Unix(t, 0).In(proxyTimeZone).Format("15:04"), "durationSec": 0, "rxBytes": nil, "txBytes": nil})
			}
		}
		v := p.Points[(stamp-start)/step]
		v["rxBytes"] = rx
		v["txBytes"] = tx
		v["durationSec"] = duration
		v["peakRxMbps"] = pr
		v["peakTxMbps"] = pt
		p.RX += rx
		p.TX += tx
		p.PeakRX = max(p.PeakRX, pr)
		p.PeakTX = max(p.PeakTX, pt)
		updated = max(updated, last)
	}
	return map[string]any{"ok": len(ports) > 0, "stepSec": step, "updatedAt": updated, "ports": ports}, rows.Err()
}
