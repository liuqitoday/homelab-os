package traffic

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func sampleCSV(tx, rx uint64) []byte {
	return []byte(fmt.Sprintf("family\tproto\tport\tmac\tip\tconns\trx_bytes\ttx_bytes\nipv4\ttcp\t443\t02:00:00:00:00:01\t192.0.2.5\t1\t%d\t%d\n", rx, tx))
}

func TestCaptureMarksBaselineSamplesFrozenAndReset(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "samples.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base := time.Date(2026, 12, 27, 12, 0, 0, 0, Beijing)
	steps := []struct {
		after  time.Duration
		tx, rx uint64
		kind   string
	}{
		{0, 100, 50, "baseline"},
		{5 * time.Minute, 110, 70, "sample"},
		{10 * time.Minute, 110, 70, "stale"},
		{11 * time.Minute, 4, 2, "reset"},
	}
	for _, step := range steps {
		if err = Capture(t.Context(), db, base.Add(step.after), sampleCSV(step.tx, step.rx), testCIDRs(t), 90); err != nil {
			t.Fatalf("capture %s: %v", step.kind, err)
		}
		var kind string
		if err = db.QueryRow("SELECT kind FROM samples WHERE stamp=?", base.Add(step.after).Unix()).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		if kind != step.kind {
			t.Fatalf("at %s got %q, want %q", step.after, kind, step.kind)
		}
	}
	result, err := ReadSamples(t.Context(), db, base.Unix()-1, base.Add(20*time.Minute).Unix(), Names{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Points) != len(steps) || result.Points[0].TX != nil || result.Points[1].TX == nil || *result.Points[1].TX != 10 || *result.Points[1].RX != 20 || result.Points[2].TX != nil || result.Points[3].TX != nil {
		t.Fatalf("sample gaps or counters were misrepresented: %+v", result.Points)
	}
	if result.TX == nil || result.RX == nil || *result.TX != 10 || *result.RX != 20 {
		t.Fatalf("unexpected measured totals: %+v", result)
	}
}

func TestReadSamplesRejectsInvalidRange(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "samples.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, bounds := range [][2]int64{{0, 60}, {60, 60}, {60, 60 + 86401}} {
		if _, err = ReadSamples(t.Context(), db, bounds[0], bounds[1], Names{}); err != ErrRange {
			t.Errorf("accepted invalid sample range %v: %v", bounds, err)
		}
	}
}

func TestHistoryUsesCoverageTimeAndPrefersArchives(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "samples.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	base := time.Date(2026, 12, 27, 0, 0, 0, 0, Beijing)
	cidrs := testCIDRs(t)
	// Six-minute samples cover the entire day despite having only 240 points.
	for i := 0; i <= 240; i++ {
		if err := Capture(ctx, db, base.Add(time.Duration(i)*6*time.Minute), sampleCSV(uint64(100+i), 1), cidrs, 90); err != nil {
			t.Fatal(err)
		}
	}
	// Cross the following midnight between observations: don't assign the
	// unmeasurable split to either day.
	for i, after := range []time.Duration{5 * time.Minute, 23*time.Hour + 58*time.Minute, 24*time.Hour + 3*time.Minute, 24*time.Hour + 8*time.Minute} {
		if err := Capture(ctx, db, base.Add(24*time.Hour+after), sampleCSV(uint64(350+i*10), 1), cidrs, 90); err != nil {
			t.Fatal(err)
		}
	}
	const first, last = "2026-12-27", "2026-12-29"
	got, err := ReadHistory(ctx, db, first, last, Names{})
	if err != nil || len(got.Points) != 3 || got.Points[0].Kind != "measured" || got.Points[0].Measured != 240 || got.Points[1].Kind != "incomplete" || got.Points[2].Kind != "incomplete" || got.TX == nil || *got.TX != 260 {
		t.Fatalf("unexpected sampled history: %+v (%v)", got, err)
	}
	archiveFile := filepath.Join(t.TempDir(), "snapshot.csv")
	if err := os.WriteFile(archiveFile, sampleCSV(500, 1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ImportArchive(db, first, archiveFile, 1, cidrs); err != nil {
		t.Fatal(err)
	}
	got, err = ReadHistory(ctx, db, "2026-12-01", last, Names{})
	if err != nil || got.TX == nil || *got.TX != 520 || len(got.Devices) != 1 || got.Devices[0].TX != 520 {
		t.Fatalf("archive overlap must not add sampled totals: %+v (%v)", got, err)
	}
}

func TestLatestClientRatesUseActualIntervalAndNeverBackfill(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "rates.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	start := time.Date(2026, 12, 27, 12, 0, 0, 0, Beijing)
	for i, up := range []uint64{5, 75000005, 75000005, 1} {
		at := start.Add(time.Duration(i) * 10 * time.Minute)
		if err := Capture(t.Context(), db, at, sampleCSV(up, 12), testCIDRs(t), 90); err != nil {
			t.Fatal(err)
		}
		rates, err := LatestClientRates(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		if i != 1 {
			if len(rates) != 0 {
				t.Fatalf("step %d backfilled rates", i)
			}
			continue
		}
		r := rates["02:00:00:00:00:01"]
		if r == nil || r.Start != start.UnixMilli() || r.End != at.UnixMilli() || r.TxMbps == nil || *r.TxMbps != 1 || r.RxMbps == nil || *r.RxMbps != 0 {
			t.Fatalf("unexpected interval: %+v", r)
		}
	}
}

func TestIdleRatesOnlyWithVerifiedCapture(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "rates.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, Beijing)
	for i, up := range []uint64{1, 2, 2} {
		body := append(sampleCSV(up, 1), []byte("ipv4\ttcp\t443\t02:00:00:00:00:02\t192.0.2.6\t1\t42\t23\n")...)
		rates, err := CaptureWithRates(t.Context(), db, at.Add(time.Duration(i)*LiveInterval), body, testCIDRs(t), 90)
		if err != nil {
			t.Fatal(err)
		}
		idle := rates["02:00:00:00:00:02"]
		if i == 1 {
			if idle == nil || idle.TxMbps == nil || *idle.TxMbps != 0 || idle.RxMbps == nil || *idle.RxMbps != 0 {
				t.Fatal("missing measured zero")
			}
		} else if len(rates) != 0 {
			t.Fatal("baseline or frozen capture returned rates")
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM usage").Scan(&count); err != nil || count != 1 {
		t.Fatal("idle devices must not grow the usage archive")
	}
}
