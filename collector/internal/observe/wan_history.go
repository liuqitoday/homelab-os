package observe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The checkpoint and at most 90 daily aggregates are one atomic record. No
// addresses, interface names or raw session identifiers enter the journal.
type WANHistory struct{ db *sql.DB }

type wanDay struct{ Redials, IPv4, Prefix int }
type wanJournal struct {
	Stamp                 int64
	Session, IPv4, Prefix string
	Days                  map[string]wanDay
}

func NewWANHistory(db *sql.DB) (*WANHistory, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS wan_checkpoint (
 id INTEGER PRIMARY KEY CHECK(id=1), journal TEXT NOT NULL, checksum TEXT NOT NULL)`)
	if err != nil {
		return nil, err
	}
	return &WANHistory{db}, nil
}

// An incomplete or damaged journal must not look like zero reconnects.
// Leave it untouched for recovery and keep serving the current addresses.
func (h *WANHistory) observe(ctx context.Context, now time.Time, w *WANStatus) {
	if !w.Up || w.Protocol != "pppoe" || w.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	now = now.In(time.FixedZone("CST", 8*60*60))
	day, cut := now.Format(time.DateOnly), now.AddDate(0, 0, -89).Format(time.DateOnly)
	var raw, checksum string
	var j wanJournal
	err := h.db.QueryRowContext(ctx, "SELECT journal,checksum FROM wan_checkpoint WHERE id=1").Scan(&raw, &checksum)
	first := errors.Is(err, sql.ErrNoRows)
	if first {
		j.Days = make(map[string]wanDay)
	} else if err != nil || wanKey(raw) != checksum || json.Unmarshal([]byte(raw), &j) != nil ||
		j.Stamp <= 0 || j.Stamp > now.Unix() || len(j.Session) != 64 || j.Days == nil || len(j.Days) > 90 {
		return
	}
	count := 0
	dirty := false
	for date, v := range j.Days {
		if _, err := time.Parse(time.DateOnly, date); err != nil || date > day || v.Redials < 0 || v.IPv4 < 0 || v.Prefix < 0 {
			return
		}
		if date < cut {
			delete(j.Days, date)
			dirty = true
			continue
		}
		count += v.Redials
	}
	nextIP, nextPrefix := wanKey(w.IPv4), wanKey(w.Prefix)
	if nextIP == "" {
		nextIP = j.IPv4
	}
	if nextPrefix == "" {
		nextPrefix = j.Prefix
	}
	if j.Session != w.session || j.IPv4 != nextIP || j.Prefix != nextPrefix {
		v := j.Days[day]
		if !first && j.Session != w.session {
			v.Redials++
			count++
		}
		if j.IPv4 != "" && j.IPv4 != nextIP {
			v.IPv4++
		}
		if j.Prefix != "" && j.Prefix != nextPrefix {
			v.Prefix++
		}
		j.Days[day] = v
		j.Stamp, j.Session, j.IPv4, j.Prefix = now.Unix(), w.session, nextIP, nextPrefix
		dirty = true
	}
	if dirty {
		body, err := json.Marshal(j)
		if err != nil {
			return
		}
		if _, err = h.db.ExecContext(ctx, "INSERT OR REPLACE INTO wan_checkpoint VALUES(1,?,?)", string(body), wanKey(string(body))); err != nil {
			return
		}
	}
	if !first {
		w.Redials = &count
	}
}
