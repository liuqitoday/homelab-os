package observe

import (
	"context"
	"database/sql"
	"log"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab-os/collector/internal/traffic"
)

type State struct {
	At             int64        `json:"at"`
	WAN            *Rate        `json:"wan"`
	Physical       *Rate        `json:"physical"`
	LAN            *Rate        `json:"lan"`
	IPTV           *Rate        `json:"iptv"`
	Series         []*Rate      `json:"series"`
	PhysicalSeries []*Rate      `json:"physicalSeries,omitempty"`
	Clients        []Client     `json:"clients"`
	Rules          []Rule       `json:"rules"`
	Gateway        *Health      `json:"gateway"`
	AccessPoint    *AccessPoint `json:"accessPoint"`
	Server         *Health      `json:"server"`
	GatewayMS      *float64     `json:"gatewayMs"`
	InternetMS     *float64     `json:"internetMs"`
	InternetOnline *bool        `json:"internetOnline,omitempty"`
	IPTVRunning    *bool        `json:"iptvRunning"`
	Playlist       *bool        `json:"playlist"`
	WirelessOK     bool         `json:"wirelessOk"`
	ClientsOK      bool         `json:"clientsOk"`
	Topology       []Node       `json:"topology"`
	Proxy          *Proxy       `json:"proxy"`
	Containers     []Container  `json:"containers"`
}
type Monitor struct {
	Config   Config
	Names    traffic.Names
	mu       sync.Mutex
	state    State
	previous [4]*counters
	last     [5]time.Time

	leased, wifi  map[string]Client
	proxyPrevious *proxyTrafficSnapshot
	proxyRates    []*Rate
}

const (
	maxObservedRateHistory = 1200
	maxProxyRateGap        = 60 * time.Second
)

func (m *Monitor) Run(ctx context.Context, db *sql.DB, cidrs []*net.IPNet, retention int) {
	if m.Config.Gateway.Address == "" {
		return
	}
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		data, err := m.Config.Gateway.read(ctx, archive)
		if err == nil {
			err = traffic.Capture(ctx, db, time.Now(), data, cidrs, retention)
		}
		if err != nil && ctx.Err() == nil {
			log.Print("traffic sample unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func ping(ctx context.Context, ip string) *float64 {
	if ip == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "ping", "-n", "-c", "1", "-W", "2", ip)
	cmd.Env = []string{"LC_ALL=C"}
	body, e := cmd.Output()
	if e != nil {
		return nil
	}
	_, part, ok := strings.Cut(string(body), "time=")
	if !ok {
		return nil
	}
	v, _, _ := strings.Cut(part, " ")
	ms, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return nil
	}
	return &ms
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
	for id, c := range out {
		if label := m.Names.Label(id, c.IP); label != "" {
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
	return m.read(ctx, false)
}

func (m *Monitor) Radios(ctx context.Context, refresh bool) *AccessPoint {
	return m.read(ctx, refresh).AccessPoint
}

func (m *Monitor) read(ctx context.Context, refreshAP bool) State {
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
		if refreshAP && slot == 2 {
			seconds = 2 // Coalesce simultaneous manual refreshes.
		}
		if now.Sub(m.last[slot]) < time.Duration(seconds)*time.Second {
			return
		}
		m.last[slot] = now
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	run(0, 5, func() {
		body, err := c.Gateway.read(ctx, interfaces)
		at := time.Now()
		i := c.Interfaces
		targets := []**Rate{&s.WAN, &s.Physical, &s.LAN, &s.IPTV}

		for j, iface := range []string{i.WAN, i.Physical, i.LAN, i.IPTV} {
			var curr *counters
			if err == nil {
				curr = netdev(string(body), iface, at)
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

	})
	run(1, 30, func() {
		old := s.Gateway
		s.Gateway = nil
		m.leased = nil
		s.ClientsOK = false
		body, _ := c.Gateway.read(ctx, clients)
		data, h, ok := strings.Cut(string(body), "__HEALTH__")
		if ok {
			leases := leases(data, now)
			if leases != nil {
				m.leased = leases
				s.ClientsOK = true
			}
			s.Gateway = health(h, old)
		}
		s.Server = localHealth(s.Server)
		s.GatewayMS = ping(ctx, c.Gateway.Address)
		s.InternetMS = nil
		s.InternetOnline = nil
		if c.PingTarget != "" {
			latency := ping(ctx, c.PingTarget)
			if ctx.Err() == nil {
				s.InternetMS = latency
				if latency != nil {
					online := true
					s.InternetOnline = &online
				}
			}
		}
	})
	run(2, 30, func() {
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
	run(4, 20, func() {
		proxy := c.proxy(ctx)
		if ctx.Err() != nil {
			return
		}
		s.Proxy = m.recordProxy(proxy, time.Now())
		if ctx.Err() != nil {
			return
		}
		s.Containers = containers(ctx, c.DockerSocket)
	})
	wg.Wait()
	m.merge()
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

func proxyRateDelta(previous, current *proxyTrafficSnapshot) *Rate {
	if previous == nil || current == nil || previous.at.IsZero() || current.at.IsZero() {
		return nil
	}
	elapsed := current.at.Sub(previous.at)
	if elapsed <= 0 || elapsed > maxProxyRateGap {
		return nil
	}
	previousProxy, currentProxy := 0, 0
	for _, connection := range previous.connections {
		if connection.unknown {
			return nil
		}
		if connection.isProxy {
			previousProxy++
		}
	}
	for _, connection := range current.connections {
		if connection.unknown {
			return nil
		}
		if connection.isProxy {
			currentProxy++
		}
	}
	if previousProxy == 0 && currentProxy == 0 {
		return &Rate{At: current.at.Unix()}
	}
	if previousProxy != currentProxy {
		return nil
	}

	var upload, download uint64
	matched := 0
	for id, before := range previous.connections {
		if !before.isProxy {
			continue
		}
		after, ok := current.connections[id]
		if !ok {
			return nil
		}
		if !after.isProxy || after.upload < before.upload || after.download < before.download {
			return nil
		}
		uploadDelta := after.upload - before.upload
		downloadDelta := after.download - before.download
		if uploadDelta > ^uint64(0)-upload || downloadDelta > ^uint64(0)-download {
			return nil
		}
		upload += uploadDelta
		download += downloadDelta
		matched++
	}
	for id, after := range current.connections {
		if !after.isProxy {
			continue
		}
		before, ok := previous.connections[id]
		if !ok || !before.isProxy {
			return nil
		}
	}
	if matched == 0 || matched != previousProxy {
		return nil
	}
	seconds := elapsed.Seconds()
	return &Rate{
		Up:   float64(upload) / seconds,
		Down: float64(download) / seconds,
		At:   current.at.Unix(),
	}
}
