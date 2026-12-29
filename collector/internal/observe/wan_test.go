package observe

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homelab-os/collector/internal/traffic"
)

const wanFixture = `00000000-0000-0000-0000-000000000001
17 ppp-test
__WAN4__
{"up":true,"proto":"pppoe","device":"port0","l3_device":"ppp-test","ipv4-address":[{"address":"192.0.2.7"}]}
__WAN6__
{"up":true,"l3_device":"ppp-test","ipv6-address":[{"address":"2001:db8::5","mask":64}],"ipv6-prefix":[{"address":"2001:db8:1::","mask":56,"preferred":0},{"address":"2001:db8:2::1","mask":56}]}
__WAN6__
{"up":true,"l3_device":"other","ipv6-prefix":[{"address":"2001:db8:1::","mask":64}]}
__LINKS__
17 ppp-test`

func TestWANSessionAndDelegation(t *testing.T) {
	w := parseWAN(wanFixture)
	if w == nil || w.session == "" || w.IPv4 != "192.0.2.7" || w.Prefix != "2001:db8:2::/56" {
		t.Fatal("incorrect WAN assignment")
	}
	unstable := parseWAN(strings.Replace(wanFixture, "17 ppp-test", "21 ppp-test", 1))
	if unstable.session != "" || !changedLink(w, unstable) || !changedLink(w, nil) || !changedLink(nil, w) {
		t.Fatal("unstable interface retained its baseline")
	}
	if parseWAN("__WAN4__{}") != nil || parseWAN("bad") != nil {
		t.Fatal("missing state became offline")
	}
	if off := parseWAN(strings.Replace(wanFixture, "true", "false", 1)); off.Up || off.IPv4 != "" || off.Prefix != "" || !changedLink(w, off) {
		t.Fatal("stale offline assignment")
	}
}

func TestWANHistoryRestartRetentionAndDamage(t *testing.T) {
	db, err := traffic.Open(filepath.Join(t.TempDir(), "fixture.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 12, 31, 15, 59, 0, 0, time.UTC)
	read := func(raw string, now time.Time) int {
		h, err := NewWANHistory(db)
		if err != nil {
			t.Fatal(err)
		}
		w := parseWAN(raw)
		h.observe(context.Background(), now, w)
		if w.Redials == nil {
			return -1
		}
		return *w.Redials
	}
	if read(wanFixture, at) != -1 || read(wanFixture, at.Add(time.Second)) != 0 {
		t.Fatal("baseline or restart counted as a reconnect")
	}
	if _, err = db.Exec("CREATE TRIGGER no_write BEFORE INSERT ON wan_checkpoint BEGIN SELECT RAISE(ABORT,'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	next := strings.ReplaceAll(wanFixture, "17 ppp-test", "18 ppp-test")
	if read(wanFixture, at) != 0 || read(next, at) != -1 {
		t.Fatal("unchanged poll wrote state or failed save exposed a count")
	}
	if _, err = db.Exec("DROP TRIGGER no_write"); err != nil {
		t.Fatal(err)
	}
	if read(next, at) != 1 || read(next, at.Add(time.Minute)) != 1 || read(next, at.AddDate(0, 0, 89)) != 1 || read(next, at.AddDate(0, 0, 90)) != 0 {
		t.Fatal("incorrect reconnect retention")
	}
	var raw string
	if err = db.QueryRow("SELECT journal FROM wan_checkpoint").Scan(&raw); err != nil || strings.Contains(raw, "192.0.2.") || strings.Contains(raw, "2001:db8:") || strings.Contains(raw, "ppp-test") {
		t.Fatal("unexpected journal contents")
	}
	if _, err = db.Exec("UPDATE wan_checkpoint SET journal='{}'"); err != nil {
		t.Fatal(err)
	}
	if read(next, at.AddDate(0, 0, 91)) != -1 {
		t.Fatal("damaged history was reported as valid")
	}
}
