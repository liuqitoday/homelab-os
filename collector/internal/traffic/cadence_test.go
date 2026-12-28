package traffic

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestHourlyCoverageMidnightAndMixedWindows(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "hour.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base := time.Date(2026, 12, 27, 0, 0, 0, 0, Beijing)
	capture := func(d time.Duration) {
		seconds := uint64(d / time.Second)
		if err := Capture(ctx, db, base.Add(d), sampleCSV(125000*seconds, 250000*seconds), testCIDRs(t), 90); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i <= 24; i++ {
		capture(time.Duration(i) * time.Hour)
	}
	capture(24*time.Hour + 17*time.Minute)
	capture(24*time.Hour + 22*time.Minute)
	end := base.Add(24*time.Hour + 22*time.Minute)
	if at, err := LastSample(ctx, db); err != nil || !at.Equal(end) {
		t.Fatalf("last %v: %v", at, err)
	}
	h, err := ReadHistory(ctx, db, "2026-12-27", "2026-12-28", Names{})
	if err != nil || len(h.Points) != 2 || h.Points[0].Kind != "measured" || h.Points[0].Measured != 24 || *h.Points[0].TX != 86400*125000 || h.Points[1].Kind != "incomplete" || *h.Points[1].TX != 22*60*125000 {
		t.Fatalf("history %+v: %v", h, err)
	}
	tp, err := ReadClientThroughput(ctx, db, "", "192.0.2.5", "6h", end)
	if err != nil || len(tp.Points) != 7 || tp.StepSec != 0 || tp.Points[0].DurationSec != 3600 || tp.Points[5].DurationSec != 1020 || tp.PeakUpMbps != 1 || tp.PeakDownMbps != 2 {
		t.Fatalf("rates %+v: %v", tp, err)
	}
	capture(26 * time.Hour)
	r, err := ReadSamples(ctx, db, base.Add(23*time.Hour+30*time.Minute).Unix(), base.Add(26*time.Hour).Unix(), Names{})
	if err != nil || len(r.Points) != 4 || r.Points[0].Kind != "partial" || r.Points[3].Kind != "gap" || *r.TX != 22*60*125000 || r.Devices[0].TX != *r.TX {
		t.Fatalf("window %+v: %v", r, err)
	}
}

func TestCounterDisappearanceReturnAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "discontinuity.sqlite")
	base := time.Date(2026, 12, 29, 0, 0, 0, 0, Beijing)
	ctx := t.Context()
	for i, v := range []int{1000, -1, -1, 1100, 1110, 2, 5} {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		csv := sampleCSV(uint64(10*i), 5)
		if i >= 1 {
			csv = append(csv, fmt.Appendf(nil, "ipv4\ttcp\t80\t02:00:00:00:00:01\t192.0.2.5\t1\t0\t7\n")...)
		}
		if v >= 0 {
			csv = append(csv, fmt.Appendf(nil, "ipv4\ttcp\t443\t02:00:00:00:00:02\t192.0.2.6\t1\t5\t%d\n", v)...)
		}
		err = Capture(ctx, db, base.Add(time.Duration(i)*time.Hour), csv, testCIDRs(t), 90)
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	res, err := ReadSamples(ctx, db, base.Unix(), base.Add(6*time.Hour).Unix(), Names{})
	if err != nil || len(res.Points) != 6 || res.Points[0].Kind != "incomplete" || res.Points[2].Kind != "incomplete" || res.Points[4].Kind != "incomplete" || *res.TX != 80 || len(res.Devices) != 2 || res.Devices[0].TX != 67 || res.Devices[1].TX != 13 {
		t.Fatalf("samples %+v: %v", res, err)
	}
	h, err := ReadHistory(ctx, db, "2026-12-29", "2026-12-29", Names{})
	if err != nil || h.Points[0].Kind != "incomplete" || *h.TX != 80 {
		t.Fatalf("history %+v: %v", h, err)
	}
}
