package observe

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"homelab-os/collector/internal/storage"
	"homelab-os/collector/internal/traffic"
)

// Fixed, read-only probes. No router-side files or forced commits.
const dailyCommand = `set -e
test "$(date +%z)" = '+0800'
date '+%F %T'
uptime
cat /proc/net/dev
echo __NAMES__
awk '$4!="*" && $4!="" {print $2 "|" $3 "|" $4}' /tmp/dhcp.leases 2>/dev/null || :
(
 . /lib/functions.sh
 host_name() {
  local mac ip name
  config_get mac "$1" mac
  config_get ip "$1" ip
  config_get name "$1" name
  for addr in $mac; do printf '%s|%s|%s\n' "$addr" "$ip" "$name"; done
 }
 config_load dhcp
 config_foreach host_name host
) || :
echo __CSV__
nlbw -c csv`

const closedCommand = `set -e
test "$(date +%z)" = '+0800'
period=$(date '+%Y %m' | awk '{ y=$1; m=$2-1; if (m==0) { y--; m=12 }; printf "%04d-%02d-01", y, m }')
echo "$period"
nlbw -c csv -t "$period"`

func TrafficNames(database string) string {
	return filepath.Join(filepath.Dir(database), "traffic-archive", "hostnames.json")
}

// Open only after publishing local bundles. A failed remote connection must not
// prevent the snapshot or cause a new connection attempt per retained day.
type archiveDB struct {
	ctx    context.Context
	store  storage.Store
	db     *sql.DB
	err    error
	status map[string]bool // imported date -> finalized
}

func (a *archiveDB) open() (*sql.DB, error) {
	if a.ctx.Err() != nil {
		return nil, a.ctx.Err()
	}
	if a.err == nil && a.db == nil {
		a.db, a.err = a.store.Open(a.ctx)
	}
	return a.db, a.err
}
func (a *archiveDB) close() {
	if a.db != nil {
		a.db.Close()
	}
}

func (c Config) RunTrafficJob(ctx context.Context, job string, store storage.Store, cidrs []*net.IPNet) error {
	now := time.Now().In(traffic.Beijing)
	database := &archiveDB{store: store, ctx: ctx}
	defer database.close()
	root := filepath.Join(filepath.Dir(store.Path), "traffic-archive")
	day := now.Format(time.DateOnly)
	switch job {
	case "snapshot":
		if now.Hour() != 23 || now.Minute() < 55 {
			return errors.New("outside snapshot window")
		}
		dir := filepath.Join(root, "daily", day)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			data, err := c.Gateway.read(ctx, dailyExport)
			if err != nil {
				return err
			}
			if time.Now().In(traffic.Beijing).Format(time.DateOnly) != day {
				return errors.New("date changed during snapshot")
			}
			files, err := dailyFiles(day, data, root)
			if err != nil {
				return err
			}
			if err = publish(dir, files, cidrs, c.Interfaces.WAN); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		return importBundle(database, dir, root, cidrs, c.Interfaces.WAN, true)
	case "backup":
		// Preserve both local exports even if the subsequent remote replay stalls.
		rawErr := c.backupRaw(ctx, root, now)
		closeErr := c.closeMonth(ctx, root, now, cidrs)
		replayErr := replayDaily(root, database, cidrs, c.Interfaces.WAN)
		replayErr = errors.Join(replayErr, replayClosed(root, database, cidrs))
		if err := errors.Join(replayErr, closeErr, rawErr); err != nil {
			return err
		}
		return expire(root, now)
	default:
		return errors.New("unknown traffic job")
	}
}

