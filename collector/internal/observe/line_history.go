package observe

import (
	"context"
	"database/sql"
	"log"
	"math"
	"sync"
	"time"
)

// Hours are Unix-hour buckets, shared with the UI. Keep integer microseconds
// in storage so migrations compare exactly, including sub-millisecond peaks.
type WANHour struct {
	Hour       int64    `json:"hour"`
	Samples    int      `json:"samples"`
	Online     int      `json:"online"`
	MaxLatency *float64 `json:"maxLatency"`
	lastMS     int64
}

type lineHistory struct {
	mu    sync.Mutex
	hours map[int64]WANHour
	dirty map[int64]bool
	wake  chan struct{}
}

func newLineHistory() *lineHistory {
	return &lineHistory{hours: make(map[int64]WANHour), dirty: make(map[int64]bool), wake: make(chan struct{}, 1)}
}

func (h *lineHistory) record(at time.Time, online bool, ms *float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	hour := at.Unix() / 3600
	v := h.hours[hour]
	if at.UnixMilli() <= v.lastMS {
		return
	}
	v.Hour = hour
	v.lastMS = at.UnixMilli()
	v.Samples++
	if online {
		v.Online++
		if ms != nil && (v.MaxLatency == nil || *ms > *v.MaxLatency) {
			v.MaxLatency = ms
		}
	}
	h.hours[hour] = v
	h.dirty[hour] = true
	for k := range h.hours {
		if k < hour-23 {
			delete(h.hours, k)
			delete(h.dirty, k)
		}
	}
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *lineHistory) snapshot(at time.Time) []WANHour {
	h.mu.Lock()
	defer h.mu.Unlock()
	hour := at.Unix() / 3600
	out := make([]WANHour, 0, 24)
	for i := hour - 23; i <= hour; i++ {
		if v, ok := h.hours[i]; ok && v.lastMS <= at.UnixMilli() {
			out = append(out, v)
		}
	}
	return out
}

// Load before the first flush. Initial samples may arrive while the database
// is unreachable: merge them once, never replace the persisted hour with them.
func (h *lineHistory) load(ctx context.Context, db *sql.DB, now time.Time) error {
	hour := now.Unix() / 3600
	rows, err := db.QueryContext(ctx, "SELECT hour,samples,online,max_us,last_ms FROM wan_hours WHERE hour BETWEEN ? AND ? ORDER BY hour", hour-23, hour)
	if err != nil {
		return err
	}
	defer rows.Close()
	var prior []WANHour
	for rows.Next() {
		var v WANHour
		var us sql.NullInt64
		if err = rows.Scan(&v.Hour, &v.Samples, &v.Online, &us, &v.lastMS); err != nil {
			log.Print("unreadable line hour omitted")
			continue
		}
		if v.Samples < 1 || v.Online < 0 || v.Online > v.Samples || us.Int64 < 0 || v.lastMS/3600000 != v.Hour || v.lastMS > now.UnixMilli() {
			log.Print("invalid line hour omitted")
			continue
		}
		if v.Online > 0 && us.Valid {
			v.MaxLatency = new(float64(us.Int64) / 1000)
		}
		prior = append(prior, v)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, v := range prior {
		if pending, ok := h.hours[v.Hour]; ok && pending.lastMS > v.lastMS {
			v.Samples += pending.Samples
			v.Online += pending.Online
			if pending.MaxLatency != nil && (v.MaxLatency == nil || *v.MaxLatency < *pending.MaxLatency) {
				v.MaxLatency = pending.MaxLatency
			}
			v.lastMS = pending.lastMS
		}
		h.hours[v.Hour] = v
	}
	return nil
}

// Absolute upserts are safe to retry after an ambiguous HTTP commit. Never
// hold either the history or telemetry mutex across database calls.
func (h *lineHistory) flush(ctx context.Context, db *sql.DB, now time.Time) error {
	h.mu.Lock()
	var pending []WANHour
	for hour := range h.dirty {
		pending = append(pending, h.hours[hour])
	}
	h.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, v := range pending {
		var us *int64
		if v.MaxLatency != nil {
			us = new(int64(math.Round(*v.MaxLatency * 1000)))
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO wan_hours(hour,samples,online,max_us,last_ms) VALUES(?,?,?,?,?)
 ON CONFLICT(hour) DO UPDATE SET samples=excluded.samples,online=excluded.online,max_us=excluded.max_us,last_ms=excluded.last_ms
 WHERE excluded.last_ms>wan_hours.last_ms OR wan_hours.last_ms>? OR typeof(wan_hours.last_ms)!='integer'`, v.Hour, v.Samples, v.Online, us, v.lastMS, now.UnixMilli())
		if err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM wan_hours WHERE hour<?", now.Unix()/3600-23); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, v := range pending {
		if h.hours[v.Hour].lastMS == v.lastMS {
			delete(h.dirty, v.Hour)
		}
	}
	return nil
}

func (h *lineHistory) run(ctx context.Context, db *sql.DB) {
	loaded := false
	for ctx.Err() == nil {
		op, cancel := context.WithTimeout(ctx, 6*time.Second)
		var err error
		if !loaded {
			err = h.load(op, db, time.Now())
			loaded = err == nil
		}
		if loaded {
			err = h.flush(op, db, time.Now())
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("line history unavailable; retrying")
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-h.wake:
		}
	}
}
