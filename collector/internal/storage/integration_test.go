package storage

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Only a fresh, loopback-only child with a private temporary data directory.
func StartTestServer(t *testing.T, path string) Store {
	t.Helper()
	bin := os.Getenv("HOMELAB_TEST_SQLD")
	if bin == "" {
		t.Skip("set HOMELAB_TEST_SQLD to an absolute sqld binary path")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("expected absolute sqld path")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	addr := ln.Addr().String()
	must(t, ln.Close())
	cmd := exec.CommandContext(t.Context(), bin, "--db-path", filepath.Join(t.TempDir(), "db"), "--http-listen-addr", addr)
	cmd.Env = []string{"RUST_LOG=error"}
	must(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}}
	t.Cleanup(c.CloseIdleConnections)
	url := "http://" + addr
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
		r, err := c.Get(url + "/health")
		if err != nil {
			continue
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode == 200 {
			return Store{Path: path, remote: &client{url: url, token: "test", http: c}}
		}
	}
	t.Fatal("sqld did not start")
	return Store{}
}

func TestLibSQLLegacyCopyAndReadOnlyRestore(t *testing.T) {
	ctx := t.Context()
	local := Store{Path: filepath.Join(t.TempDir(), "before.sqlite")}
	db, err := local.Open(ctx)
	must(t, err)
	defer db.Close()
	_, err = db.Exec("DROP TABLE wan_hours; INSERT INTO samples VALUES(1,0,'sample',7,5)")
	must(t, err)
	s := StartTestServer(t, local.Path)
	dst := s.remoteDB(false)
	defer dst.Close()
	must(t, initialize(ctx, dst, false))
	_, err = dst.Exec("DROP TABLE wan_hours")
	must(t, err)
	n, err := s.Maintain(ctx, "migrate", "")
	must(t, err)
	if n != 1 {
		t.Fatal(n)
	}
	_, err = s.Maintain(ctx, "verify", "")
	must(t, err)
	_, err = dst.Exec("INSERT INTO wan_hours VALUES(1,2,1,8000,3601000)")
	must(t, err)
	if _, err = s.Maintain(ctx, "verify", ""); err == nil {
		t.Fatal("accepted missing history")
	}
	_, err = dst.Exec("DROP TABLE wan_hours")
	must(t, err)
	_, err = s.Maintain(ctx, "restore", filepath.Join(t.TempDir(), "legacy.sqlite"))
	must(t, err)
	for _, q := range []*sql.DB{db, dst} {
		must(t, q.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='wan_hours'").Scan(&n))
		if n != 0 {
			t.Fatal("modified legacy source")
		}
	}
}

// A site created before line monitoring has a ready marker and 17 tables.
func TestLibSQLExistingSiteAddsOnlyHours(t *testing.T) {
	ctx := t.Context()
	s := StartTestServer(t, filepath.Join(t.TempDir(), "unused.sqlite"))
	_, err := s.Maintain(ctx, "init", "")
	must(t, err)
	db, err := s.Open(ctx)
	must(t, err)
	_, err = db.Exec("INSERT INTO samples VALUES(90,60,'hour',7,4)")
	must(t, err)
	_, err = db.Exec("DROP TABLE wan_hours")
	must(t, err)
	db.Close()
	db, err = s.Open(ctx)
	must(t, err)
	defer db.Close()
	must(t, checkCatalog(ctx, db, true))
	_, err = db.Exec("INSERT INTO wan_hours VALUES(8,2,1,626,28802000)")
	must(t, err)
	out := filepath.Join(t.TempDir(), "verified.sqlite")
	n, err := s.Maintain(ctx, "restore", out)
	must(t, err)
	if n != 2 {
		t.Fatalf("restored %d rows", n)
	}
	s.Path = out
	_, err = s.Maintain(ctx, "verify", "")
	must(t, err)
}
func TestLibSQLRoundTrip(t *testing.T) {
	ctx := t.Context()
	local := Store{Path: filepath.Join(t.TempDir(), "local.sqlite")}
	src, err := local.Open(ctx)
	must(t, err)
	defer src.Close()
	_, err = src.Exec(`INSERT INTO samples VALUES(10,5,'baseline',null,0);
 INSERT INTO baseline VALUES(1,10,x'0001ff');
 INSERT INTO port_intervals VALUES(10,'port',5,6,0.125);
 INSERT INTO proxy_usage VALUES(10,'',0,'example.test','rule','', 'a',9007199254740993,1,0);
 WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<850)
 INSERT INTO counters SELECT '2026-01-01',printf('key%04d',x),'4','tcp','443','','',x,x+1,0 FROM n;`)
	must(t, err)
	blob := make([]byte, maxCSV)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < len(blob); i += 8 {
		binary.LittleEndian.PutUint64(blob[i:], rng.Uint64())
	}
	_, err = src.Exec("UPDATE baseline SET body=? WHERE id=1", blob)
	must(t, err)
	s := StartTestServer(t, local.Path)
	if _, err = s.Open(ctx); err == nil {
		t.Fatal("opened uninitialized remote")
	}
	n, err := s.Maintain(ctx, "migrate", "")
	must(t, err)
	if n != 854 {
		t.Fatalf("copied %d", n)
	}
	if _, err = s.Maintain(ctx, "migrate", ""); err == nil {
		t.Fatal("allowed migration into live target")
	}
	_, err = s.Maintain(ctx, "verify", "")
	must(t, err)
	out := filepath.Join(t.TempDir(), "restored.sqlite")
	_, err = s.Maintain(ctx, "restore", out)
	must(t, err)
	if _, err = s.Maintain(ctx, "restore", out); err == nil {
		t.Fatal("overwrote existing restore")
	}
	s.Path = out
	_, err = s.Maintain(ctx, "verify", "")
	must(t, err)
	db, err := s.Open(ctx)
	must(t, err)
	defer db.Close()
	testTransactions(t, ctx, db)
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func testTransactions(t *testing.T, ctx context.Context, db *sql.DB) {
	tx, err := db.BeginTx(ctx, nil)
	must(t, err)
	var n int
	must(t, tx.QueryRowContext(ctx, "SELECT count(*) FROM counters").Scan(&n))
	for i := range 380 {
		_, err = tx.ExecContext(ctx, "INSERT INTO missing_counters VALUES(?)", fmt.Sprint(i))
		must(t, err)
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO missing_counters VALUES('0')")
	must(t, err)
	if err = tx.Commit(); err == nil {
		t.Fatal("expected duplicate key error")
	}
	must(t, db.QueryRowContext(ctx, "SELECT count(*) FROM missing_counters").Scan(&n))
	if n != 0 {
		t.Fatalf("partial write: %d rows", n)
	}
}
