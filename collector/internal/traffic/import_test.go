package traffic

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func testCIDRs(t *testing.T) []*net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR("192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	return []*net.IPNet{n}
}

func TestParseCSVUsesHeaderAndAggregatesRows(t *testing.T) {
	data := "\ufeff\"rx_bytes\"\t\"ip\"\t\"mac\"\t\"family\"\t\"tx_bytes\"\t\"proto\"\t\"port\"\t\"conns\"\n\"7\"\t\"192.0.2.5\"\t\"02:00:00:00:00:01\"\t\"ipv4\"\t\"3\"\t\"tcp\"\t\"443\"\t\"1\"\n\"11\"\t\"192.0.2.5\"\t\"02:00:00:00:00:01\"\t\"ipv4\"\t\"5\"\t\"tcp\"\t\"443\"\t\"2\"\n"
	rows, err := parseCSV(bytes.NewBufferString(data), 2, testCIDRs(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows", len(rows))
	}
	for _, r := range rows {
		if r.tx != 8 || r.rx != 18 || r.conns != 3 {
			t.Fatalf("unexpected aggregate: %+v", r)
		}
	}
}

func TestImportArchiveLeavesPriorSnapshotOnInvalidReplacement(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "traffic.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := filepath.Join(dir, "snapshot.csv")
	header := "\"family\"\t\"proto\"\t\"port\"\t\"mac\"\t\"ip\"\t\"conns\"\t\"rx_bytes\"\t\"tx_bytes\"\n"
	body := header + "\"ipv4\"\t\"tcp\"\t\"443\"\t\"02:00:00:00:00:01\"\t\"192.0.2.5\"\t\"1\"\t\"7\"\t\"3\"\n"
	if err = os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err = ImportArchive(db, "2026-01-01", path, 1, testCIDRs(t)); err != nil {
		t.Fatal(err)
	}
	if err = ImportArchive(db, "2026-01-01", path, 2, testCIDRs(t)); err == nil {
		t.Fatal("expected row count rejection")
	}
	s, err := ReadSnapshot(t.Context(), db, "2026-01-01", Names{})
	if err != nil {
		t.Fatal(err)
	}
	if s.TX != 3 || s.RX != 7 || len(s.Devices) != 1 {
		t.Fatalf("prior snapshot changed: %+v", s)
	}
}

func TestDateValidationAndMissingSnapshot(t *testing.T) {
	for _, value := range []string{"2026-02-28", "2024-02-29"} {
		if !validDate(value) {
			t.Fatalf("expected valid date %q", value)
		}
	}
	for _, value := range []string{"2026-02-29", "2026-13-01", "2026-1-01", "../2026-01-01"} {
		if validDate(value) {
			t.Fatalf("accepted invalid date %q", value)
		}
	}
	db, err := Open(filepath.Join(t.TempDir(), "traffic.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = ReadSnapshot(t.Context(), db, "2026-01-01", Names{}); err != ErrSnapshotNotFound {
		t.Fatalf("expected missing snapshot error, got %v", err)
	}
}

func TestHistoryDifferencesRawRowsAndMarksResetAndMissing(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := filepath.Join(dir, "snapshot.csv")
	write := func(tx string) {
		t.Helper()
		data := "family\tproto\tport\tmac\tip\tconns\trx_bytes\ttx_bytes\n" + "ipv4\ttcp\t443\t02:00:00:00:00:01\t192.0.2.5\t1\t7\t" + tx + "\n"
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("10")
	if err = ImportArchive(db, "2026-01-01", path, 1, testCIDRs(t)); err != nil {
		t.Fatal(err)
	}
	write("15")
	if err = ImportArchive(db, "2026-01-02", path, 1, testCIDRs(t)); err != nil {
		t.Fatal(err)
	}
	write("3")
	if err = ImportArchive(db, "2026-01-04", path, 1, testCIDRs(t)); err != nil {
		t.Fatal(err)
	}
	h, err := ReadHistory(t.Context(), db, "2026-01-01", "2026-01-04", Names{})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Points) != 4 || h.TX == nil || *h.TX != 15 || *h.RX != 7 || h.Points[0].Kind != "day" || h.Points[1].TX == nil || *h.Points[1].TX != 5 || h.Points[2].Kind != "missing" || h.Points[3].Kind != "reset" {
		t.Fatalf("unexpected history: %+v", h)
	}
}

func TestImportRequiresExplicitLocalNetwork(t *testing.T) {
	_, err := parseCSV(bytes.NewBufferString("family\tproto\tport\tmac\tip\tconns\trx_bytes\ttx_bytes\nipv4\ttcp\t443\t02:00:00:00:00:01\t192.0.2.5\t1\t1\t1\n"), 1, nil)
	if err == nil {
		t.Fatal("empty CIDR configuration must not import empty/ambiguous data")
	}
}
