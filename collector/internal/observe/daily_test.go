package observe

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

func TestDailyArchiveReplayAndYearBoundary(t *testing.T) {
	root := t.TempDir()
	database := &archiveDB{ctx: t.Context(), store: storage.Store{Path: filepath.Join(root, "traffic.sqlite")}}
	defer database.close()
	if err := os.WriteFile(filepath.Join(root, "hostnames.json"), []byte(`{"by_mac":{"02:00:00:00:00:01":"custom"},"by_ip":{"192.0.2.9":"old"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, network, _ := net.ParseCIDR("192.0.2.0/24")
	cidrs := []*net.IPNet{network}
	for i, day := range []string{"2026-12-30", "2026-12-31", "2027-01-01"} {
		data := []byte(fmt.Sprintf("%s 23:55:06\nup 1 day, 12:01\nwan: 1 0 0 0 0 0 0 0 2\n__NAMES__\n02:00:00:00:00:01|192.0.2.5|lease\n02:00:00:00:00:02|192.0.2.6|added\n__CSV__\nfamily\tproto\tport\tmac\tip\tconns\trx_bytes\ttx_bytes\nipv4\ttcp\t443\t02:00:00:00:00:01\t192.0.2.5\t1\t7\t%d\n", day, []int{5, 15, 3}[i]))
		files, err := dailyFiles(day, data, root)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "daily", day)
		if err = publish(dir, files, cidrs, "wan"); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err = restoreDay(database, dir, cidrs, "wan"); err != nil {
				t.Fatal(err)
			}
		}
		if err = installNames(root, dir); err != nil {
			t.Fatal(err)
		}
		if _, err = dailyFiles("2026-11-11", data, root); err == nil {
			t.Fatal("accepted wrong date")
		}
	}
	n, err := traffic.LoadNames(filepath.Join(root, "hostnames.json"))
	if err != nil || n.MAC["02:00:00:00:00:01"] != "custom" || n.MAC["02:00:00:00:00:02"] != "added" || n.IP["192.0.2.9"] != "" {
		t.Fatal("incorrect name merge")
	}
	db, err := traffic.Open(database.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h, err := traffic.ReadHistory(t.Context(), db, "2026-12-31", "2027-01-01", n)
	if err != nil || h.TX == nil || *h.TX != 13 || len(h.Devices) != 1 || h.Devices[0].Name != "custom" {
		t.Fatal("bad year rollover or duplicate import", err)
	}
	bad := filepath.Join(root, "daily", "2027-01-02")
	if publish(bad, csvFiles("2027-01-02", []byte("bad"), nil), cidrs, "wan") == nil {
		t.Fatal("invalid csv published")
	}
	if _, err = os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("partial bundle visible")
	}
}

func TestRawBackupValidatesEveryMonth(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 10, 0, 0, traffic.Beijing)
	makeArchive := func(names ...string) []byte {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, name := range names {
			var body bytes.Buffer
			gz := gzip.NewWriter(&body)
			gz.Write([]byte(name))
			gz.Close()
			if name == "20261101.db.gz" {
				body.Truncate(body.Len() - 2)
			}
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(body.Len())}); err != nil {
				t.Fatal(err)
			}
			tw.Write(body.Bytes())
		}
		tw.Close()
		return buf.Bytes()
	}
	const current = "20270101.db.gz"
	got, err := rawFiles(makeArchive("20261201.db.gz", current), now)
	if err != nil || len(got) != 2 {
		t.Fatalf("backup: %v", err)
	}
	if _, err := rawFiles(makeArchive("20261201.db.gz"), now); err != nil {
		t.Fatal("delayed new period", err)
	}
	for _, bad := range [][]byte{makeArchive("20261001.db.gz"), makeArchive(current, current), makeArchive(current, "../20261201.db.gz"), makeArchive(current, "20261101.db.gz")} {
		if _, err := rawFiles(bad, now); err == nil {
			t.Fatal("accepted corrupt or incomplete set")
		}
	}
	root := t.TempDir()
	for _, day := range []string{"2026-12-18", "2026-12-19"} {
		if err = publish(filepath.Join(root, "raw", day), got, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err = expire(root, now); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "raw", "2026-12-18")); !os.IsNotExist(err) {
		t.Fatal("old backup retained")
	}
	if _, err = os.Stat(filepath.Join(root, "raw", "2026-12-19")); err != nil {
		t.Fatal("retention boundary")
	}
}

func TestColdStartReplayAndFinalMonth(t *testing.T) {
	root := t.TempDir()
	db := &archiveDB{ctx: t.Context(), store: storage.Store{Path: filepath.Join(root, "test.sqlite")}}
	defer db.close()
	_, netblock, _ := net.ParseCIDR("192.0.2.0/24")
	cidrs := []*net.IPNet{netblock}
	const day = "2026-12-31"
	const csv = "family\tproto\tport\tmac\tip\tconns\trx_bytes\ttx_bytes\nipv4\ttcp\t443\t02:00:00:00:00:01\t192.0.2.5\t1\t7\t"
	files, err := dailyFiles(day, []byte(day+" 23:55:05\nup 3 days, 12:01\nwan: 7 0 0 0 0 0 0 0 10\n__NAMES__\n02:00:00:00:00:01|192.0.2.5|client\n__CSV__\n"+csv+"10\n"), root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "daily", day)
	if err = publish(dir, files, cidrs, ""); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "nlbwmon-20261231.csv")
	if err = os.WriteFile(file, []byte(csv+"1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if replayDaily(root, db, cidrs, "wan") == nil {
		t.Fatal("accepted damaged bundle")
	}
	if err = os.WriteFile(file, files[filepath.Base(file)], 0600); err != nil {
		t.Fatal(err)
	}
	if err = replayDaily(root, db, cidrs, "wan"); err != nil {
		t.Fatal(err)
	}
	n, err := traffic.LoadNames(filepath.Join(root, "hostnames.json"))
	if err != nil || n.MAC["02:00:00:00:00:01"] != "client" {
		t.Fatal("initial name import", err)
	}
	for _, v := range []int{9, 12} {
		final := filepath.Join(root, "closed", "2026-12")
		if err = publish(final, csvFiles(day, []byte(fmt.Sprintf("%s%d\n", csv, v)), nil), cidrs, ""); err != nil {
			t.Fatal(err)
		}
		err = importBundle(db, final, root, cidrs, "", false)
		if v == 9 {
			if err == nil {
				t.Fatal("allowed regressing counters")
			}
			if err = os.RemoveAll(final); err != nil {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(file, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if replayDaily(root, db, cidrs, "wan") == nil {
		t.Fatal("ignored damaged marked archive")
	}
	if err = os.WriteFile(file, files[filepath.Base(file)], 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(root, "hostnames.json")); err != nil {
		t.Fatal(err)
	}
	empty := &archiveDB{ctx: t.Context(), store: storage.Store{Path: filepath.Join(root, "new.sqlite")}}
	defer empty.close()
	if err = replayDaily(root, empty, cidrs, "wan"); err != nil {
		t.Fatal(err)
	}
	if err = replayClosed(root, empty, cidrs); err != nil {
		t.Fatal(err)
	}
	n, err = traffic.LoadNames(filepath.Join(root, "hostnames.json"))
	if err != nil || n.MAC["02:00:00:00:00:01"] != "client" {
		t.Fatal("lost names")
	}
	recovered, err := traffic.Open(empty.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	snap, err := traffic.ReadSnapshot(t.Context(), recovered, day, n)
	if err != nil || snap.TX != 12 {
		t.Fatal("marked archives did not rebuild empty SQLite", err)
	}
	if err = os.Remove(filepath.Join(dir, ".imported")); err != nil {
		t.Fatal(err)
	}
	if err = replayDaily(root, db, cidrs, "wan"); err != nil {
		t.Fatal(err)
	}
	d, err := traffic.Open(db.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var rx int
	if err = d.QueryRow("SELECT rx FROM wan_status WHERE date=?", day).Scan(&rx); err != nil || rx != 7 {
		t.Fatal("lost month-end WAN", err)
	}
	got, err := traffic.ReadSnapshot(t.Context(), d, day, n)
	if err != nil || got.TX != 12 {
		t.Fatal("late replay overwrote final counters", err)
	}
}
