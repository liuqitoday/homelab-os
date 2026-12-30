package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStorageConfigAndLocks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.sqlite")
	s, err := (Config{}).Resolve(path)
	must(t, err)
	lock, err := s.Lock(false)
	must(t, err)
	job, err := s.Lock(false)
	must(t, err)
	if _, err = s.Lock(true); err == nil {
		t.Fatal("maintenance allowed while active")
	}
	must(t, job.Close())
	must(t, lock.Close())
	m, err := s.Lock(true)
	must(t, err)
	defer m.Close()
	if _, err = s.Lock(false); err == nil {
		t.Fatal("writer allowed during maintenance")
	}
	db, err := s.Open(t.Context())
	must(t, err)
	defer db.Close()
	if Remote(db) {
		t.Fatal("implicit remote storage")
	}
	must(t, checkCatalog(t.Context(), db, false))
	if _, err = db.Exec("DROP TABLE samples;CREATE TABLE samples(stamp INTEGER,start INTEGER,kind TEXT,tx INTEGER,rx INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if checkCatalog(t.Context(), db, false) == nil {
		t.Fatal("accepted missing primary key")
	}
}

func TestNoRedirectNoFallbackAndCancellation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			http.Redirect(w, r, "/secret", http.StatusTemporaryRedirect)
		case 2:
			http.Error(w, "sensitive response", http.StatusForbidden)
		default:
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	must(t, os.WriteFile(file, []byte("test-only"), 0600))
	s, err := (Config{Driver: "turso", URL: "libsql://fixture.turso.io", TokenFile: file}).Resolve(filepath.Join(dir, "unused.sqlite"))
	must(t, err)
	s.remote.url = server.URL
	if _, err = s.Open(t.Context()); err == nil || calls.Load() != 1 {
		t.Fatal("followed redirect or opened another database")
	}
	if _, err = os.Stat(s.Path); !os.IsNotExist(err) {
		t.Fatal("fell back to file storage")
	}
	db, err := s.Reader()
	must(t, err)
	defer db.Close()
	if err = db.PingContext(t.Context()); err == nil || err.Error() != "Turso HTTP 403" {
		t.Fatal("error leaked response details")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err = db.PingContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("lost cancellation")
	}
}

func TestPrivateConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	file := filepath.Join(dir, "key")
	must(t, os.WriteFile(file, []byte("test-only\n"), 0600))
	c := Config{Driver: "turso", URL: "libsql://fixture.region.turso.io", TokenFile: file}
	s, err := c.Resolve(path)
	must(t, err)
	if s.remote.url != "https://fixture.region.turso.io" || s.remote.token != "test-only" {
		t.Fatal("bad remote settings")
	}
	for _, u := range []string{"http://x.turso.io", "libsql://user@" + "x.turso.io", "libsql://x.turso.io.example.org", "https://x.turso.io:443", c.URL + "?token=secret", c.URL + "#fragment", c.URL + "/path", "turso://x.turso.io"} {
		bad := c
		bad.URL = u
		if _, err = bad.Resolve(path); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe url")
		}
	}
	for _, driver := range []string{"sqlite", "unknown", ""} {
		bad := c
		bad.Driver = driver
		if _, err = bad.Resolve(path); err == nil {
			t.Fatal("mixed settings accepted")
		}
	}
	link := file + ".link"
	must(t, os.Symlink(file, link))
	must(t, os.Chmod(file, 0644))
	for _, f := range []string{file, dir, link, "relative"} {
		if _, err = readToken(f); err == nil {
			t.Fatal("unsafe token file")
		}
	}
	must(t, os.Chmod(file, 0600))
	if _, err = readToken(link); err == nil {
		t.Fatal("followed symlink")
	}
	for _, value := range []string{"", "a\nb", strings.Repeat("x", 16385)} {
		must(t, os.WriteFile(file, []byte(value), 0600))
		if _, err = readToken(file); err == nil {
			t.Fatal("invalid token")
		}
	}
}
