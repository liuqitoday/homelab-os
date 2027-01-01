package observe

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	icmp "homelab-os/collector/internal/probe"
	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

func TestLineOverviewSharedRoundsAndFreshness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewMonitor(Config{LineMonitoring: true}, traffic.Names{})
		var hits, heads atomic.Int32
		m.line.echo = func(_ context.Context, host string) icmp.Result {
			hits.Add(1)
			if host == icmp.AliDNS {
				return icmp.Reply(8.31)
			}
			return icmp.Result{Lost: true}
		}
		m.line.github = func(context.Context) icmp.Result { heads.Add(1); return icmp.Reply(70) }
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				s := m.Overview(t.Context())
				if len(s.LinePings) != 5 || s.LinePings[4].ID != "github" || s.LinePings[4].MS == nil || *s.LinePings[4].MS != 70 || !s.LinePings[2].Lost || s.InternetMS == nil || *s.InternetMS != 8.31 || len(s.WANHours) != 1 || s.WANHours[0].Samples != 1 {
					t.Error("missing measured overview")
				}
			})
		}
		wg.Wait()
		time.Sleep(29 * time.Second)
		m.Overview(t.Context())
		if hits.Load() != 4 || heads.Load() != 1 || len(m.archiveWake) != 0 || !m.last[gatewayProbe].IsZero() {
			t.Fatal("repeated request woke gateway, archive or another probe")
		}
		time.Sleep(time.Second)
		m.Overview(t.Context())
		if hits.Load() != 8 || heads.Load() != 2 {
			t.Fatal("did not refresh")
		}
		time.Sleep(lineFresh)
		var s State
		m.line.apply(&s)
		if s.InternetMS != nil || s.InternetOnline != nil || s.LinePings[0].MS != nil || s.LinePings[2].Lost || len(s.WANHours) != 1 || s.WANHours[0].Online != 2 {
			t.Fatal("stale ping or missing history")
		}
	})
}

func TestPathLatencySharesSamplesWithoutRefreshingGateway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewMonitor(Config{LineMonitoring: true}, traffic.Names{})
		var hits, heads atomic.Int32
		m.line.echo = func(context.Context, string) icmp.Result { hits.Add(1); return icmp.Reply(0) }
		m.line.github = func(context.Context) icmp.Result { heads.Add(1); return icmp.Reply(120) }
		for range 3 {
			s := m.Line(t.Context())
			if len(s.LinePings) != 1 || s.LinePings[0].ID != "internet" || s.LinePings[0].MS == nil || *s.LinePings[0].MS != 0 {
				t.Fatal("missing measured path")
			}
		}
		if hits.Load() != 1 || heads.Load() != 0 {
			t.Fatal("path should use one echo")
		}
		time.Sleep(lineInterval)
		s := m.Overview(t.Context())
		p := m.Line(t.Context())
		if hits.Load() != 5 || heads.Load() != 1 || s.LinePings[0].At != p.LinePings[0].At || len(m.archiveWake) != 0 || !m.last[gatewayProbe].IsZero() {
			t.Fatal("path ignored overview cache or requested SSH observation")
		}
		time.Sleep(lineInterval)
		m.line.echo = func(context.Context, string) icmp.Result { return icmp.Result{} }
		if m.Line(t.Context()).LinePings[0].MS != nil {
			t.Fatal("old RTT survived failed path measurement")
		}
	})
}

func TestIdleLineAndConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLineMonitor(Config{})
		l.github = func(context.Context) icmp.Result { t.Error("idle HTTPS"); return icmp.Result{} }
		var count atomic.Int32
		l.echo = func(context.Context, string) icmp.Result { count.Add(1); return icmp.Reply(1) }
		l.sample(t.Context(), false)
		if count.Load() != 1 {
			t.Fatal("idle sample must start with just the primary")
		}
		time.Sleep(time.Hour)
		l.echo = func(_ context.Context, host string) icmp.Result {
			if host == icmp.Google {
				return icmp.Reply(21)
			}
			return icmp.Result{Lost: true}
		}
		l.sample(t.Context(), false)
		time.Sleep(time.Hour)
		l.github = func(context.Context) icmp.Result { return icmp.Result{} }
		l.echo = func(context.Context, string) icmp.Result { return icmp.Result{Lost: true} }
		l.sample(t.Context(), false)
		time.Sleep(time.Hour)
		l.echo = func(_ context.Context, host string) icmp.Result {
			if host == icmp.Apple {
				return icmp.Result{}
			}
			return icmp.Result{Lost: true}
		}
		l.sample(t.Context(), false)
		var s State
		l.apply(&s)
		if s.InternetOnline != nil || len(s.WANHours) != 3 || *s.WANHours[1].MaxLatency != 21 || s.WANHours[2].MaxLatency != nil || s.WANHours[2].Online != 0 || s.WANHours[2].Samples != 1 {
			t.Fatalf("missing data treated as a reply or outage: %+v", s.WANHours)
		}
		p := lineTargets()
		for i := range p {
			p[i].Lost = true
		}
		p[4].Result = icmp.Reply(12)
		if r := lineResult(p); r.online == nil || !*r.online || r.ms != nil {
			t.Fatal("HTTPS is reachability evidence, not a direct RTT")
		}
	})
}

func TestLineCancellationAndHourBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLineMonitor(Config{})
		ctx, cancel := context.WithCancel(t.Context())
		l.github = func(context.Context) icmp.Result { cancel(); return icmp.Reply(42) }
		l.echo = func(context.Context, string) icmp.Result { return icmp.Reply(8) }
		time.Sleep(time.Until(time.Now().Truncate(time.Hour).Add(time.Hour - 10*time.Second)))
		l.sample(ctx, true)
		if !l.lastFull.IsZero() || len(l.history.snapshot(time.Now())) != 0 {
			t.Fatal("cancelled request consumed a round")
		}
		l.github = func(context.Context) icmp.Result { return icmp.Reply(42) }
		l.sample(t.Context(), true)
		time.Sleep(10 * time.Second)
		l.echo = func(_ context.Context, host string) icmp.Result {
			if host == icmp.Apple {
				return icmp.Reply(7)
			}
			return icmp.Result{}
		}
		l.sample(t.Context(), false)
		l.sample(t.Context(), false)
		hours := l.history.snapshot(time.Now())
		if len(hours) != 2 || hours[1].Samples != 1 || hours[1].MaxLatency == nil || *hours[1].MaxLatency != 7 {
			t.Fatalf("skipped or duplicated hour: %+v", hours)
		}
	})
}

func TestLineHistoryRetryRestartYearBoundary(t *testing.T) {
	ctx := t.Context()
	site := storage.Store{Path: filepath.Join(t.TempDir(), "isolated.sqlite")}
	db, err := site.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prev := time.Date(2026, 12, 31, 23, 0, 0, 0, traffic.Beijing)
	start := prev.Add(time.Hour)
	h := newLineHistory()
	h.record(prev.Add(-23*time.Hour), true, new(1.5))
	h.record(prev, true, new(12.123))
	if err = h.flush(ctx, db, prev); err != nil {
		t.Fatal(err)
	}
	h = newLineHistory()
	at := prev.Add(time.Minute)
	h.record(at, false, nil)
	if err = h.load(ctx, db, at); err != nil {
		t.Fatal(err)
	}
	h.record(start, true, new(7.123))
	h.record(start, true, new(7.123))
	h.record(start.Add(time.Minute), true, new(4.0))
	reader, err := site.Reader()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if h.flush(ctx, reader, start) == nil {
		t.Fatal("write through read-only reader")
	}
	if len(h.dirty) != 2 {
		t.Fatal("dropped failed write")
	}
	if err = h.flush(ctx, db, start); err != nil {
		t.Fatal(err)
	}

	after := newLineHistory()
	now := start.Add(2 * time.Minute)
	if err = after.load(ctx, reader, now); err != nil {
		t.Fatal(err)
	}
	got := after.snapshot(now)
	if len(got) != 2 || got[0].Online != 1 || got[0].Samples != 2 || *got[0].MaxLatency != 12.123 || got[1].Samples != 2 || *got[1].MaxLatency != 7.123 {
		t.Fatalf("bad restart: %+v", got)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM wan_hours").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestLineHistoryIsolatesBadHoursAndPreservesMissingPeaks(t *testing.T) {
	ctx := t.Context()
	db, err := (storage.Store{Path: filepath.Join(t.TempDir(), "hours.sqlite")}).Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Unix(100*3600+60, 0)
	if _, err = db.Exec(`INSERT INTO wan_hours VALUES (96,1,1,9000,345600000), (97,'bad',1,30,349200000), (100,3,3,77000,360600000)`); err != nil {
		t.Fatal(err)
	}
	h := newLineHistory()
	if err = h.load(ctx, db, now); err != nil {
		t.Fatal(err)
	}
	if got := h.snapshot(now); len(got) != 1 || got[0].Hour != 96 {
		t.Fatalf("invalid hours not isolated: %+v", got)
	}
	h.record(now.Add(-2*time.Hour), true, nil)
	h.record(now.Add(-time.Hour), false, nil)
	h.record(now, true, new(0.0))
	if err = h.flush(ctx, db, now); err != nil {
		t.Fatal(err)
	}
	h = newLineHistory()
	if err = h.load(ctx, db, now); err != nil {
		t.Fatal(err)
	}
	got := h.snapshot(now)
	if len(got) != 4 || got[1].Online != 1 || got[1].MaxLatency != nil || got[2].Online != 0 || got[2].MaxLatency != nil || got[3].MaxLatency == nil || *got[3].MaxLatency != 0 {
		t.Fatalf("incorrect after reload: %+v", got)
	}
}
