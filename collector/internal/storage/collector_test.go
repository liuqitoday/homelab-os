package storage_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"homelab-os/collector/internal/observe"
	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

func TestRemoteCollector(t *testing.T) {
	ctx := t.Context()
	local := filepath.Join(t.TempDir(), "unused.sqlite")
	s := storage.StartTestServer(t, local)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.Maintain(ctx, "init", "")
	check(err)
	db, err := s.Open(ctx)
	check(err)
	defer db.Close()
	reader, err := s.Reader()
	check(err)
	defer reader.Close()
	check(reader.PingContext(ctx))
	if _, err = reader.ExecContext(ctx, "DELETE FROM samples"); err == nil {
		t.Fatal("write through reader")
	}
	const mac = "02:00:00:00:00:01"
	const body = "family\tproto\tport\tmac\tip\tconns\trx_bytes\ttx_bytes\n4\ttcp\t443\t" + mac + "\t192.0.2.5\t1\t25\t"
	_, block, _ := net.ParseCIDR("192.0.2.0/24")
	nets := []*net.IPNet{block}
	now := time.Date(2026, 1, 21, 10, 30, 0, 0, traffic.Beijing)
	for i, n := range []string{"20", "35"} {
		check(traffic.Capture(ctx, db, now.Add(time.Duration(i-1)*traffic.LiveInterval), []byte(body+n+"\n"), nets, 90))
	}
	got, err := traffic.ReadClientThroughput(ctx, reader, mac, "", "1h", now)
	check(err)
	if got.TotalUpBytes != 15 {
		t.Fatalf("client: %+v", got)
	}
	_, err = traffic.ReadSamples(ctx, reader, now.Add(-time.Hour).Unix(), now.Unix(), traffic.Names{})
	check(err)
	csv := filepath.Join(t.TempDir(), "day.csv")
	check(os.WriteFile(csv, []byte(body+"12\n"), 0600))
	check(traffic.ImportArchive(db, "2026-01-01", csv, 1, nets))
	h, err := traffic.ReadHistory(ctx, reader, "2026-01-01", "2026-01-21", traffic.Names{})
	check(err)
	if h.TX == nil || *h.TX != 27 {
		t.Fatalf("history: %+v", h)
	}
	// Include a whole page plus one row in a single snapshot. The endpoint
	// and historical interval must agree across the page boundary.
	_, err = db.ExecContext(ctx, `WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1025)
 INSERT INTO counters SELECT '2026-02-01',printf('key%04d',x),'4','tcp','443','','192.0.2.7',1,2,0 FROM n`)
	check(err)
	_, err = db.ExecContext(ctx, "INSERT INTO snapshots VALUES('2026-02-01','initial','ok')")
	check(err)
	snap, err := traffic.ReadSnapshot(ctx, reader, "2026-02-01", traffic.Names{})
	check(err)
	h, err = traffic.ReadHistory(ctx, reader, "2026-02-01", "2026-02-01", traffic.Names{})
	check(err)
	if snap.TX != 1025 || snap.RX != 2050 || h.TX == nil || h.RX == nil || *h.TX != snap.TX || *h.RX != snap.RX {
		t.Fatal("incomplete paged counters")
	}
	history := traffic.NewHistoryReader(reader)
	history.Warm(ctx)
	h, err = history.Read(ctx, "2026-02-01", "2026-02-01", traffic.Names{})
	check(err)
	if h.TX == nil || *h.TX != 1025 {
		t.Fatal("warm history differs")
	}
	tx, err := db.BeginTx(ctx, nil)
	check(err)
	_, err = tx.ExecContext(ctx, "UPDATE counters SET tx=2 WHERE date='2026-02-01'")
	check(err)
	_, err = tx.ExecContext(ctx, "UPDATE snapshots SET imported_at='reconciled' WHERE date='2026-02-01'")
	check(err)
	check(tx.Commit())
	h, err = history.Read(ctx, "2026-02-01", "2026-02-01", traffic.Names{})
	check(err)
	if h.TX == nil || *h.TX != 2050 {
		t.Fatal("corrected archive was not invalidated")
	}
	a, err := observe.NewAnalytics(db, s, "", 90)
	check(err)
	defer a.Close()
	_, err = db.Exec("INSERT INTO proxy_coverage VALUES(?,?)", now.Unix(), 10)
	check(err)
	_, err = db.Exec("INSERT INTO proxy_usage VALUES(?,?,?,?,?,?,?,?,?,?)", now.Unix(), "", true, "example.test", "rule", "node", mac, 3, 12, 1)
	check(err)
	report, err := a.Report(ctx, "24h", now)
	check(err)
	if report["summary"].(map[string]int64)["proxyDown"] != 12 {
		t.Fatal("bad proxy total")
	}
	if _, err = os.Stat(local); !os.IsNotExist(err) {
		t.Fatal("created local SQLite replica")
	}
}
