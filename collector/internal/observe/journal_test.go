package observe

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

func TestJobIsolationAndReadOnlyHealth(t *testing.T) {
	m := NewMonitor(Config{}, traffic.Names{})
	m.Config.Gateway.Address = "192.0.2.1"
	m.Config.AccessPoint.Address = "192.0.2.2"
	m.Config.Interfaces.WAN = "wan"
	for _, p := range []probe{dailyExport, rawDatabases, closedMonth} {
		args, e := m.Config.Gateway.sshArgs(p)
		s := strings.Join(args, " ")
		if e != nil || strings.Contains(s, "/run/homelab") || !strings.Contains(s, "-oControlPath=none") {
			t.Fatal("job still depends on daemon", p)
		}
	}
	now := time.Now()
	if v, ok := m.SourceHealth(now); ok || v["gateway"].Status != "pending" {
		t.Fatal(v)
	}
	for _, c := range []*check{&m.checks.gateway, &m.checks.ap, &m.checks.interfaces, &m.checks.traffic} {
		c.set(now, true)
	}
	if _, ok := m.SourceHealth(now); !ok {
		t.Fatal("unhealthy")
	}
	if v, ok := m.SourceHealth(now.Add(2 * time.Hour)); ok || v["ap"].Status != "stale" {
		t.Fatal(v)
	}
	m.checks.traffic.set(now, false)
	if v, ok := m.SourceHealth(now); ok || v["traffic"].Status != "unavailable" || len(m.archiveWake) > 0 {
		t.Fatal(v)
	}
}
func TestObservedHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.sqlite")
	db, err := traffic.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader, err := traffic.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	j := NewJournal(db, reader, 90)
	ctx := t.Context()
	now := time.Unix(1700000000, 0)
	mac := "02:00:00:00:00:01"
	online := true
	c := Client{MAC: mac, Online: &online, IP: "192.0.2.2"}
	b := observationBatch{at: now, clients: []Client{c}}
	b.addPort("wan", &counters{1, 2, now.Add(-time.Hour)}, &counters{5, 8, now})
	b.addPort("bad", &counters{5, 2, now.Add(-time.Minute)}, &counters{1, 8, now})
	if len(b.ports) != 1 || b.ports[0].duration != 3600 {
		t.Fatal(b.ports)
	}
	if err = j.write(ctx, b); err != nil {
		t.Fatal(err)
	}
	p, err := j.Ports(ctx, now)
	data, _ := json.Marshal(p)
	if err != nil || !strings.Contains(string(data), `"durationSec":3600`) || !strings.Contains(string(data), `"txBytes":null`) {
		t.Fatal("bad port coverage", err)
	}
	at := now.Unix()
	if _, _, err = j.Events(ctx, at+1, at+40, "", 10, nil); err != ErrNoObservations {
		t.Fatal(err)
	}
	c.IP = "192.0.2.3"
	for _, batch := range []observationBatch{{at: now.Add(time.Minute), clients: []Client{c}}, {at: now.Add(2 * time.Minute), interrupted: true}, {at: now.Add(3 * time.Minute), clients: b.clients}} {
		if err = j.write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	events, _, err := j.Events(ctx, at, at+200, "", 10, nil)
	if err != nil || len(events) != 1 || events[0].Kind != "ip_change" {
		t.Fatal(events, err)
	}
	m := NewMonitor(Config{}, traffic.Names{})
	m.Journal = j
	m.Analytics, err = NewAnalytics(db, storage.Store{Path: path}, "", 90)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Analytics.reader.Close()
	if err = m.Analytics.store(ctx, at, 10, map[usageKey]usage{{mac: mac, domain: "example.org"}: {up: 10}, {mac: "02:00:00:00:00:02", domain: "other.example"}: {down: 50}}); err != nil {
		t.Fatal(err)
	}
	r, err := m.Audit(ctx, now.Add(time.Minute), mac, "1h", "", 0, 0)
	data, _ = json.Marshal(r)
	if err != nil || !strings.Contains(string(data), "example.org") || strings.Contains(string(data), "other.example") {
		t.Fatal(string(data), err)
	}
	if _, err = m.Audit(ctx, now, "", "1h", "", 0, 0); err != traffic.ErrRange {
		t.Fatal("missing mac")
	}
}
