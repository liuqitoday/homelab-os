package observe

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	icmp "homelab-os/collector/internal/probe"
)

const (
	lineInterval = 30 * time.Second
	lineFresh    = 60 * time.Second
)

type LinePing struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Host  string `json:"host"`
	At    int64  `json:"at,omitempty"`
	icmp.Result
}

func lineTargets() []LinePing {
	return []LinePing{
		{ID: "cn", Label: "阿里云", Host: icmp.AliDNS},
		{ID: "apple", Label: "Apple", Host: icmp.Apple},
		{ID: "cloudflare", Label: "Cloudflare", Host: icmp.Cloudflare},
		{ID: "google", Label: "Google", Host: icmp.Google},
		{ID: "github", Label: "GitHub", Host: "github.com"},
	}
}

// A single HTTPS HEAD via the collector's normal network path. Do not use
// proxy-controller delay endpoints, follow redirects or reuse an old TLS session.
var githubClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func githubProbe(ctx context.Context) icmp.Result {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) }})
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://github.com/robots.txt", nil)
	if err != nil {
		return icmp.Result{}
	}
	start := time.Now()
	res, err := githubClient.Do(req)
	if err != nil {
		return icmp.Result{Lost: sent.Load() && ctx.Err() == context.DeadlineExceeded}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 400 {
		return icmp.Result{}
	}
	return icmp.Reply(float64(time.Since(start).Microseconds()) / 1000)
}

type lineMonitor struct {
	echo    func(context.Context, string) icmp.Result
	github  func(context.Context) icmp.Result
	history *lineHistory
	// Only probe requests wait for a round. Live telemetry never does.
	round    sync.Mutex
	lastFull time.Time
	mu       sync.Mutex
	latest   []LinePing
	measured time.Time
	result   lineStatus
}

func newLineMonitor(c Config) *lineMonitor {
	return &lineMonitor{echo: c.Echo, github: githubProbe, history: newLineHistory()}
}

type lineStatus struct {
	online *bool
	ms     *float64
}

// HTTPS can confirm reachability, but a TLS request is not an ICMP RTT.
// Prefer the primary echo, then another measured echo in target order.
func lineResult(pings []LinePing) lineStatus {
	online := true
	https := false
	lost := 0
	for _, p := range pings {
		if p.ID == "github" {
			https = p.MS != nil
			continue
		}
		if p.MS != nil {
			return lineStatus{online: &online, ms: p.MS}
		}
		if p.Lost {
			lost++
		}
	}
	if https || lost == 4 {
		return lineStatus{online: &https}
	}
	return lineStatus{}
}

// A single request fans out to the five fixed targets, independent of
// gateway SSH reads. Idle rounds stop after the first successful echo.
func (l *lineMonitor) measure(ctx context.Context, full bool) []LinePing {
	p := lineTargets()
	var wg sync.WaitGroup
	for i := range p {
		if !full && p[i].ID == "github" {
			continue
		}
		if !full && i == 0 {
			p[i].Result = l.echo(ctx, p[i].Host)
			if p[i].MS != nil || ctx.Err() != nil {
				return p
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p[i].ID == "github" {
				p[i].Result = l.github(ctx)
			} else {
				p[i].Result = l.echo(ctx, p[i].Host)
			}
		}()
	}
	wg.Wait()
	if !full && ctx.Err() == nil {
		// Confirm a possible outage only. No idle HTTPS on a working line.
		if r := lineResult(p); r.online != nil && !*r.online {
			p[len(p)-1].Result = l.github(ctx)
		}
	}
	return p
}

func (l *lineMonitor) sample(ctx context.Context, full bool) {
	l.round.Lock()
	defer l.round.Unlock()
	now := time.Now()
	if ctx.Err() != nil || full && now.Sub(l.lastFull) < lineInterval {
		return
	}
	// A round just before the hour cannot satisfy the next hour's sample.
	// Both kinds of rounds publish under the same lock, including across :00.
	if !full && l.measured.Truncate(time.Hour).Equal(now.Truncate(time.Hour)) && l.result.online != nil {
		return
	}
	l.collect(ctx, full, now)
}

// A path view needs one external RTT, not a new five-target round. Share
// the last measurement with the overview and hourly worker, including loss.
func (m *Monitor) Line(ctx context.Context) State {
	l := m.line
	if l == nil {
		return State{}
	}
	l.round.Lock()
	defer l.round.Unlock()
	now := time.Now()
	if ctx.Err() == nil && now.Sub(l.measured) >= lineInterval {
		l.collect(ctx, false, now)
	}
	var s State
	l.apply(&s)
	if s.InternetMS != nil {
		s.LinePings = []LinePing{{ID: "internet", Label: "外网", At: l.measured.UnixMilli(), Result: icmp.Reply(*s.InternetMS)}}
	} else {
		s.LinePings = []LinePing{{ID: "internet", Label: "外网"}}
	}
	return s
}

// Caller holds round.
func (l *lineMonitor) collect(ctx context.Context, full bool, now time.Time) {
	p := l.measure(ctx, full)
	if ctx.Err() != nil {
		return
	}
	result := lineResult(p)
	at := time.Now()
	l.mu.Lock()
	if full {
		l.lastFull = now
		for i := range p {
			p[i].At = at.UnixMilli()
		}
		l.latest = p
	}
	l.measured, l.result = at, result
	l.mu.Unlock()
	if result.online != nil {
		l.history.record(at, *result.online, result.ms)
	}
}

func (l *lineMonitor) apply(s *State) {
	now := time.Now()
	l.mu.Lock()
	s.InternetMS, s.InternetOnline = nil, nil
	if age := now.Sub(l.measured); age >= 0 && age < lineFresh {
		s.InternetOnline = l.result.online
		s.InternetMS = l.result.ms
	}
	s.LinePings = l.latest
	if len(s.LinePings) == 0 || now.UnixMilli() < s.LinePings[0].At || now.UnixMilli()-s.LinePings[0].At >= lineFresh.Milliseconds() {
		s.LinePings = lineTargets()
	}
	l.mu.Unlock()
	s.WANHours = l.history.snapshot(now)
}

func (l *lineMonitor) run(ctx context.Context, db *sql.DB) {
	go l.history.run(ctx, db)
	for ctx.Err() == nil {
		l.sample(ctx, false)
		next := time.Now().Truncate(time.Hour).Add(time.Hour)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}
