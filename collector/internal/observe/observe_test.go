package observe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func proxySnapshot(at time.Time, connections map[string]proxyTrafficCounters) *proxyTrafficSnapshot {
	return &proxyTrafficSnapshot{at: at, connections: connections}
}

func TestProxyRateDeltaCountsOnlyStableProxyConnections(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	previous := proxySnapshot(start, map[string]proxyTrafficCounters{
		"proxy-a": {upload: 100, download: 200, isProxy: true},
		"direct":  {upload: 1_000, download: 1_000, isProxy: false},
		"reject":  {upload: 500, download: 500, isProxy: false},
	})
	current := proxySnapshot(start.Add(10*time.Second), map[string]proxyTrafficCounters{
		"proxy-a": {upload: 1_200, download: 5_200, isProxy: true},
		"direct":  {upload: 9_000, download: 9_000, isProxy: false},
		"reject":  {upload: 8_000, download: 8_000, isProxy: false},
	})
	got := proxyRateDelta(previous, current)
	if got == nil || got.At != current.at.Unix() || got.Up != 110 || got.Down != 500 {
		t.Fatalf("proxy rate mismatch: %+v", got)
	}
}

func TestRateHistoryKeepsGapsAndPhysicalHistoryIndependent(t *testing.T) {
	logical := appendRateHistory(
		[]*Rate{{Up: 1, Down: 2, At: 1_700_000_000}},
		&Rate{Up: 3, Down: 4, At: 1_700_000_015},
		2,
	)
	physical := appendRateHistory(
		[]*Rate{{Up: 5, Down: 6, At: 1_700_000_000}},
		&Rate{Up: 7, Down: 8, At: 1_700_000_015},
		1,
	)
	if len(logical) != 4 || logical[1] != nil || logical[2] != nil || logical[3].Up != 3 {
		t.Fatalf("logical WAN history gaps mismatch: %+v", logical)
	}
	if len(physical) != 3 || physical[1] != nil || physical[2].Up != 7 {
		t.Fatalf("physical WAN history gaps mismatch: %+v", physical)
	}
	if logical[0].Up != 1 || physical[0].Up != 5 {
		t.Fatalf("logical and physical histories were mixed: logical=%+v physical=%+v", logical, physical)
	}

	bounded := appendRateHistory(make([]*Rate, maxObservedRateHistory), &Rate{At: 1_700_000_020}, 2)
	if len(bounded) != maxObservedRateHistory || bounded[len(bounded)-1].At != 1_700_000_020 {
		t.Fatalf("rate history bound mismatch: len=%d tail=%+v", len(bounded), bounded[len(bounded)-1])
	}
}

func TestProxyRateDeltaLeavesMissingResetAndStaleGaps(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	proxyConnection := map[string]proxyTrafficCounters{
		"proxy-a": {upload: 1_000, download: 2_000, isProxy: true},
	}
	previous := proxySnapshot(start, proxyConnection)

	tests := []struct {
		name     string
		previous *proxyTrafficSnapshot
		current  *proxyTrafficSnapshot
	}{
		{name: "first sample", current: previous},
		{name: "missing current", previous: previous},
		{
			name:     "upload reset",
			previous: previous,
			current: proxySnapshot(start.Add(20*time.Second), map[string]proxyTrafficCounters{
				"proxy-a": {upload: 999, download: 2_100, isProxy: true},
			}),
		},
		{
			name:     "download reset",
			previous: previous,
			current: proxySnapshot(start.Add(20*time.Second), map[string]proxyTrafficCounters{
				"proxy-a": {upload: 1_100, download: 1_999, isProxy: true},
			}),
		},
		{
			name:     "stale gap",
			previous: previous,
			current: proxySnapshot(start.Add(maxProxyRateGap+time.Second), map[string]proxyTrafficCounters{
				"proxy-a": {upload: 2_000, download: 3_000, isProxy: true},
			}),
		},
		{
			name:     "new connection without baseline",
			previous: proxySnapshot(start, map[string]proxyTrafficCounters{"direct": {upload: 10, download: 20}}),
			current:  proxySnapshot(start.Add(20*time.Second), proxyConnection),
		},
		{
			name:     "connection removed",
			previous: previous,
			current:  proxySnapshot(start.Add(20*time.Second), map[string]proxyTrafficCounters{}),
		},
		{
			name:     "new proxy connection changes snapshot set",
			previous: previous,
			current: proxySnapshot(start.Add(20*time.Second), map[string]proxyTrafficCounters{
				"proxy-a": {upload: 1_100, download: 2_100, isProxy: true},
				"proxy-b": {upload: 10, download: 20, isProxy: true},
			}),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := proxyRateDelta(test.previous, test.current); got != nil {
				t.Fatalf("missing/reset interval produced %+v", got)
			}
		})
	}

	empty := proxyRateDelta(
		proxySnapshot(start, map[string]proxyTrafficCounters{}),
		proxySnapshot(start.Add(20*time.Second), map[string]proxyTrafficCounters{}),
	)
	if empty == nil || empty.Up != 0 || empty.Down != 0 || empty.At != start.Add(20*time.Second).Unix() {
		t.Fatalf("valid empty connection samples should measure zero: %+v", empty)
	}
}

