package traffic

import (
	"path/filepath"
	"testing"
)

func TestArchiveIsolationAcrossRangeAndMonth(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, day := range []string{"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05", "2026-02-01"} {
		if _, err = db.Exec("INSERT INTO snapshots VALUES(?,'','ok')", day); err != nil {
			t.Fatal(err)
		}
		for k, v := range map[string]int{"a": []int{10, -1, 50, 3, -1, 2}[i], "b": i + 1} {
			if v < 0 {
				continue
			}
			mac := "02:00:00:00:00:01"
			if k == "b" {
				mac = "02:00:00:00:00:02"
			}
			if _, err = db.Exec("INSERT INTO counters VALUES(?,?,'ipv4','udp','53',?,'192.0.2.1',?,0,1)", day, k, mac, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, day := range []string{"2026-01-02", "2026-01-03", "2026-01-04"} {
		h, err := ReadHistory(t.Context(), db, day, day, Names{})
		if err != nil || h.TX == nil || *h.TX != 1 || h.Points[0].Kind != "incomplete" || len(h.Devices) != 1 {
			t.Fatal(h, err)
		}
	}
	h, err := ReadHistory(t.Context(), db, "2026-01-31", "2026-02-01", Names{})
	if err != nil || h.TX == nil || *h.TX != 8 || h.Points[1].Kind != "day" {
		t.Fatal(h, err)
	}
}
