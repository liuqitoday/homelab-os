package observe

import (
	"context"
	"homelab-os/collector/internal/traffic"
	"strings"
	"time"
)

// Client history is strictly MAC-scoped. Never fall back to today's IP.
func (m *Monitor) Audit(ctx context.Context, now time.Time, mac, window, search string, from, to int64) (map[string]any, error) {
	if m.Journal == nil && m.Analytics == nil {
		return nil, ErrNoObservations
	}
	duration, valid := windows[window]
	mac = macID(mac)
	search = strings.TrimSpace(strings.ToLower(search))
	if !valid || mac == "" || len(search) > 128 {
		return nil, traffic.ErrRange
	}
	custom := from != 0 || to != 0
	if from == 0 && to == 0 {
		to = now.Unix()
		from = to - duration
	}
	if from <= 0 || to <= from || to-from > 90*86400 || to > now.Unix()+60 {
		return nil, traffic.ErrRange
	}
	events, _, err := m.Journal.Events(ctx, from, to, mac, 501, m.Names().MAC)
	if err != nil && err != ErrNoObservations {
		return nil, err
	}
	result := map[string]any{"ok": true, "window": window, "mac": mac, "events": events[:min(len(events), 500)], "truncated": len(events) > 500, "timeline": []any{}}
	if m.Journal != nil {
		result["retentionDays"] = m.Journal.days
	}
	if m.Analytics == nil {
		return result, err
	}
	result["retentionDays"] = m.Analytics.retention / 86400
	step := int64(60)
	granularity := "minute"
	layout := "15:04"
	if to-from > 86400 {
		step = 3600
		granularity = "hour"
		layout = "01-02 15:04"
	}
	// Never include a complete minute extending past a custom window.
	if custom {
		to -= 59
	}
	rows, e := m.Analytics.reader.QueryContext(ctx, `SELECT minute/?*?,domain,via,sum(up),sum(down),sum(conns),CASE WHEN min(node)=max(node) THEN min(node) ELSE '' END
 FROM proxy_usage WHERE minute BETWEEN ? AND ? AND mac=? AND instr(domain,?)>0 GROUP BY 1,domain,via ORDER BY 1 DESC, sum(up+down) DESC LIMIT 4097`, step, step, (from+59)/60*60, to, mac, search)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	type slot struct {
		TS          int64            `json:"ts"`
		Label       string           `json:"label"`
		Granularity string           `json:"granularity"`
		Down        int64            `json:"downBytes"`
		Up          int64            `json:"upBytes"`
		Proxy       int64            `json:"proxyBytes"`
		Direct      int64            `json:"directBytes"`
		Conns       int64            `json:"conns"`
		Domains     []map[string]any `json:"domains"`
	}
	slots := []*slot{}
	var s *slot
	count := 0
	for rows.Next() {
		if count >= 4096 {
			result["truncated"] = true
			break
		}
		count++
		var stamp, up, down, n int64
		var domain, node string
		var via bool
		if e = rows.Scan(&stamp, &domain, &via, &up, &down, &n, &node); e != nil {
			return nil, e
		}
		if s == nil || stamp != s.TS {
			s = &slot{TS: stamp, Label: time.Unix(stamp, 0).In(proxyTimeZone).Format(layout), Granularity: granularity, Domains: []map[string]any{}}
			slots = append(slots, s)
		}
		s.Up += up
		s.Down += down
		s.Conns += n
		if via {
			s.Proxy += up + down
		} else {
			s.Direct += up + down
		}
		if domain != "" {
			s.Domains = append(s.Domains, map[string]any{"h": domain, "u": up, "d": down, "c": n, "e": node, "p": via})
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if len(slots) == 0 && err != nil {
		return nil, err
	}
	result["timeline"] = slots
	if events == nil {
		result["eventsUnavailable"] = true
		result["events"] = []Event{}
	}
	return result, nil
}
