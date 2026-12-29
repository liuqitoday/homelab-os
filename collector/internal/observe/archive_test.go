package observe

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"homelab-os/collector/internal/traffic"
)

func TestRestartNearHour(t *testing.T) {
	hour := time.Date(2026, 12, 28, 10, 0, 0, 0, traffic.Beijing)
	prior := hour.Add(-2 * time.Minute)
	next := nextArchive(hour, prior, false)
	if next.Sub(prior) != traffic.MinInterval || !nextArchive(next, prior, false).Equal(next) || !nextArchive(next, next, false).Equal(hour.Add(time.Hour)) {
		t.Fatalf("restart delayed or repeated sample: %v", next)
	}
}

func TestArchiveIdleDayWakeAndFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewMonitor(Config{}, traffic.Names{})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var mu sync.Mutex
		var recorded []time.Time
		snapshot := func() []time.Time { mu.Lock(); defer mu.Unlock(); return append([]time.Time(nil), recorded...) }
		go m.runArchive(ctx, start, func(at time.Time) error {
			mu.Lock()
			recorded = append(recorded, at)
			mu.Unlock()
			return errors.New("gateway offline")
		})
		synctest.Wait()
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		calls := snapshot()
		if len(calls) != 24 {
			t.Fatalf("idle probes = %d", len(calls))
		}
		for i, at := range calls {
			if at.Sub(start) != time.Duration(i+1)*time.Hour {
				t.Fatalf("idle probe %d: %v", i, at)
			}
		}
		time.Sleep(21 * time.Minute)
		m.Overview(ctx)
		m.Radios(ctx, false)
		stopped, stop := context.WithCancel(ctx)
		stop()
		m.Read(stopped)
		synctest.Wait()
		if len(snapshot()) != 24 {
			t.Fatal("auxiliary or canceled request woke archive")
		}
		wake := func() {
			for i := 0; i < 20; i++ {
				m.archiveWake <- struct{}{}
			}
			synctest.Wait()
		}
		wake()
		time.Sleep(299 * time.Second)
		wake()
		if calls := snapshot(); len(calls) != 25 {
			t.Fatalf("failed probe burst: %d", len(calls))
		}
		time.Sleep(time.Second)
		wake()
		if len(snapshot()) != 26 {
			t.Fatal("didn't resume after five minutes")
		}
		time.Sleep(32 * time.Minute)
		wake()
		if len(snapshot()) != 26 {
			t.Fatal("duplicate probe immediately before hour")
		}
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if calls := snapshot(); len(calls) != 27 || calls[26].Sub(start) != 25*time.Hour {
			t.Fatalf("idle did not resume on the hour: %v", calls)
		}
	})
}

func TestOnlyTelemetryRequestsEarlyCapture(t *testing.T) {
	m := NewMonitor(Config{}, traffic.Names{})
	for i := range m.last {
		m.last[i] = time.Now()
	}
	m.Read(t.Context())
	select {
	case <-m.archiveWake:
	default:
		t.Fatal("live telemetry did not wake archive")
	}
}
