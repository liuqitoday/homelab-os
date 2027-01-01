package observe

import (
	"context"
	"database/sql"
	"log"
	"net"
	"time"

	"homelab-os/collector/internal/traffic"
)

// One worker owns the CSV stream. Anchor idle reads to the hour so a normal
// day ends with a midnight observation, regardless of service start time.
func nextArchive(now, last time.Time, live bool) time.Time {
	hour := now.Truncate(time.Hour)
	next := hour.Add(time.Hour)
	if last.After(now) {
		return next
	}
	if last.Before(hour) && now.Sub(last) < traffic.MinInterval {
		// An older collector could run just before an hour boundary.
		return last.Add(traffic.MinInterval)
	}
	if last.IsZero() || last.Before(hour) || live && now.Sub(last) >= traffic.LiveInterval {
		// A wake just before the hour must not trigger two adjacent SSH reads.
		if next.Sub(now) >= traffic.MinInterval {
			return now
		}
	}
	return next
}

func (m *Monitor) Run(ctx context.Context, db *sql.DB, cidrs []*net.IPNet, retention int) {
	if m.line != nil {
		go m.line.run(ctx, db)
	}
	if m.WANHistory != nil && m.WANHistory.queue != nil {
		go m.runWANHistory(ctx)
	}
	if m.Config.Gateway.Address != "" || m.Config.AccessPoint.Address != "" {
		go m.maintain(ctx)
	}
	if m.Config.Gateway.Address == "" {
		return
	}
	last, err := traffic.LastSample(ctx, db)
	if err != nil {
		log.Print("traffic schedule unavailable")
	}
	if !last.IsZero() {
		m.checks.traffic.set(last, true)
		m.loadRecentRates(ctx, db)
	}
	m.runArchive(ctx, last, func(at time.Time) error {
		data, err := m.Config.Gateway.read(ctx, archive)
		if err != nil {
			return err
		}
		rates, err := traffic.CaptureWithRates(ctx, db, at, data, cidrs, retention)
		if err != nil {
			return err
		}
		m.recentRates.Store(&rates)
		return nil
	})
}

func (m *Monitor) runArchive(ctx context.Context, last time.Time, capture func(time.Time) error) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		live := false
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-m.archiveWake:
			live = true
		}
		now := time.Now()
		due := nextArchive(now, last, live)
		if !due.After(now) && ctx.Err() == nil {
			last = now // Failed probes also consume their slot; no retry storm.
			err := capture(now)
			if ctx.Err() == nil {
				m.checks.traffic.set(now, err == nil)
			}
			if err != nil && ctx.Err() == nil {
				log.Print("traffic sample unavailable")
			}
			due = now.Truncate(time.Hour).Add(time.Hour)
		}
		timer.Reset(time.Until(due))
	}
}

// Restore the latest persisted deltas only at startup.
func (m *Monitor) loadRecentRates(ctx context.Context, db *sql.DB) {
	rates, err := traffic.LatestClientRates(ctx, db)
	if err != nil {
		log.Print("recent client rates unavailable")
		m.recentRates.Store(nil)
		return
	}
	m.recentRates.Store(&rates)
}