func (c Config) backupRaw(ctx context.Context, root string, now time.Time) error {
	dir := filepath.Join(root, "raw", now.Format(time.DateOnly))
	if _, err := os.Stat(dir); err == nil {
		return verifyBundle(dir)
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := c.Gateway.read(ctx, rawDatabases)
	if err != nil {
		return err
	}
	files, err := rawFiles(data, now)
	if err != nil {
		return err
	}
	return publish(dir, files, nil, "")
}

func (c Config) closeMonth(ctx context.Context, root string, now time.Time, cidrs []*net.IPNet) error {
	last := now.AddDate(0, 0, -now.Day())
	month := last.Format("2006-01")
	dir := filepath.Join(root, "closed", month)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		// Don't revise historical imports from before this job was enabled.
		days, err := os.ReadDir(filepath.Join(root, "daily"))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		started := false
		for _, d := range days {
			if d.IsDir() && strings.HasPrefix(d.Name(), month+"-") {
				started = true
				break
			}
		}
		if !started {
			return nil
		}
		body, err := c.Gateway.read(ctx, closedMonth)
		if err != nil {
			return err
		}
		period, csv, ok := bytes.Cut(body, []byte("\n"))
		if !ok || string(period) != month+"-01" {
			return errors.New("unexpected closed period")
		}
		if err = publish(dir, csvFiles(last.Format(time.DateOnly), csv, nil), cidrs, ""); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// Replay daily first, then replace the preliminary month-end counters.
	return nil
}

func replayDaily(root string, database *archiveDB, cidrs []*net.IPNet, wan string) error {
	parent := filepath.Join(root, "daily")
	days, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var result error
	var latest string
	for _, d := range days {
		if database.err != nil || database.ctx.Err() != nil {
			return errors.Join(result, database.err, database.ctx.Err())
		}
		if _, err := time.Parse(time.DateOnly, d.Name()); err != nil || !d.IsDir() {
			continue
		}
		dir := filepath.Join(parent, d.Name())
		if err := importBundle(database, dir, root, cidrs, wan, false); err != nil {
			result = errors.Join(result, err)
			continue
		}
		n, err := traffic.LoadNames(filepath.Join(dir, "hostnames.json"))
		if err == nil && n.MAC != nil {
			latest = dir
		}
	}
	if latest != "" {
		if _, err := traffic.LoadNames(filepath.Join(root, "hostnames.json")); err != nil {
			result = errors.Join(result, installNames(root, latest))
		}
	}
	return result
}

func replayClosed(root string, database *archiveDB, cidrs []*net.IPNet) error {
	parent := filepath.Join(root, "closed")
	months, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var result error
	for _, m := range months {
		if database.err != nil || database.ctx.Err() != nil {
			return errors.Join(result, database.err, database.ctx.Err())
		}
		if _, err := time.Parse("2006-01", m.Name()); err != nil || !m.IsDir() {
			continue
		}
		result = errors.Join(result, importBundle(database, filepath.Join(parent, m.Name()), root, cidrs, "", false))
	}
	return result
}

// A marker alone cannot prove the rows are present after a database restore.
func imported(database *archiveDB, dir string) (bool, error) {
	date := filepath.Base(dir)
	final := filepath.Base(filepath.Dir(dir)) == "closed"
	if final {
		month, err := time.Parse("2006-01", date)
		if err != nil {
			return false, err
		}
		date = month.AddDate(0, 1, -1).Format(time.DateOnly)
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return false, err
	}
	db, err := database.open()
	if err != nil {
		return false, err
	}
	if database.status == nil {
		// A single indexed lookup per job instead of one cloud round trip per day.
		rows, e := db.QueryContext(database.ctx, `SELECT s.date, EXISTS(SELECT 1 FROM finalized_months f WHERE f.date=s.date)
    FROM snapshots s WHERE s.status='ok' AND EXISTS(SELECT 1 FROM counters c WHERE c.date=s.date)`)
		if e != nil {
			database.err = e
			return false, e
		}
		defer rows.Close()
		index := make(map[string]bool)
		for rows.Next() {
			var d string
			var finalized bool
			if e = rows.Scan(&d, &finalized); e != nil {
				database.err = e
				return false, e
			}
			index[d] = finalized
		}
		if e = rows.Err(); e != nil {
			database.err = e
			return false, e
		}
		database.status = index
	}
	closed, present := database.status[date]
	if present && closed {
		return true, nil
	}
	if _, err = os.Stat(filepath.Join(dir, ".imported")); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	return present && !final && err == nil, nil
}

func importBundle(database *archiveDB, dir, root string, cidrs []*net.IPNet, wan string, names bool) error {
	marker := filepath.Join(dir, ".imported")
	if err := verifyBundle(dir); err != nil {
		return err
	}
	done, err := imported(database, dir)
	if err != nil {
		return err
	}
	if !done {
		if err := restoreDay(database, dir, cidrs, wan); err != nil {
			if database.db != nil && storage.Remote(database.db) {
				database.err = err
			}
			return err
		}
		database.status = nil
	}
	if _, err := os.Stat(filepath.Join(dir, "names-unavailable")); names && !done && os.IsNotExist(err) {
		if err := installNames(root, dir); err != nil {
			return err
		}
	}
	if err := durableFile(marker, nil); err != nil && !os.IsExist(err) {
		return err
	}
	return syncDir(dir)
}

// Only rotate complete, dated bundles in our own directories. The SQLite
// history and closed monthly exports are independent of this rolling window.
func expire(root string, now time.Time) error {
	for kind, days := range map[string]int{"raw": 14, "daily": 31} {
		parent := filepath.Join(root, kind)
		dirs, err := os.ReadDir(parent)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		cutoff := now.AddDate(0, 0, 1-days).Format(time.DateOnly)
		for _, d := range dirs {
			if !d.IsDir() || d.Name() >= cutoff {
				continue
			}
			if _, err := time.Parse(time.DateOnly, d.Name()); err != nil {
				continue
			}
			dir := filepath.Join(parent, d.Name())
			if verifyBundle(dir) != nil {
				continue
			}
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func restoreDay(database *archiveDB, dir string, cidrs []*net.IPNet, wan string) error {
	if err := verifyBundle(dir); err != nil {
		return err
	}
	db, err := database.open()
	if err != nil {
		return err
	}
	return traffic.ImportBundle(database.ctx, db, dir, cidrs, wan, filepath.Base(filepath.Dir(dir)) == "closed")
}

func csvFiles(day string, csv, status []byte) map[string][]byte {
	suffix := strings.ReplaceAll(day, "-", "")
	a := traffic.Archive{Date: day, CSV: "nlbwmon-" + suffix + ".csv", Rows: bytes.Count(bytes.TrimSpace(csv), []byte("\n"))}
	files := map[string][]byte{a.CSV: csv}
	if status != nil {
		a.Status = "status-" + suffix + ".txt"
		files[a.Status] = status
	}
	files["manifest.json"], _ = json.Marshal(traffic.Manifest{Files: []traffic.Archive{a}})
	return files
}

func dailyFiles(day string, body []byte, root string) (map[string][]byte, error) {
	status, rest, ok := bytes.Cut(body, []byte("\n__NAMES__\n"))
	pairs, csv, found := bytes.Cut(rest, []byte("__CSV__\n"))
	stamp, err := time.Parse(time.DateTime, strings.SplitN(string(status), "\n", 2)[0])
	if !ok || !found || err != nil || stamp.Format(time.DateOnly) != day || stamp.Hour() != 23 || stamp.Minute() < 55 {
		return nil, errors.New("invalid snapshot date or payload")
	}
	files := csvFiles(day, csv, status)
	names, err := traffic.LoadNames(filepath.Join(root, "hostnames.json"))
	if os.IsNotExist(err) {
		names.MAC = map[string]string{}
	} else if err != nil {
		// Keep archiving counters while a broken name map awaits repair.
		files["names-unavailable"] = nil
		return files, nil
	}
	// Preserve known MAC labels across lease expiry. Never retain stale IPs.
	names.IP = map[string]string{}
	for _, line := range strings.Split(string(pairs), "\n") {
		fields := strings.Split(line, "|")
		if len(fields) != 3 {
			continue
		}
		mac, err := net.ParseMAC(fields[0])
		label := strings.TrimSpace(fields[2])
		ip := net.ParseIP(fields[1])
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" || label == "" || label == "*" || len(label) > 255 {
			continue
		}
		if names.MAC[mac.String()] == "" {
			names.MAC[mac.String()] = label
		}
		if ip != nil && names.IP[ip.String()] == "" {
			names.IP[ip.String()] = names.MAC[mac.String()]
		}
	}
	files["hostnames.json"], _ = json.Marshal(names)
	return files, nil
}

func installNames(root, dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, "hostnames.json"))
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".names-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	if err := os.Rename(f.Name(), filepath.Join(root, "hostnames.json")); err != nil {
		return err
	}
	return syncDir(root)
}

