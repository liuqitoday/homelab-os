package traffic

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The archive is immutable except for month-end reconciliation. Load counters
// and the matching WAN record in the same statement. Bound each page even
// for a busy network, without keeping a cloud transaction open for a year.
type historyWindow struct {
	end    string
	counts map[string]map[string]raw
	wan    map[string]*wanStatus
	days   map[string]HistoryPoint
}

func (w *historyWindow) load(ctx context.Context, q queryer, d time.Time, end, latest string, g groups) error {
	day := d.Format(time.DateOnly)
	if day <= w.end {
		return nil
	}
	*w = historyWindow{end: min(end, d.AddDate(0, 0, 6).Format(time.DateOnly)), counts: map[string]map[string]raw{}, wan: map[string]*wanStatus{}, days: map[string]HistoryPoint{}}
	if day > latest {
		return w.live(ctx, q, day, g)
	}
	w.end = min(w.end, latest)
	var lastDate, lastKey string
	for {
		const size = 1024
		sqlText := `SELECT c.date,c.row_key,c.mac,c.ip,c.tx,c.rx,c.conns,w.stamp,w.uptime,w.tx,w.rx FROM counters c LEFT JOIN wan_status w ON c.date=w.date WHERE c.date BETWEEN ? AND ?`
		args := []any{day, w.end}
		if lastDate != "" {
			sqlText += " AND (c.date,c.row_key)>(?,?)"
			args = append(args, lastDate, lastKey)
		}
		rows, err := q.QueryContext(ctx, sqlText+" ORDER BY c.date,c.row_key LIMIT ?", append(args, size)...)
		count := 0
		if err != nil {
			return err
		}
		for rows.Next() {
			var date, key string
			var v raw
			var stamp *int64
			var uptime, tx, rx sql.NullInt64
			if err = rows.Scan(&date, &key, &v.mac, &v.ip, &v.tx, &v.rx, &v.conns, &stamp, &uptime, &tx, &rx); err != nil {
				rows.Close()
				return err
			}
			if w.counts[date] == nil {
				w.counts[date] = map[string]raw{}
				if stamp != nil && uptime.Valid && tx.Valid && rx.Valid {
					w.wan[date] = &wanStatus{*stamp, uptime.Int64, uint64(tx.Int64), uint64(rx.Int64)}
				}
			}
			w.counts[date][key] = v
			lastDate, lastKey = date, key
			count++
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		if count < size {
			return nil
		}
	}
}

func (w *historyWindow) live(ctx context.Context, q queryer, start string, g groups) error {
	rows, err := q.QueryContext(ctx, `SELECT c.day,c.measured,coalesce(s.seconds,0),d.mac,d.ips,d.tx,d.rx,d.conns
 FROM coverage c LEFT JOIN coverage_seconds s USING(day) LEFT JOIN daily d USING(day)
 WHERE c.day BETWEEN ? AND ?`, start, w.end)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var day string
		var measured, seconds int
		var mac, ips *string
		var tx, rx, n *uint64
		if err = rows.Scan(&day, &measured, &seconds, &mac, &ips, &tx, &rx, &n); err != nil {
			return err
		}
		p, found := w.days[day]
		if !found {
			p = HistoryPoint{Start: day, Date: day, Measured: measured, Kind: "missing"}
		}
		if measured > 0 {
			p.Kind = "measured"
			if seconds < 86400 {
				p.Kind = "incomplete"
			}
			if mac != nil {
				if ips == nil || tx == nil || rx == nil || n == nil {
					return errors.New("incomplete daily traffic data")
				}
				if p.TX == nil {
					p.TX, p.RX = new(uint64), new(uint64)
				}
				*p.TX += *tx
				*p.RX += *rx
				var list []string
				if err = json.Unmarshal([]byte(*ips), &list); err != nil {
					return err
				}
				v := raw{mac: *mac, tx: *tx, rx: *rx, conns: *n}
				for _, ip := range list {
					v.ip = ip
					g.add(v)
					v.tx, v.rx, v.conns = 0, 0, 0
				}
			}
		}
		w.days[day] = p
	}
	return rows.Err()
}
