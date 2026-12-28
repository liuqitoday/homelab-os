package traffic

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestClientThroughputUsesMeasuredIntervalsAndHonestWindows(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "client.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base := time.Date(2026, 12, 28, 12, 0, 0, 0, Beijing)
	cidrs := testCIDRs(t)
	for _, sample := range []struct {
		at     time.Time
		tx, rx uint64
	}{
		{base, 100_000_000, 200_000_000},
		{base.Add(5 * time.Minute), 137_500_000, 275_000_000},
	} {
		if err := Capture(t.Context(), db, sample.at, sampleCSV(sample.tx, sample.rx), cidrs, 90); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadClientThroughput(t.Context(), db, "02:00:00:00:00:01", "192.0.2.5", "1h", base.Add(6*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Points) != 1 || got.Points[0].DownMbps != 2 || got.Points[0].UpMbps != 1 ||
		got.TotalDownBytes != 75_000_000 || got.TotalUpBytes != 37_500_000 ||
		got.PeakDownMbps != 2 || got.PeakUpMbps != 1 || got.ProxyAttribution {
		t.Fatalf("unexpected client throughput: %+v", got)
	}
	if _, err := ReadClientThroughput(t.Context(), db, "02:00:00:00:00:01", "", "7d", base.Add(6*time.Minute)); !errors.Is(err, ErrRange) {
		t.Fatalf("7d without hourly rollups must be unavailable, got %v", err)
	}
	if _, err := ReadClientThroughput(t.Context(), db, "02:00:00:00:00:02", "192.0.2.5", "1h", base.Add(6*time.Minute)); !errors.Is(err, ErrNoClientSamples) {
		t.Fatalf("a reused IP must not join a different MAC, got %v", err)
	}
	byIP, err := ReadClientThroughput(t.Context(), db, "", "192.0.2.5", "1h", base.Add(6*time.Minute))
	if err != nil || len(byIP.Points) != 1 || byIP.TotalDownBytes != got.TotalDownBytes {
		t.Fatalf("IP-only request lost its sample: %+v, %v", byIP, err)
	}
}