func rawFiles(data []byte, now time.Time) (map[string][]byte, error) {
	tr := tar.NewReader(bytes.NewReader(data))
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		period, err := time.Parse("20060102.db.gz", h.Name)
		if err != nil || period.Day() != 1 || h.Typeflag != tar.TypeReg || files[h.Name] != nil || len(files) >= 48 {
			return nil, errors.New("invalid database entry")
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		gz, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, errors.New("invalid database format")
		}
		n, err := io.Copy(io.Discard, io.LimitReader(gz, (64<<20)+1))
		closeErr := gz.Close()
		if err != nil || closeErr != nil || n == 0 || n > 64<<20 {
			return nil, errors.New("invalid compressed database")
		}
		files[h.Name] = b
	}
	prev := now.AddDate(0, 0, -now.Day())
	if files[now.Format("200601")+"01.db.gz"] == nil && !(now.Day() == 1 && files[prev.Format("200601")+"01.db.gz"] != nil) {
		return nil, errors.New("missing recent database")
	}
	return files, nil
}

// Stage on the same filesystem so an interrupted transfer cannot publish half a set.
func publish(dir string, files map[string][]byte, cidrs []*net.IPNet, wan string) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".incoming-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	var sums strings.Builder
	for name, data := range files {
		if filepath.Base(name) != name {
			return errors.New("invalid archive name")
		}
		if err := durableFile(filepath.Join(stage, name), data); err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
	}
	if err := durableFile(filepath.Join(stage, "SHA256SUMS"), []byte(sums.String())); err != nil {
		return err
	}
	if cidrs != nil {
		scratch := &archiveDB{store: storage.Store{Path: ":memory:"}, ctx: context.Background()}
		defer scratch.close()
		if err := restoreDay(scratch, stage, cidrs, wan); err != nil {
			return err
		}
	}
	if err := syncDir(stage); err != nil {
		return err
	}
	if err := os.Rename(stage, dir); err != nil {
		return err
	}
	return syncDir(parent)
}

func durableFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func verifyBundle(dir string) error {
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	seen := map[string]bool{"SHA256SUMS": true, ".imported": true}
	for _, line := range strings.Split(strings.TrimSpace(string(sums)), "\n") {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || filepath.Base(name) != name || seen[name] {
			return errors.New("invalid archive manifest")
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
			return errors.New("archive checksum mismatch")
		}
		seen[name] = true
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !seen[entry.Name()] {
			return errors.New("unexpected archive file")
		}
	}
	return nil
}
