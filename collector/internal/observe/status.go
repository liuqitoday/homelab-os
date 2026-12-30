package observe

import (
	"context"
	"sync/atomic"
	"time"
)

type observation struct {
	at time.Time
	ok bool
}
type check struct{ current atomic.Pointer[observation] }
type probeChecks struct{ gateway, interfaces, ap, traffic check }

type SourceStatus struct {
	Status    string `json:"status"`
	CheckedAt int64  `json:"checkedAt,omitempty"`
}

func (c *check) set(at time.Time, ok bool) { c.current.Store(&observation{at, ok}) }

const sourceMaxAge = 75 * time.Minute

// Read-only health checks neither run probes nor renew foreground sampling.
func (m *Monitor) SourceHealth(now time.Time) (map[string]SourceStatus, bool) {
	sources := map[string]SourceStatus{}
	ok := true
	add := func(name string, configured bool, c *check) {
		if !configured {
			return
		}
		s := SourceStatus{Status: "pending"}
		if v := c.current.Load(); v != nil {
			s.CheckedAt = v.at.Unix()
			switch {
			case !v.ok:
				s.Status = "unavailable"
			case now.Sub(v.at) > sourceMaxAge || v.at.After(now):
				s.Status = "stale"
			default:
				s.Status = "ok"
			}
		}
		sources[name] = s
		ok = ok && s.Status == "ok"
	}
	gateway := m.Config.Gateway.Address != ""
	add("gateway", gateway, &m.checks.gateway)
	add("interfaces", gateway && (m.Config.Interfaces.WAN != "" || m.Config.Interfaces.Physical != ""), &m.checks.interfaces)
	add("ap", m.Config.AccessPoint.Address != "", &m.checks.ap)
	add("traffic", gateway, &m.checks.traffic)
	return sources, ok
}

func (m *Monitor) maintain(ctx context.Context) {
	// Startup and hourly observations run independently of HTTP traffic.
	for ctx.Err() == nil {
		m.read(ctx, idleProbe, false)
		now := time.Now()
		timer := time.NewTimer(time.Until(now.Truncate(time.Hour).Add(time.Hour)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

const idleProxyInterval = 45 * time.Second

// Query only the connection counters while idle. Foreground metadata and
// the live chart have their own baseline and never use idle samples as rates.
func (m *Monitor) RunIdleProxy(ctx context.Context) {
	if !m.Config.OpenClash.IdleSampling || m.Analytics == nil {
		return
	}
	ticker := time.NewTicker(idleProxyInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !m.mu.TryLock() {
				continue
			}
			now := time.Now()
			foreground := m.last[4]
			m.mu.Unlock()
			if now.Sub(foreground) < idleProxyInterval {
				continue
			}
			cur := m.Config.proxyCounters(ctx)
			if ctx.Err() != nil {
				return
			}
			if !m.mu.TryLock() {
				continue
			}
			if m.last[4].Equal(foreground) {
				m.recordAnalytics(ctx, cur, now)
			}
			m.mu.Unlock()
		}
	}
}

// Caller holds the state lock. Only a recent gateway observation establishes
// IP ownership; an AP association alone is insufficient.
func (m *Monitor) recordAnalytics(ctx context.Context, cur *proxyTrafficSnapshot, now time.Time) {
	var clients []Client
	if v := m.checks.gateway.current.Load(); v != nil && v.ok && now.Sub(v.at) <= time.Minute {
		for _, c := range m.leased {
			clients = append(clients, c)
		}
	}
	if m.Analytics.remoteQueue != nil {
		m.Analytics.enqueue(cur, clients)
		return
	}
	m.Analytics.record(ctx, m.analyticsPrevious, cur, clients)
	m.analyticsPrevious = cur
}
