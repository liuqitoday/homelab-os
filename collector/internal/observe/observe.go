package observe

import (
	"context"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	icmp "homelab-os/collector/internal/probe"
	"homelab-os/collector/internal/traffic"
)

type State struct {
	LinePings      []LinePing              `json:"-"`
	WANHours       []WANHour               `json:"wanHours,omitempty"`
	Sources        map[string]SourceStatus `json:"sources,omitempty"`
	WANProbed      bool                    `json:"-"`
	WANStatus      *WANStatus              `json:"-"`
	At             int64                   `json:"at"`
	WAN            *Rate                   `json:"wan"`
	Physical       *Rate                   `json:"physical"`
	LAN            *Rate                   `json:"lan"`
	IPTV           *Rate                   `json:"iptv"`
	Series         []*Rate                 `json:"series"`
	PhysicalSeries []*Rate                 `json:"physicalSeries,omitempty"`
	Clients        []Client                `json:"clients"`
	Rules          []Rule                  `json:"rules"`
	Gateway        *Health                 `json:"gateway"`
	AccessPoint    *AccessPoint            `json:"accessPoint"`
	Server         *Health                 `json:"server"`
	GatewayMS      *float64                `json:"gatewayMs"`
	InternetMS     *float64                `json:"internetMs"`
	InternetOnline *bool                   `json:"internetOnline,omitempty"`
	IPTVRunning    *bool                   `json:"iptvRunning"`
	Playlist       *bool                   `json:"playlist"`
	WirelessOK     bool                    `json:"wirelessOk"`
	ClientsOK      bool                    `json:"clientsOk"`
	Topology       []Node                  `json:"topology"`
	Proxy          *Proxy                  `json:"proxy"`
	Host           *HostStatus             `json:"-"`
	Containers     []Container             `json:"containers"`
}
type Monitor struct {
	line              *lineMonitor
	checks            probeChecks
	Journal           *Journal
	analyticsPrevious *proxyTrafficSnapshot
	WANHistory        *WANHistory
	Config            Config
	names             atomic.Pointer[traffic.Names]
	mu                sync.Mutex
	state             State
	previous          [4]*counters
	last              [7]time.Time
	archiveWake       chan struct{}

	leased, wifi   map[string]Client
	recentRates    atomic.Pointer[map[string]*traffic.ClientRate]
	gatewayOwners  map[string]string
	clientOwners   map[string]string
	visibleRates   map[string]*traffic.ClientRate
	proxyPrevious  *proxyTrafficSnapshot
	proxyCache     proxyMetadata
	proxyRates     []*Rate
	dockerPrevious map[string]DockerSample
	Analytics      *Analytics
}

const (
	maxObservedRateHistory = 1200
	maxProxyRateGap        = 60 * time.Second
)

func NewMonitor(c Config, names traffic.Names) *Monitor {
	m := &Monitor{Config: c, archiveWake: make(chan struct{}, 1)}
	if c.LineMonitoring {
		m.line = newLineMonitor(c)
	}
	m.names.Store(&names)
	return m
}

func (m *Monitor) Names() traffic.Names {
	if n := m.names.Load(); n != nil {
		return *n
	}
	return traffic.Names{}
}

