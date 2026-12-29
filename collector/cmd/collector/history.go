package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"homelab-os/collector/internal/observe"
	"homelab-os/collector/internal/traffic"
)

func historyRoutes(mux *http.ServeMux, m *observe.Monitor) {
	serve := func(path string, fn func(context.Context, *http.Request, time.Time) (map[string]any, error)) {
		mux.HandleFunc("GET /api/v1/"+path, func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			result, err := fn(ctx, r, time.Now())
			switch err {
			case nil:
				writeJSON(w, result)
			case traffic.ErrRange:
				http.Error(w, "invalid history range", 400)
			default:
				writeJSONStatus(w, 503, map[string]any{"ok": false, "error": "observation history unavailable"})
			}
		})
	}
	serve("ports/history", func(ctx context.Context, r *http.Request, now time.Time) (map[string]any, error) {
		if m.Journal == nil {
			return map[string]any{"ok": false, "stepSec": 300, "ports": []any{}}, nil
		}
		return m.Journal.Ports(ctx, now)
	})
	serve("clients/audit", func(ctx context.Context, r *http.Request, now time.Time) (map[string]any, error) {
		q := r.URL.Query()
		win := q.Get("window")
		if win == "" {
			win = "24h"
		}
		var from, to int64
		if q.Has("from") || q.Has("to") {
			var err error
			from, err = strconv.ParseInt(q.Get("from"), 10, 64)
			if err != nil {
				return nil, traffic.ErrRange
			}
			to, err = strconv.ParseInt(q.Get("to"), 10, 64)
			if err != nil {
				return nil, traffic.ErrRange
			}
		}
		return m.Audit(ctx, now, q.Get("mac"), win, q.Get("q"), from, to)
	})
	serve("observe/topology/events", func(ctx context.Context, r *http.Request, now time.Time) (map[string]any, error) {
		if m.Journal == nil {
			return nil, observe.ErrNoObservations
		}
		hours := 24
		if v := r.URL.Query().Get("hours"); v != "" {
			hours, _ = strconv.Atoi(v)
		}
		if hours < 1 || hours > 90*24 {
			return nil, traffic.ErrRange
		}
		events, first, err := m.Journal.Events(ctx, now.Unix()-int64(hours)*3600, now.Unix(), "", 501, m.Names().MAC)
		return map[string]any{"ok": true, "hours": hours, "events": events[:min(500, len(events))], "truncated": len(events) > 500, "since": first}, err
	})
	serve("timeline", func(ctx context.Context, r *http.Request, now time.Time) (map[string]any, error) {
		if m.Journal == nil {
			return nil, observe.ErrNoObservations
		}
		q := r.URL.Query()
		from, to := now.Add(-24*time.Hour).UnixMilli(), now.UnixMilli()
		for key, dest := range map[string]*int64{"since": &from, "until": &to} {
			if q.Has(key) {
				v, err := strconv.ParseInt(q.Get(key), 10, 64)
				if err != nil || v < 0 {
					return nil, traffic.ErrRange
				}
				*dest = v
			}
		}
		to = min(to, now.UnixMilli())
		from = max(from, now.Add(-90*24*time.Hour).UnixMilli())
		if from > to {
			return nil, traffic.ErrRange
		}
		mac := q.Get("mac")
		if mac != "" {
			v, e := net.ParseMAC(mac)
			if e != nil || len(v) != 6 {
				return nil, traffic.ErrRange
			}
			mac = v.String()
		}
		events, first, err := m.Journal.Events(ctx, (from+999)/1000, to/1000, mac, 1001, m.Names().MAC)
		if err != nil {
			return nil, err
		}
		var next int64
		if len(events) > 1000 {
			boundary := events[1000].TS
			for len(events) > 0 && events[len(events)-1].TS == boundary {
				events = events[:len(events)-1]
			}
			if len(events) == 0 {
				return nil, observe.ErrNoObservations
			}
			next = boundary * 1000
		}
		entries := []map[string]any{}
		for _, e := range events {
			entries = append(entries, map[string]any{"id": fmt.Sprintf("%d:%s:%s", e.TS, e.MAC, e.Kind), "ts": e.TS * 1000, "client": e})
		}
		return map[string]any{"ok": true, "entries": entries, "next": next, "devicesSince": first * 1000}, nil
	})
}
