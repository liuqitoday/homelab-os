// Package storage selects a local SQLite file or a remote-only Turso database.
package storage

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

type Config struct {
	Driver    string `json:"driver"`
	URL       string `json:"url"`
	TokenFile string `json:"tokenFile"`
}

type Store struct {
	Path   string
	remote *client
}

// A maintenance command must see a stationary database in both directions.
// Lock the private state directory, even when a cloud-only site has no file.
func (s Store) Lock(maintenance bool) (*os.File, error) {
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, errors.New("storage directory unavailable")
	}
	mode := unix.LOCK_SH
	if maintenance {
		mode = unix.LOCK_EX
	}
	if unix.Flock(int(f.Fd()), mode|unix.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("storage busy: stop collector and archive jobs before maintenance")
	}
	return f, nil
}

var tursoHost = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,62}\.)+turso\.io$`)

func (c Config) Resolve(path string) (Store, error) {
	s := Store{Path: path}
	switch c.Driver {
	case "", "sqlite":
		if c.URL != "" || c.TokenFile != "" || strings.Contains(path, "://") {
			return Store{}, errors.New("SQLite requires a local database path and no Turso settings")
		}
		return s, nil
	case "turso":
		if !filepath.IsAbs(path) {
			return Store{}, errors.New("Turso requires an absolute local state path")
		}
	default:
		return Store{}, errors.New("unknown storage driver")
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "libsql" && u.Scheme != "https") || !tursoHost.MatchString(u.Host) || u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(c.URL, "?#%") {
		return Store{}, errors.New("invalid Turso database URL; use the bare database hostname with libsql:// or https://")
	}
	token, err := readToken(c.TokenFile)
	if err != nil {
		return Store{}, err
	}
	s.remote = &client{url: "https://" + u.Host, token: token, http: &http.Client{
		Timeout:       45 * time.Second,
		Transport:     &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 70 * time.Second, MaxIdleConns: 5, MaxConnsPerHost: 5},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	return s, nil
}

func readToken(path string) (string, error) {
	invalid := errors.New("Turso requires a private, readable token file")
	if !filepath.IsAbs(path) {
		return "", invalid
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", invalid
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		return "", invalid
	}
	b, err := io.ReadAll(io.LimitReader(f, 16385))
	token := strings.TrimSpace(string(b))
	if err != nil || len(b) > 16384 || len(token) == 0 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", invalid
	}
	return token, nil
}
