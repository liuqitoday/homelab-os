package traffic

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Archive struct {
	Date   string `json:"date"`
	CSV    string `json:"csv"`
	Status string `json:"status"`
	Rows   int    `json:"rows"`
}
type Manifest struct {
	Files []Archive `json:"files"`
}
type Device struct {
	ID         string   `json:"id"`
	MAC        string   `json:"mac"`
	IPs        []string `json:"ips"`
	TX         uint64   `json:"tx"`
	RX         uint64   `json:"rx"`
	Conns      uint64   `json:"conns"`
	Name       string   `json:"name"`
	Identified bool     `json:"identified"`
}
type raw struct {
	family, proto, port, mac, ip string
	tx, rx, conns                uint64
}

var ErrSnapshotNotFound = errors.New("traffic snapshot not found")

func validDate(value string) bool {
	date, err := time.Parse("2006-01-02", value)
	return err == nil && date.Format("2006-01-02") == value
}

func parseCSV(r io.Reader, expected int, cidrs []*net.IPNet) (map[string]raw, error) {
	if len(cidrs) == 0 {
		return nil, errors.New("local CIDRs required for traffic import")
	}
	br := bufio.NewReader(r)
	if prefix, err := br.Peek(3); err == nil && bytes.Equal(prefix, []byte{0xef, 0xbb, 0xbf}) {
		_, _ = br.Discard(3)
	}
	cr := csv.NewReader(br)
	cr.Comma = '	'
	cr.FieldsPerRecord = 0
	head, err := cr.Read()
	if err != nil {
		return nil, err
	}
	if len(head) > 0 {
		head[0] = strings.TrimPrefix(head[0], "\uFEFF")
	}
	ix := map[string]int{}
	for i, s := range head {
		k := strings.TrimSpace(s)
		if _, exists := ix[k]; exists {
			return nil, errors.New("duplicate nlbwmon column")
		}
		ix[k] = i
	}
	for _, k := range []string{"family", "proto", "port", "mac", "ip", "tx_bytes", "rx_bytes", "conns"} {
		if _, ok := ix[k]; !ok {
			return nil, fmt.Errorf("missing nlbwmon column %s", k)
		}
	}
	out := map[string]raw{}
	count := 0
	for {
		row, e := cr.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" {
			continue
		}
		count++
		get := func(k string) string {
			if ix[k] >= len(row) {
				return ""
			}
			return strings.Trim(row[ix[k]], "\"")
		}
		ip := strings.ToLower(get("ip"))
		parsed := net.ParseIP(ip)
		if parsed == nil || get("family") == "" || get("proto") == "" || get("port") == "" {
			return nil, fmt.Errorf("invalid identity at row %d", count+1)
		}
		local := false
		for _, c := range cidrs {
			if parsed != nil && c.Contains(parsed) {
				local = true
				break
			}
		}
		mac := strings.ToLower(get("mac"))
		var tx, rx, conns uint64
		for k, d := range map[string]*uint64{"tx_bytes": &tx, "rx_bytes": &rx, "conns": &conns} {
			v := get(k)
			n, e := strconv.ParseUint(v, 10, 64)
			if e != nil {
				return nil, fmt.Errorf("invalid %s at row %d", k, count+1)
			}
			*d = n
		}
		if !local || ip == "" {
			continue
		}
		key := strings.Join([]string{get("family"), get("proto"), get("port"), mac, ip}, "|")
		x := out[key]
		x.family = get("family")
		x.proto = get("proto")
		x.port = get("port")
		x.mac = mac
		x.ip = ip
		if tx > math.MaxInt64-x.tx || rx > math.MaxInt64-x.rx || conns > math.MaxInt64-x.conns {
			return nil, errors.New("counter overflow")
		}
		x.tx += tx
		x.rx += rx
		x.conns += conns
		out[key] = x
	}
	if expected > 0 && count != expected {
		return nil, fmt.Errorf("manifest row count mismatch: got %d want %d", count, expected)
	}
	if len(out) == 0 {
		return nil, errors.New("no local traffic rows")
	}
	return out, nil
}

func validMAC(s string) bool {
	m, e := net.ParseMAC(s)
	return e == nil && len(m) == 6 && !bytes.Equal(m, []byte{0, 0, 0, 0, 0, 0}) && m[0]&1 == 0
}
func Open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, e := sql.Open("sqlite", path)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	_, e = db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000; CREATE TABLE IF NOT EXISTS snapshots(date TEXT PRIMARY KEY, imported_at TEXT NOT NULL, status TEXT NOT NULL); CREATE TABLE IF NOT EXISTS counters(date TEXT NOT NULL, row_key TEXT NOT NULL, family TEXT NOT NULL, proto TEXT NOT NULL, port TEXT NOT NULL, mac TEXT NOT NULL, ip TEXT NOT NULL, tx INTEGER NOT NULL, rx INTEGER NOT NULL, conns INTEGER NOT NULL, PRIMARY KEY(date,row_key)); CREATE INDEX IF NOT EXISTS counters_mac_date ON counters(mac,date); CREATE TABLE IF NOT EXISTS finalized_months(date TEXT PRIMARY KEY); CREATE TABLE IF NOT EXISTS wan_status(date TEXT PRIMARY KEY, stamp INTEGER, uptime INTEGER, tx INTEGER, rx INTEGER);" + sampleSchema)
	if e != nil {
		db.Close()
		return nil, e
	}
	return db, nil
}

