package traffic

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"homelab-os/collector/internal/storage"
)

type Snapshot struct {
	Date    string   `json:"date"`
	Devices []Device `json:"devices"`
	TX      uint64   `json:"tx"`
	RX      uint64   `json:"rx"`
}
type HistoryPoint struct {
	Measured int     `json:"measured,omitempty"`
	Start    string  `json:"start"`
	Date     string  `json:"date"`
	TX       *uint64 `json:"tx"`
	RX       *uint64 `json:"rx"`
	Kind     string  `json:"kind"`
}
type History struct {
	Start   string         `json:"start"`
	End     string         `json:"end"`
	Points  []HistoryPoint `json:"points"`
	Devices []Device       `json:"devices"`
	TX      *uint64        `json:"tx"`
	RX      *uint64        `json:"rx"`
}

var ErrRange = errors.New("invalid history range")

func HistoryRange(end string, days int) (string, error) {
	if !validDate(end) || days < 1 || days > 366 {
		return "", ErrRange
	}
	d, _ := time.Parse(time.DateOnly, end)
	return d.AddDate(0, 0, 1-days).Format(time.DateOnly), nil
}

type group struct {
	device Device
	ips    map[string]bool
}
type groups map[string]*group

func (r raw) deviceID() string {
	if validMAC(r.mac) {
		return r.mac
	}
	return "ip/" + r.ip
}

func (g groups) add(r raw) {
	id := r.deviceID()
	if id != r.mac {
		r.mac = ""
	}
	v := g[id]
	if v == nil {
		v = &group{Device{ID: id, MAC: r.mac}, map[string]bool{}}
		g[id] = v
	}
	v.ips[r.ip] = true
	v.device.TX += r.tx
	v.device.RX += r.rx
	v.device.Conns += r.conns
}
func (g groups) devices(n Names) []Device {
	out := make([]Device, 0, len(g))
	for _, v := range g {
		d := v.device
		for ip := range v.ips {
			d.IPs = append(d.IPs, ip)
		}
		sort.Strings(d.IPs)
		d.Name = n.Label(d.MAC, d.IPs[0])
		d.Identified = d.Name != ""
		if !d.Identified {
			d.Name = d.IPs[0]
			if d.MAC != "" {
				d.Name = d.MAC
			}
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TX == out[j].TX {
			return out[i].ID < out[j].ID
		}
		return out[i].TX > out[j].TX
	})
	return out
}
func ReadSnapshot(ctx context.Context, db *sql.DB, date string, n Names) (Snapshot, error) {
	out := Snapshot{Date: date}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	data, err := readRows(ctx, tx, date)
	if err != nil {
		return out, err
	}
	if len(data) == 0 {
		return out, ErrSnapshotNotFound
	}
	g := groups{}
	for _, r := range data {
		out.TX += r.tx
		out.RX += r.rx
		g.add(r)
	}
	var latest sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT max(date) FROM snapshots WHERE status='ok'").Scan(&latest)
	if err != nil {
		return out, err
	}
	if date != latest.String {
		n.IP = nil
	}
	out.Devices = g.devices(n)
	return out, tx.Commit()
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readRows(ctx context.Context, q queryer, date string) (map[string]raw, error) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil, err
	}
	var window historyWindow
	if err = window.load(ctx, q, d, date, date, nil); err != nil {
		return nil, err
	}
	return window.counts[date], nil
}

// Compare raw counters before grouping by client. A disappearing row invalidates
// the whole interval even if another port grew enough to mask the reset.
func difference(prev, now map[string]raw) ([]raw, string) {
	for key, old := range prev {
		r, ok := now[key]
		if !ok || r.tx < old.tx || r.rx < old.rx || r.conns < old.conns {
			return nil, "reset"
		}
	}
	var delta []raw
	for key, r := range now {
		old := prev[key]
		r.tx -= old.tx
		r.rx -= old.rx
		r.conns -= old.conns
		if r.tx != 0 || r.rx != 0 || r.conns != 0 {
			delta = append(delta, r)
		}
	}
	if prev != nil && len(delta) == 0 && len(prev) == len(now) {
		return nil, "stale"
	}
	return delta, "day"
}

func ReadHistory(ctx context.Context, db *sql.DB, start, end string, n Names) (History, error) {
	return NewHistoryReader(db).Read(ctx, start, end, n)
}

