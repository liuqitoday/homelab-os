package observe

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

func TestProxyChurnKeepsOnlyMeasuredDeltas(t *testing.T) {
	now := time.Unix(1700000000, 0)
	before := proxySnapshot(now, map[string]proxyTrafficCounters{"keep": {isProxy: true, upload: 10}, "gone": {isProxy: true, download: 4000}})
	after := proxySnapshot(now.Add(10*time.Second), map[string]proxyTrafficCounters{
		"keep": {isProxy: true, upload: 210}, "started": {isProxy: true, download: 300, started: now.Add(time.Second)},
		"no-baseline": {isProxy: true, upload: 5000}, "reject": {upload: 1200}, "direct": {direct: true, download: 800, started: now.Add(time.Second)},
	})
	if got := proxyRateDelta(before, after); got == nil || got.Up != 20 || got.Down != 30 {
		t.Fatalf("incorrect attributed rates: %+v", got)
	}
	var raw []rawProxyConnection
	if err := json.Unmarshal([]byte(`[{"id":"keep","upload":null,"chains":["exit"]},{"id":"dup","upload":1,"download":1,"chains":["exit"]},{"id":"dup","upload":20,"download":20,"chains":["exit"]}]`), &raw); err != nil {
		t.Fatal(err)
	}
	incomplete := proxySnapshot(now.Add(5*time.Second), proxyConnectionCounters(raw))
	if !incomplete.connections["keep"].unknown || !incomplete.connections["dup"].unknown || proxyRateDelta(before, incomplete) != nil {
		t.Fatal("invalid counters established a baseline")
	}
	after.connections = map[string]proxyTrafficCounters{"keep": {direct: true}}
	if proxyRateDelta(before, after) != nil {
		t.Fatal("route change became a measured zero")
	}
}

func TestAnalyticsWindowsAndFailedCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	db, err := traffic.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, err := NewAnalytics(db, storage.Store{Path: path}, "", 90)
	if err != nil {
		t.Fatal(err)
	}
	defer a.reader.Close()
	now := time.Unix(1700000000, 0)
	ctx := context.Background()
	if _, err = a.Report(ctx, "24h", now); err == nil {
		t.Fatal("empty history reported success")
	}
	old := map[usageKey]usage{{country: "JP", via: true, domain: "a.example", node: "exit"}: {up: 500, conns: 1}}
	if err = a.store(ctx, now.Add(-48*time.Hour).Unix(), 10, old); err != nil {
		t.Fatal(err)
	}
	snap := func(s int64) *proxyTrafficSnapshot {
		return proxySnapshot(now.Add(time.Duration(s)*time.Second), map[string]proxyTrafficCounters{
			"proxy":  {isProxy: true, exit: "exit", host: "a.example", upload: uint64(s * 2)},
			"direct": {direct: true, exit: "DIRECT", host: "a.example", download: uint64(s)},
			"reject": {exit: "REJECT", download: uint64(s * 20)},
		})
	}
	first, second, third := snap(0), snap(10), snap(20)
	cancelled, stop := context.WithCancel(ctx)
	stop()
	a.record(cancelled, first, second, nil)
	a.record(ctx, second, third, nil)
	a.record(ctx, third, snap(30), nil)
	r, err := a.Report(ctx, "24h", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	summary := r["summary"].(map[string]int64)
	domains := r["topDomains"].([]map[string]any)
	if summary["totalConns"] != 2 || summary["proxyUp"] != 40 || summary["directDown"] != 20 || len(domains) != 1 || domains[0]["proxyBytes"] != int64(40) || domains[0]["total"] != int64(60) || len(r["countries"].(map[string]countryUsage)) != 0 {
		t.Fatalf("bad window %+v", r)
	}
	week, err := a.Report(ctx, "7d", now.Add(time.Minute))
	if err != nil || week["countries"].(map[string]countryUsage)["JP"].Proxy != 500 {
		t.Fatalf("missing older traffic: %v %v", week, err)
	}
}

func TestDockerResourcesRequireMatchingSamples(t *testing.T) {
	start := time.Unix(1700000000, 0)
	s := DockerSample{ID: "one", Name: "app", State: "running", Network: "bridge", Read: start, CPU: new(uint64(10)), RX: new(uint64(90)), TX: new(uint64(12))}
	first, prev := containerRates([]DockerSample{s}, nil, nil)
	if first[0].CPU != nil || first[0].Up != nil {
		t.Fatal("invented first rate")
	}
	s.Read = start.Add(10 * time.Second)
	s.CPU = new(uint64(2_000_000_010))
	s.RX = new(uint64(40))
	s.TX = new(uint64(112))
	out, _ := containerRates([]DockerSample{s}, prev, nil)
	if out[0].CPU == nil || *out[0].CPU != 20 || out[0].Up == nil || *out[0].Up != 10 || out[0].Down != nil {
		t.Fatalf("bad docker rates %+v", out)
	}
	s.Read = start.Add(time.Minute)
	out, _ = containerRates([]DockerSample{s}, prev, nil)
	if out[0].Up != nil || out[0].CPU != nil {
		t.Fatal("stale sample used")
	}
}