func ImportArchive(db *sql.DB, date, path string, expected int, cidrs []*net.IPNet) error {
	return importFile(db, date, path, expected, cidrs, nil, false)
}
func importFile(db *sql.DB, date, path string, expected int, cidrs []*net.IPNet, wan *wanStatus, final bool) error {
	if !validDate(date) || expected <= 0 {
		return errors.New("invalid date or row count")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	rows, e := parseCSV(f, expected, cidrs)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if final {
		var last sql.NullString
		if e = tx.QueryRow(`SELECT max(date) FROM snapshots WHERE date BETWEEN ? AND ? AND status='ok'`, date[:7]+"-01", date).Scan(&last); e != nil {
			return e
		}
		if last.Valid {
			prior, err := readRows(context.Background(), tx, last.String)
			if err != nil {
				return err
			}
			if _, kind := difference(prior, rows); kind == "reset" {
				return errors.New("closed counters regressed")
			}
		}
	}
	if _, e = tx.Exec("DELETE FROM counters WHERE date=?", date); e != nil {
		return e
	}
	if final {
		if _, e = tx.Exec("INSERT OR IGNORE INTO finalized_months(date) VALUES(?)", date); e != nil {
			return e
		}
	} else {
		if _, e = tx.Exec("DELETE FROM finalized_months WHERE date=?", date); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM wan_status WHERE date=?", date); e != nil {
			return e
		}
	}
	if wan != nil {
		if _, e = tx.Exec("INSERT INTO wan_status VALUES(?,?,?,?,?)", date, wan.stamp, wan.uptime, wan.tx, wan.rx); e != nil {
			return e
		}
	}
	stmt, e := tx.Prepare("INSERT INTO counters VALUES(?,?,?,?,?,?,?,?,?,?)")
	if e != nil {
		return e
	}
	defer stmt.Close()
	for key, r := range rows {
		if _, e = stmt.Exec(date, key, r.family, r.proto, r.port, r.mac, r.ip, r.tx, r.rx, r.conns); e != nil {
			return e
		}
	}
	_, e = tx.Exec("INSERT INTO snapshots(date,imported_at,status) VALUES(?,?, 'ok') ON CONFLICT(date) DO UPDATE SET imported_at=excluded.imported_at,status='ok'", date, time.Now().UTC().Format(time.RFC3339))
	if e != nil {
		return e
	}
	return tx.Commit()
}

func ImportDir(db *sql.DB, dir string, cidrs []*net.IPNet, wanInterface string) error {
	return importDir(db, dir, cidrs, wanInterface, false)
}

// ImportFinal only accepts a single month-end snapshot with nondecreasing counters.
func ImportFinal(db *sql.DB, dir string, cidrs []*net.IPNet) error {
	return importDir(db, dir, cidrs, "", true)
}

func importDir(db *sql.DB, dir string, cidrs []*net.IPNet, wanInterface string, final bool) error {
	data, e := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if e != nil {
		return e
	}
	var m Manifest
	if e = json.Unmarshal(data, &m); e != nil {
		return e
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Date < m.Files[j].Date })
	if len(m.Files) == 0 {
		return errors.New("empty manifest")
	}
	if final {
		day, err := time.Parse(time.DateOnly, m.Files[0].Date)
		if err != nil || len(m.Files) != 1 || day.AddDate(0, 0, 1).Day() != 1 {
			return errors.New("expected one month-end snapshot")
		}
	}
	for i, a := range m.Files {
		if !validDate(a.Date) || a.Rows <= 0 || filepath.Base(a.CSV) != a.CSV || !strings.HasSuffix(a.CSV, strings.ReplaceAll(a.Date, "-", "")+".csv") || (i > 0 && a.Date == m.Files[i-1].Date) || (a.Status != "" && filepath.Base(a.Status) != a.Status) {
			return errors.New("invalid manifest entry")
		}
	}
	for _, a := range m.Files {
		var wan *wanStatus
		if a.Status != "" && wanInterface != "" {
			if data, err := os.ReadFile(filepath.Join(dir, a.Status)); err == nil {
				wan = parseWAN(string(data), a.Date, wanInterface)
			}
		}
		if e = importFile(db, a.Date, filepath.Join(dir, a.CSV), a.Rows, cidrs, wan, final); e != nil {
			return fmt.Errorf("%s: %w", a.Date, e)
		}
	}
	return nil
}

func LatestDate(db *sql.DB) (string, error) {
	var d sql.NullString
	e := db.QueryRow("SELECT max(date) FROM snapshots WHERE status='ok'").Scan(&d)
	if e != nil {
		return "", e
	}
	if !d.Valid {
		return "", nil
	}
	return d.String, nil
}
func ListDates(db *sql.DB) ([]string, error) {
	rows, e := db.Query("SELECT date FROM snapshots WHERE status='ok' ORDER BY date DESC")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var d string
		if e = rows.Scan(&d); e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Read reports through the WAL, independently of the sole writer.
func OpenReader(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=busy_timeout(1000)"}).String()
	db, err := sql.Open("sqlite", uri)
	if err == nil {
		db.SetMaxOpenConns(2)
	}
	return db, err
}
