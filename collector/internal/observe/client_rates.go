package observe

import (
	"maps"
	"time"

	"homelab-os/collector/internal/traffic"
)

// Two foreground snapshots only. Idle analytics has its own baseline.
const maxClientRateGap = 20 * time.Second

func (m *Monitor) updateClientRates(prev, cur *proxyTrafficSnapshot, sampled bool, now time.Time) {
	var owners map[string]string
	if v := m.checks.gateway.current.Load(); v != nil && v.ok && !v.at.After(now) && now.Sub(v.at) <= time.Minute {
		owners = m.gatewayOwners
	}
	// Invalidate ownership changes even between two connection snapshots.
	for ip, mac := range m.clientOwners {
		if owners[ip] != mac {
			delete(m.clientOwners, ip)
			delete(m.visibleRates, mac)
		}
	}
	if sampled {
		m.visibleRates = visibleClientRates(prev, cur, m.clientOwners)
		m.clientOwners = maps.Clone(owners)
	}
	recent := m.recentRates.Load()
	last := m.checks.traffic.current.Load()
	for i := range m.state.Clients {
		c := &m.state.Clients[i]
		if recent != nil && last != nil && last.ok && now.Sub(last.at) <= time.Hour+time.Minute {
			if r := (*recent)[c.MAC]; r != nil && r.End == last.at.Unix()*1000 && r.End <= now.UnixMilli() {
				c.RecentRate = r
			}
		}
		if r := m.visibleRates[c.MAC]; r != nil && c.Online != nil && *c.Online && r.End <= now.UnixMilli() && now.UnixMilli()-r.End <= maxClientRateGap.Milliseconds() {
			c.VisibleRate = r
		}
	}
}

// Count only connections with a stable source and unique online owner at
// both ends of the interval. A missing connection is not measured zero.
func visibleClientRates(prev, cur *proxyTrafficSnapshot, stable map[string]string) map[string]*traffic.ClientRate {
	if !validInterval(prev, cur) || cur.at.Sub(prev.at) > maxClientRateGap {
		return nil
	}
	rates := map[string]*traffic.ClientRate{}
	incomplete := map[string]bool{}
	for id, old := range prev.connections {
		if next, ok := cur.connections[id]; (old.isProxy || old.direct) && (!ok || next.source != old.source || (!next.direct && !next.isProxy)) {
			incomplete[stable[old.source]] = true
		}
	}
	scale := 8e-6 / cur.at.Sub(prev.at).Seconds()
	for id, c := range cur.connections {
		mac := stable[c.source]
		if mac == "" {
			continue
		}
		if old, ok := prev.connections[id]; ok && old.source != c.source {
			incomplete[mac] = true
			continue
		}
		up, down, ok := proxyDelta(prev, cur, id, c)
		if !ok {
			if c.isProxy || c.direct {
				incomplete[mac] = true
			}
			continue
		}
		r := rates[mac]
		if r == nil {
			r = &traffic.ClientRate{Start: prev.at.UnixMilli(), End: cur.at.UnixMilli(), TxMbps: new(float64), RxMbps: new(float64)}
			rates[mac] = r
		}
		*r.TxMbps += float64(up) * scale
		*r.RxMbps += float64(down) * scale
	}
	for mac := range incomplete {
		if r := rates[mac]; r != nil {
			if *r.TxMbps == 0 {
				r.TxMbps = nil
			}
			if *r.RxMbps == 0 {
				r.RxMbps = nil
			}
			if r.TxMbps == nil && r.RxMbps == nil {
				delete(rates, mac)
			}
		}
	}
	return rates
}
