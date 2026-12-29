package observe

import (
	"fmt"
	"homelab-os/collector/internal/traffic"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestVisibleClientRates(t *testing.T) {
	const ip = "192.0.2.1"
	at := time.Now()
	owners := map[string]string{ip: "one"}
	prev := &proxyTrafficSnapshot{at: at, connections: map[string]proxyTrafficCounters{"proxy": {source: ip, isProxy: true, upload: 10}}}
	cur := &proxyTrafficSnapshot{at: at.Add(10 * time.Second), connections: map[string]proxyTrafficCounters{
		"proxy":   {source: ip, isProxy: true, upload: 1250010},
		"direct":  {source: ip, direct: true, started: at.Add(time.Second), download: 2500000},
		"other":   {source: "192.0.2.2", direct: true, started: at.Add(time.Second), download: 500},
		"reject":  {source: ip, started: at.Add(time.Second), download: 500},
		"unknown": {source: ip, unknown: true, started: at.Add(time.Second), download: 500},
		"older":   {source: ip, isProxy: true, started: at.Add(-time.Minute), download: 500},
	}}
	r := visibleClientRates(prev, cur, owners)["one"]
	if r == nil || r.TxMbps == nil || *r.TxMbps != 1 || r.RxMbps == nil || *r.RxMbps != 2 {
		t.Fatalf("bad attribution: %+v", r)
	}
	if visibleClientRates(nil, cur, owners) != nil {
		t.Fatal("missing baseline")
	}
	cur.at = at.Add(45 * time.Second)
	if visibleClientRates(prev, cur, owners) != nil {
		t.Fatal("idle gap")
	}
	cur.at = at.Add(10 * time.Second)
	for _, c := range []proxyTrafficCounters{{source: ip, isProxy: true, upload: 9}, {source: "192.0.2.2", isProxy: true, upload: 99}} {
		cur.connections = map[string]proxyTrafficCounters{"proxy": c}
		if len(visibleClientRates(prev, cur, owners)) != 0 {
			t.Fatal("reset or changed source counted")
		}
	}
}

func TestClientRateOwnership(t *testing.T) {
	at := time.Now()
	online := true
	c := Client{IP: "192.0.2.1", MAC: "a", Online: &online}
	m := &Monitor{}
	m.leased = map[string]Client{"a": c}
	m.gatewayOwners = map[string]string{c.IP: c.MAC}
	m.checks.gateway.set(at, true)
	var prev *proxyTrafficSnapshot
	read := func(i int, want bool) {
		t.Helper()
		now := at.Add(time.Duration(i) * 10 * time.Second)
		cur := &proxyTrafficSnapshot{at: now, connections: map[string]proxyTrafficCounters{"idle": {source: c.IP, direct: true}}}
		m.merge()
		m.updateClientRates(prev, cur, true, now)
		prev = cur
		if (m.state.Clients[0].VisibleRate != nil) != want {
			t.Fatalf("wrong coverage at step %d", i)
		}
	}
	read(0, false)
	read(1, true)
	m.leased["b"] = Client{MAC: "b", IP: c.IP, Online: &online}
	delete(m.gatewayOwners, c.IP)
	read(2, false)
	delete(m.leased, "b")
	m.gatewayOwners[c.IP] = c.MAC
	read(3, false)
	read(4, true)
	delete(m.leased, "a")
	c.MAC = "c"
	m.leased["c"] = c
	m.gatewayOwners[c.IP] = c.MAC
	read(5, false)
	read(6, true)
	read(7, false)
}

func TestDualStackRateAndPartialReset(t *testing.T) {
	at := time.Now()
	const mac = "02:00:00:00:00:01"
	_, owners := leases(`__NEIGH__
192.0.2.1 dev br0 lladdr 02:00:00:00:00:01 REACHABLE
2001:db8::1 dev br0 lladdr 02:00:00:00:00:01 DELAY
192.0.2.2 dev br0 lladdr 02:00:00:00:00:01 STALE
192.0.2.3 dev br0 lladdr 02:00:00:00:00:01 PROBE
192.0.2.3 dev br1 lladdr 02:00:00:00:00:02 REACHABLE`, at)
	if len(owners) != 2 || owners["192.0.2.1"] != mac || owners["2001:db8::1"] != mac {
		t.Fatal("unexpected address attribution")
	}
	prev := &proxyTrafficSnapshot{at: at, connections: map[string]proxyTrafficCounters{
		"v4": {source: proxySourceIP("::ffff:192.0.2.1"), direct: true, download: 1},
		"v6": {source: "2001:db8::1", isProxy: true},
	}}
	cur := &proxyTrafficSnapshot{at: at.Add(10 * time.Second), connections: map[string]proxyTrafficCounters{
		"v4": prev.connections["v4"],
		"v6": {source: "2001:db8::1", isProxy: true, upload: 1250000},
	}}
	r := visibleClientRates(prev, cur, owners)[mac]
	if r == nil || r.TxMbps == nil || *r.TxMbps != 1 || r.RxMbps == nil || *r.RxMbps != 0 {
		t.Fatal("lost idle or IPv6 measurement")
	}
	cur.connections["v4"] = proxyTrafficCounters{source: "192.0.2.1", direct: true}
	r = visibleClientRates(prev, cur, owners)[mac]
	if r == nil || r.TxMbps == nil || *r.TxMbps != 1 || r.RxMbps != nil {
		t.Fatal("partial reset returned a false zero")
	}
}

func TestClientRateReadsShareExistingConnectionProbe(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connections" {
			calls.Add(1)
			fmt.Fprint(w, `{"connections":[]}`)
			return
		}
		fmt.Fprint(w, `{"version":"test"}`)
	}))
	defer server.Close()
	m := NewMonitor(proxyTestConfig(t, server.URL, "Main"), traffic.Names{})
	for slot := range m.last {
		if slot != 4 {
			m.last[slot] = time.Now()
		}
	}
	for range 50 {
		m.Read(t.Context())
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("50 reads issued %d connection probes", got)
	}
}