func TestMonitorRecordProxyBuildsHistoryAndNullGaps(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	monitor := &Monitor{}
	first := &Proxy{snapshot: proxySnapshot(start, map[string]proxyTrafficCounters{
		"proxy-a": {upload: 1_000, download: 2_000, isProxy: true},
	})}
	if got := monitor.recordProxy(first, start); got == nil || len(got.Rates) != 1 || got.Rates[0] != nil {
		t.Fatalf("first proxy snapshot did not establish a null baseline: %+v", got)
	}

	secondAt := start.Add(20 * time.Second)
	second := &Proxy{snapshot: proxySnapshot(secondAt, map[string]proxyTrafficCounters{
		"proxy-a": {upload: 2_000, download: 6_000, isProxy: true},
	})}
	if got := monitor.recordProxy(second, secondAt); got == nil || len(got.Rates) != 2 ||
		got.Rates[1] == nil || got.Rates[1].Up != 50 || got.Rates[1].Down != 200 {
		t.Fatalf("second proxy snapshot did not derive bytes/sec: %+v", got)
	}
	if len(first.Rates) != 1 {
		t.Fatalf("recording a later sample mutated an older returned proxy: %+v", first.Rates)
	}

	missingAt := start.Add(40 * time.Second)
	if got := monitor.recordProxy(nil, missingAt); got != nil || len(monitor.proxyRates) != 3 || monitor.proxyRates[2] != nil {
		t.Fatalf("missing proxy poll did not preserve a null gap: proxy=%+v rates=%+v", got, monitor.proxyRates)
	}

	recoveredAt := start.Add(60 * time.Second)
	recovered := &Proxy{snapshot: proxySnapshot(recoveredAt, map[string]proxyTrafficCounters{
		"proxy-a": {upload: 2_100, download: 6_100, isProxy: true},
	})}
	if got := monitor.recordProxy(recovered, recoveredAt); got == nil || len(got.Rates) != 4 ||
		got.Rates[2] != nil || got.Rates[3] != nil {
		t.Fatalf("recovery baseline fabricated a rate: %+v", got)
	}
}

func TestMonitorProxyRateHistoryStaysBounded(t *testing.T) {
	monitor := &Monitor{}
	start := time.Unix(1_700_000_000, 0)
	for i := 0; i <= maxObservedRateHistory; i++ {
		monitor.recordProxy(nil, start.Add(time.Duration(i)*20*time.Second))
	}
	if len(monitor.proxyRates) != maxObservedRateHistory {
		t.Fatalf("proxy rate history len=%d, want %d", len(monitor.proxyRates), maxObservedRateHistory)
	}
	for i, rate := range monitor.proxyRates {
		if rate != nil {
			t.Fatalf("gap %d was filled: %+v", i, rate)
		}
	}
}

func TestProxyConnectionCountersUseLeafFirstAttribution(t *testing.T) {
	raw := []rawProxyConnection{
		{ID: "proxy", Upload: 10, Download: 20, Chains: []string{"Provider Exit", "Main", "GLOBAL"}},
		{ID: "direct", Upload: 30, Download: 40, Chains: []string{"DIRECT", "Main", "GLOBAL"}},
		{ID: "reject", Upload: 50, Download: 60, Chains: []string{"REJECT", "Main", "GLOBAL"}},
		{ID: "pass", Upload: 55, Download: 65, Chains: []string{"PASS", "Main", "GLOBAL"}},
		{ID: "compatible", Upload: 60, Download: 70, Chains: []string{"COMPATIBLE", "Main", "GLOBAL"}},
		{ID: "unknown", Upload: 70, Download: 80},
		{ID: "invalid/id", Upload: 90, Download: 100, Chains: []string{"Provider Exit"}},
	}
	got := proxyConnectionCounters(raw)
	if len(got) != 6 {
		t.Fatalf("connection snapshot len=%d: %+v", len(got), got)
	}
	if !got["proxy"].isProxy || got["direct"].isProxy || got["reject"].isProxy ||
		got["pass"].isProxy || got["compatible"].isProxy || got["unknown"].isProxy {
		t.Fatalf("leaf-first proxy attribution mismatch: %+v", got)
	}
	if !got["unknown"].unknown || !got["pass"].unknown || got["direct"].unknown || got["reject"].unknown {
		t.Fatal("missing attribution must remain distinct from explicit direct and rejected traffic")
	}
	now := time.Now()
	if proxyRateDelta(proxySnapshot(now, got), proxySnapshot(now.Add(time.Second), got)) != nil {
		t.Fatal("unknown connections cannot establish an idle proxy rate")
	}
	if got["proxy"].upload != 10 || got["proxy"].download != 20 {
		t.Fatalf("connection byte counters changed: %+v", got["proxy"])
	}
}

func TestProxyConnectionsFailureIsMissingNotEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"version":"v-test"}`)
		case "/connections":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/proxies":
			fmt.Fprint(w, `{"proxies":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := proxyTestConfig(t, server.URL, "")
	got := cfg.proxy(context.Background())
	if got == nil || got.Version != "v-test" || got.Connections != nil || got.snapshot != nil {
		t.Fatalf("failed connection snapshot was treated as valid: %+v", got)
	}
	monitor := &Monitor{}
	recorded := monitor.recordProxy(got, time.Unix(1_700_000_000, 0))
	if recorded == nil || len(recorded.Rates) != 1 || recorded.Rates[0] != nil {
		t.Fatalf("missing connection snapshot did not record a null gap: %+v", recorded)
	}
}