func (h *HistoryReader) Read(ctx context.Context, start, end string, n Names) (History, error) {
	db := h.db
	out := History{Start: start, End: end}
	minStart, err := HistoryRange(end, 366)
	if err != nil || !validDate(start) || start > end || start < minStart {
		return out, ErrRange
	}
	if h.gate != nil {
		select {
		case h.gate <- struct{}{}:
			defer func() { <-h.gate }()
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
	var q interface {
		queryer
		QueryRowContext(context.Context, string, ...any) *sql.Row
	} = db
	var tx *sql.Tx
	if !storage.Remote(db) {
		tx, err = db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return out, err
		}
		defer tx.Rollback()
		q = tx
	}
	// Read an ordered manifest before and after a paged cloud query. The
	// archive writer replaces counters and imported_at in one transaction.
	// A concurrent month-end correction must not yield a mixed interval.
	manifest := func() (sql.NullString, string, error) {
		var latest sql.NullString
		var version string
		err := q.QueryRowContext(ctx, `SELECT max(date),coalesce(group_concat(CASE WHEN date BETWEEN ? AND ? THEN date||':'||imported_at END),'')
 FROM (SELECT date,imported_at FROM snapshots WHERE status='ok' ORDER BY date)`, start[:7]+"-01", end).Scan(&latest, &version)
		return latest, version, err
	}
	latest, version, err := manifest()
	if err != nil {
		return out, err
	}
	archive := h.beginArchive(version)
	var window historyWindow
	// Reconstruct the last trustworthy baseline, including frozen runs that
	// began before the selection, without loading a month's rows into memory.
	first, _ := time.Parse(time.DateOnly, start[:7]+"-01")
	last, _ := time.Parse(time.DateOnly, end)
	var prev map[string]raw
	var prior *wanStatus
	missing := map[string]bool{}
	var from string
	g := groups{}
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		// Archives are authoritative through the last snapshot. A later
		// monthly delta may already include traffic from a missing day.
		if date > latest.String && date < start {
			continue
		}
		if err = archive.load(ctx, &window, q, d, end, latest.String, g); err != nil {
			return out, err
		}
		if date > latest.String {
			p, ok := window.days[date]
			if !ok {
				p = HistoryPoint{Start: date, Date: date, Kind: "missing"}
			}
			out.Points = append(out.Points, p)
			continue
		}
		if d.Day() == 1 {
			prev = nil
			clear(missing)
			prior = nil
			from = date
		}
		cur := window.counts[date]
		point := HistoryPoint{Start: date, Date: date, Kind: "missing"}
		if len(cur) != 0 {
			wan := window.wan[date]
			delta, kind := archiveDifference(prev, cur, missing)
			if kind == "stale" && idle(prior, wan) {
				kind = "day"
			}
			point.Kind = kind
			if (kind == "day" || kind == "incomplete") && date >= start {
				point.Start = from
				if from < start {
					point.Kind = "partial"
				} else {
					if from != date && kind == "day" {
						point.Kind = "interval"
					}
					var up, down uint64
					for _, r := range delta {
						g.add(r)
						up += r.tx
						down += r.rx
					}
					point.TX = &up
					point.RX = &down
				}
			}
			if kind != "stale" {
				prev = cur
				prior = wan
				from = d.AddDate(0, 0, 1).Format(time.DateOnly)
			}
		}
		if date >= start {
			out.Points = append(out.Points, point)
		}
	}
	for _, p := range out.Points {
		if p.TX == nil {
			continue
		}
		if out.TX == nil {
			out.TX = new(uint64)
			out.RX = new(uint64)
		}
		*out.TX += *p.TX
		*out.RX += *p.RX
	}
	if start != end || end != latest.String {
		n.IP = nil
	}
	out.Devices = g.devices(n)
	if tx != nil {
		err = tx.Commit()
	} else {
		current, after, e := manifest()
		if e != nil {
			return History{}, e
		}
		if latest != current || version != after {
			return History{}, errors.New("traffic archive changed during query")
		}
		for date, day := range archive.pending.days {
			h.days.put(date, day)
		}
	}
	return out, err
}

// Quarantine affected devices for this interval only. Keep the untouched
// snapshot for the next baseline and strict month-end reconciliation.
func archiveDifference(prev, cur map[string]raw, missing map[string]bool) ([]raw, string) {
	invalid := map[string]bool{}
	for k, old := range prev {
		r, ok := cur[k]
		if !ok {
			missing[k] = true
		}
		if !ok || r.tx < old.tx || r.rx < old.rx || r.conns < old.conns {
			invalid[old.deviceID()] = true
		}
	}
	for k, r := range cur {
		if missing[k] {
			invalid[r.deviceID()] = true
			delete(missing, k)
		}
	}
	if len(invalid) == 0 {
		return difference(prev, cur)
	}
	var delta []raw
	for k, r := range cur {
		if invalid[r.deviceID()] {
			continue
		}
		old := prev[k]
		r.tx -= old.tx
		r.rx -= old.rx
		r.conns -= old.conns
		if r.tx != 0 || r.rx != 0 || r.conns != 0 {
			delta = append(delta, r)
		}
	}
	if len(delta) == 0 {
		return nil, "reset"
	}
	return delta, "incomplete"
}