// Keep the last valid mapping on read errors. Never mutate a published map.
func (m *Monitor) WatchNames(ctx context.Context, path string) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := traffic.LoadNames(path); err == nil {
				m.names.Store(&n)
			}
		}
	}
}
func (c Config) Echo(ctx context.Context, ip string) icmp.Result {
	return icmp.Echo(ctx, c.PingSocket, ip)
}
func localHealth(old *Health) *Health {
	var lines []string
	for _, p := range []string{"/proc/loadavg", "/proc/meminfo", "/proc/stat", "/sys/class/thermal/thermal_zone0/temp"} {
		body, e := os.ReadFile(p)
		if e == nil {
			lines = append(lines, string(body))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return health(strings.Join(lines, "\n"), old)
}
func (m *Monitor) merge() {
	out := map[string]Client{}
	for id, v := range m.leased {
		out[id] = v
	}
	for id, v := range m.wifi {
		v.IP = out[id].IP
		v.Hostname = out[id].Hostname
		out[id] = v
	}
	m.state.Clients = []Client{}
	names := m.Names()
	for id, c := range out {
		if label := names.Label(id, c.IP); label != "" {
			c.Hostname = label
			c.Identified = true
		}
		m.state.Clients = append(m.state.Clients, c)
	}
	sort.Slice(m.state.Clients, func(i, j int) bool {
		a, b := m.state.Clients[i], m.state.Clients[j]
		if (a.Online == nil) != (b.Online == nil) {
			return a.Online != nil
		}
		return a.MAC < b.MAC
	})
}
func (m *Monitor) Read(ctx context.Context) State {
	// Only live telemetry can request an early archive. The worker never
	// blocks a page load, even while the previous CSV is being processed.
	if ctx.Err() == nil {
		select {
		case m.archiveWake <- struct{}{}:
		default:
		}
	}
	s := m.read(ctx, liveProbes, false)
	if m.line != nil {
		m.line.apply(&s)
	}
	return s
}

func (m *Monitor) Overview(ctx context.Context) State {
	if m.line != nil {
		m.line.sample(ctx, true)
		var s State
		m.line.apply(&s)
		return s
	}
	return m.read(ctx, gatewayProbe, false)
}

func (m *Monitor) Radios(ctx context.Context, refresh bool) *AccessPoint {
	return m.read(ctx, radioProbe, refresh).AccessPoint
}

const (
	liveProbes   = -1
	gatewayProbe = 1
	radioProbe   = 2
	idleProbe    = -2
)

func (m *Monitor) read(ctx context.Context, only int, refreshAP bool) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := &m.state
	c := m.Config
	now := time.Now()
	s.Topology = c.Topology
	if ctx.Err() != nil {
		result := *s
		result.Series = append([]*Rate{}, s.Series...)
		result.PhysicalSeries = append([]*Rate(nil), s.PhysicalSeries...)
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	run := func(slot int, seconds int, fn func()) {
		if only == idleProbe {
			if slot > radioProbe {
				return
			}
		} else if only != liveProbes && only != slot && !(only == gatewayProbe && slot == 6) {
			return
		}
		if refreshAP && slot == radioProbe {
			seconds = 2 // Coalesce simultaneous manual refreshes.
		}
		if now.Sub(m.last[slot]) < time.Duration(seconds)*time.Second {
			return
		}
		m.last[slot] = now
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	oldWAN := s.WANStatus
	var newCounters [4]*counters
	var countersRead, gatewayRead bool
	run(0, 5, func() {
		body, err := c.Gateway.read(ctx, interfaces)
		at := time.Now()
		countersRead = true
		if err == nil {
			for j, iface := range []string{c.Interfaces.WAN, c.Interfaces.Physical, c.Interfaces.LAN, c.Interfaces.IPTV} {
				newCounters[j] = netdev(string(body), iface, at)
			}
		}
	})
	batch := observationBatch{at: now}
	applyRates := func() {
		i := c.Interfaces
		targets := []**Rate{&s.WAN, &s.Physical, &s.LAN, &s.IPTV}

		for j, curr := range newCounters {
			if j == 1 || j == 0 && i.Physical == "" || j == 2 {
				batch.addPort([]string{i.WAN, i.Physical, i.LAN}[j], m.previous[j], curr)
			}
			*targets[j] = rate(m.previous[j], curr)
			m.previous[j] = curr
		}
		missing := 0
		if s.At != 0 {
			missing = int((now.Unix()-s.At+2)/5) - 1
			if missing > 0 {
				missing = min(maxObservedRateHistory, missing)
			} else {
				missing = 0
			}
		}
		s.Series = appendRateHistory(s.Series, s.WAN, missing)
		if i.Physical != "" && i.Physical != i.WAN {
			s.PhysicalSeries = appendRateHistory(s.PhysicalSeries, s.Physical, missing)
		}
		s.At = now.Unix()
	}
	run(gatewayProbe, 30, func() {
		old := s.Gateway
		s.Gateway = nil
		m.leased, m.gatewayOwners = nil, nil
		s.ClientsOK = false
		body, _ := c.Gateway.read(ctx, clients)
		gatewayRead = true
		s.WANProbed = true
		head, wan, _ := strings.Cut(string(body), "__WAN__")
		s.WANStatus = parseWAN(wan)
		data, h, ok := strings.Cut(head, "__HEALTH__")
		if ok {
			leases, owners := leases(data, now)
			if leases != nil && !strings.Contains(data, "__LEASE_ERROR__") {
				m.leased, m.gatewayOwners = leases, owners
				s.ClientsOK = true
			}
			s.Gateway = health(h, old)
		}

	})
	run(6, 30, func() {
		s.GatewayMS = c.Echo(ctx, c.Gateway.Address).MS
		if m.line != nil {
			return
		}
		s.InternetMS = nil
		s.InternetOnline = nil
		if c.PingTarget != "" {
			latency := c.Echo(ctx, c.PingTarget).MS
			if ctx.Err() == nil {
				s.InternetMS = latency
				if latency != nil {
					online := true
					s.InternetOnline = &online
				}
			}
		}
	})
	run(radioProbe, 30, func() {
		old := s.AccessPoint
		s.AccessPoint = nil
		m.wifi = nil
		s.WirelessOK = false
		if c.AccessPoint.Address == "" {
			return
		}
		body, err := c.AccessPoint.read(ctx, wireless)
		if err == nil {
			var oldHealth *Health
			if old != nil {
				oldHealth = old.Health
			}
			data, h, ok := strings.Cut(string(body), "__HEALTH__")
			var current *Health
			if ok {
				current = health(h, oldHealth)
			}
			ap, wifi, wirelessOK := parseAccessPointProbe(data, current, c.AccessPoint.Address, now)
			s.AccessPoint = ap
			if wirelessOK {
				m.wifi = wifi
				s.WirelessOK = true
			}
		}
	})
	run(3, 60, func() {
		s.Rules, s.IPTVRunning = nil, nil
		s.Playlist = playlist(ctx, c.PlaylistURL)
		body, err := c.Gateway.read(ctx, firewall)
		if err == nil {
			data, p, ok := strings.Cut(string(body), "__IPTV__")
			if ok {
				s.Rules = rules(data)
				if status := strings.TrimSpace(p); status != "running" && status != "stopped" {
					return
				}
				running := strings.TrimSpace(p) == "running"
				s.IPTVRunning = &running

			}
		}
	})
	previous := m.proxyPrevious
	var cur *proxyTrafficSnapshot
	var proxyRead bool
	run(4, 10, func() {
		proxyRead = true
		proxy := m.proxyCache.read(ctx, c, now)
		if ctx.Err() != nil {
			s.Proxy = m.recordProxy(nil, time.Now())
			m.proxyCache = proxyMetadata{}
			return
		}
		s.Proxy = m.recordProxy(proxy, time.Now())
		cur = m.proxyPrevious
	})
	run(5, 10, func() {
		s.Server = localHealth(s.Server)
		s.Host = hostStatus(s.Server)
		s.Containers, m.dockerPrevious = containerRates(readDocker(ctx, c), m.dockerPrevious, c.ContainerLinks)
	})
	wg.Wait()
	if ctx.Err() != context.Canceled {
		if gatewayRead {
			m.checks.gateway.set(now, s.Gateway != nil && s.ClientsOK)
		}
		if countersRead {
			m.checks.interfaces.set(now, (c.Interfaces.WAN == "" || newCounters[0] != nil) && (c.Interfaces.Physical == "" || newCounters[1] != nil))
		}
		if m.last[radioProbe].Equal(now) {
			m.checks.ap.set(now, s.AccessPoint != nil && s.WirelessOK)
		}
	}
	if gatewayRead {
		if changedLink(oldWAN, s.WANStatus) {
			if !countersRead {
				s.Series = appendRateHistory(s.Series, nil, 0)
				if len(s.PhysicalSeries) > 0 {
					s.PhysicalSeries = appendRateHistory(s.PhysicalSeries, nil, 0)
				}
			}
			m.previous[0], m.previous[1] = nil, nil
			s.WAN, s.Physical = nil, nil
		}
		if m.WANHistory != nil && s.WANStatus != nil {
			m.WANHistory.record(ctx, now, s.WANStatus)
		}
	}
	if countersRead {
		if s.WANStatus != nil && !s.WANStatus.Up {
			newCounters[0], newCounters[1] = nil, nil
		}
		applyRates()
	}
	m.merge()
	m.updateClientRates(previous, cur, proxyRead, time.Now())
	if gatewayRead && ctx.Err() == nil && s.ClientsOK && (c.AccessPoint.Address == "" || s.WirelessOK && now.Sub(m.last[radioProbe]) < time.Minute) {
		batch.clients = s.Clients
	}
	batch.interrupted = gatewayRead && batch.clients == nil || m.last[radioProbe].Equal(now) && c.AccessPoint.Address != "" && !s.WirelessOK
	m.Journal.record(batch)
	if m.Analytics != nil && proxyRead {
		m.recordAnalytics(ctx, cur, now)
	}
	s.Sources, _ = m.SourceHealth(time.Now())
	result := *s
	result.Series = append([]*Rate{}, s.Series...)
	result.PhysicalSeries = append([]*Rate(nil), s.PhysicalSeries...)
	return result
}

func appendRateHistory(series []*Rate, rate *Rate, missing int) []*Rate {
	if missing > 0 {
		series = append(series, make([]*Rate, min(maxObservedRateHistory, missing))...)
	}
	series = append(series, rate)
	if len(series) > maxObservedRateHistory {
		series = series[len(series)-maxObservedRateHistory:]
	}
	return series
}

// recordProxy derives proxy-only throughput from two complete OpenClash
// connection snapshots. Connection counters are cumulative, so only stable
// proxy-attributed connections with monotonic byte counts contribute. Every
// unavailable, reset or stale interval remains a nil point so callers can
// render a real gap instead of substituting WAN traffic or zero.
func (m *Monitor) recordProxy(proxy *Proxy, at time.Time) *Proxy {
	if at.IsZero() {
		at = time.Now()
	}
	var rate *Rate
	if proxy == nil || proxy.snapshot == nil {
		m.proxyPrevious = nil
	} else {
		current := proxy.snapshot
		if current.at.IsZero() {
			current = &proxyTrafficSnapshot{
				at:          at,
				connections: current.connections,
			}
		}
		if m.proxyPrevious != nil {
			missing := min(maxObservedRateHistory, int(current.at.Sub(m.proxyPrevious.at).Seconds()/10)-1)
			if missing > 0 {
				m.proxyRates = append(m.proxyRates, make([]*Rate, missing)...)
			}
		}
		rate = proxyRateDelta(m.proxyPrevious, current)
		m.proxyPrevious = current
	}
	m.proxyRates = append(m.proxyRates, rate)
	if len(m.proxyRates) > maxObservedRateHistory {
		trimmed := make([]*Rate, maxObservedRateHistory)
		copy(trimmed, m.proxyRates[len(m.proxyRates)-maxObservedRateHistory:])
		m.proxyRates = trimmed
	}
	if proxy != nil {
		proxy.Rates = append([]*Rate(nil), m.proxyRates...)
	}
	return proxy
}

// Only count a new connection if its start time falls inside this interval.
// Removed or unclassified connections cannot invalidate other measured bytes.
func proxyDelta(previous, current *proxyTrafficSnapshot, id string, c proxyTrafficCounters) (uint64, uint64, bool) {
	if c.unknown || (!c.isProxy && !c.direct) {
		return 0, 0, false
	}
	old, ok := previous.connections[id]
	if !ok {
		if !c.started.After(previous.at) || c.started.After(current.at) {
			return 0, 0, false
		}
		return c.upload, c.download, true
	}
	if old.unknown || old.isProxy != c.isProxy || old.direct != c.direct || old.exit != c.exit || !old.started.Equal(c.started) || c.upload < old.upload || c.download < old.download {
		return 0, 0, false
	}
	return c.upload - old.upload, c.download - old.download, true
}

func validInterval(previous, current *proxyTrafficSnapshot) bool {
	return previous != nil && current != nil && !previous.at.IsZero() && current.at.After(previous.at) && current.at.Sub(previous.at) <= maxProxyRateGap
}
func proxyRateDelta(previous, current *proxyTrafficSnapshot) *Rate {
	if !validInterval(previous, current) {
		return nil
	}
	var upload, download uint64
	incomplete := false
	for id, c := range previous.connections {
		if next, ok := current.connections[id]; c.unknown || c.isProxy && (!ok || !next.isProxy) {
			incomplete = true
		}
	}
	for id, c := range current.connections {
		if c.unknown {
			incomplete = true
		}
		if !c.isProxy {
			continue
		}
		up, down, ok := proxyDelta(previous, current, id, c)
		if !ok {
			incomplete = true
			continue
		}
		if up > ^uint64(0)-upload || down > ^uint64(0)-download {
			return nil
		}
		upload += up
		download += down
	}
	if incomplete && upload == 0 && download == 0 {
		return nil
	}
	seconds := current.at.Sub(previous.at).Seconds()
	return &Rate{Up: float64(upload) / seconds, Down: float64(download) / seconds, At: current.at.Unix()}
}
