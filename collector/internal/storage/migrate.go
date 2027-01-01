package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// The allowlist is also the readback order. Only project-owned identifiers
// can enter SQL; values (including binary baselines) are always bound.
type table struct{ name, keys string }

var baseTables = []table{
	{"snapshots", "date"}, {"counters", "date,row_key"}, {"finalized_months", "date"}, {"wan_status", "date"},
	{"baseline", "id"}, {"missing_counters", "row_key"}, {"samples", "stamp"}, {"usage", "stamp,id"},
	{"daily", "day,id"}, {"coverage", "day"}, {"coverage_seconds", "day"}, {"port_intervals", "stamp,id"},
	{"device_events", "stamp,mac,kind"}, {"device_observations", "stamp"}, {"wan_checkpoint", "id"},
	{"proxy_usage", "minute,country,via,domain,rule,node,mac"}, {"proxy_coverage", "minute"},
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const pageSize = 384

type page struct {
	cols []string
	rows [][]any
	last []any
}

// Durations originate as whole nanoseconds. Hrana's JSON float conversion
// can round by one representable value. Only tolerate that when both values
// describe exactly the same positive measurement at the source resolution.
func (t table) equal(a, b []any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	if t.name != "port_intervals" || len(a) != 5 || len(b) != 5 || !reflect.DeepEqual(a[:4], b[:4]) {
		return false
	}
	x, ok := a[4].(float64)
	y, valid := b[4].(float64)
	return ok && valid && x > 0 && y > 0 && !math.IsInf(x, 0) && !math.IsInf(y, 0) && math.Nextafter(x, y) == y && math.Round(x*1e9) == math.Round(y*1e9)
}

func (t table) read(ctx context.Context, q queryer, after []any) (page, error) {
	var p page
	if db, ok := q.(*sql.DB); ok && Remote(db) && t.name == "baseline" {
		p.cols = []string{"id", "stamp", "body"}
		stamp, data, err := ReadBaseline(ctx, db)
		if err == sql.ErrNoRows {
			return p, nil
		}
		if err != nil {
			return p, err
		}
		p.rows = [][]any{{int64(1), stamp, data}}
		p.last = []any{int64(1)}
		return p, nil
	}
	query := "SELECT * FROM " + t.name
	if len(after) > 0 {
		query += " WHERE (" + t.keys + ") > " + params(len(after))
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY "+t.keys+" LIMIT ?", append(after, pageSize)...)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	if p.cols, err = rows.Columns(); err != nil {
		return p, err
	}
	dest := make([]any, len(p.cols))
	for rows.Next() {
		v := make([]any, len(p.cols))
		for i := range v {
			dest[i] = &v[i]
		}
		if err = rows.Scan(dest...); err != nil {
			return p, err
		}
		p.rows = append(p.rows, v)
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	if len(p.rows) > 0 {
		for _, k := range strings.Split(t.keys, ",") {
			var v any
			for i, col := range p.cols {
				if col == k {
					v = p.rows[len(p.rows)-1][i]
				}
			}
			if v == nil {
				return p, errors.New("invalid primary key")
			}
			p.last = append(p.last, v)
		}
	}
	return p, nil
}
func params(n int) string { return "(" + strings.Repeat("?,", n-1) + "?)" }

func (t table) insert(ctx context.Context, dst *sql.DB, p page) error {
	tx, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if t.name == "baseline" && Remote(dst) {
		stamp, ok := p.rows[0][1].(int64)
		body, valid := p.rows[0][2].([]byte)
		if !ok || !valid {
			return errBaseline
		}
		if err = WriteBaseline(ctx, tx, true, stamp, body); err != nil {
			return err
		}
		return tx.Commit()
	}
	width := len(p.cols)
	for len(p.rows) > 0 {
		n := min(len(p.rows), 900/width)
		args := make([]any, 0, n*width)
		for _, row := range p.rows[:n] {
			args = append(args, row...)
		}
		values := strings.TrimSuffix(strings.Repeat(params(width)+",", n), ",")
		if _, err = tx.ExecContext(ctx, "INSERT INTO "+t.name+" VALUES "+values, args...); err != nil {
			return err
		}
		p.rows = p.rows[n:]
	}
	return tx.Commit()
}

// Transfer in key order, without OFFSET or a long cloud transaction. During a
// resume only an identical prefix may be skipped, never overwritten.
func transfer(ctx context.Context, src queryer, dst *sql.DB, write bool) (int, error) {
	// A pre-monitoring database has no wan_hours. It can match an empty
	// table on the other side, never a populated one. No source DDL is needed.
	tables := baseTables
	var has [2]int
	sides := []queryer{src, dst}
	for i, q := range sides {
		if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='wan_hours')").Scan(&has[i]); err != nil {
			return 0, err
		}
	}
	if has[0] == 1 && has[1] == 1 {
		tables = append(baseTables[:len(baseTables):len(baseTables)], table{"wan_hours", "hour"})
	} else if has[0] != has[1] {
		populated := src
		if has[1] == 1 {
			populated = dst
		}
		var n int
		if err := populated.QueryRowContext(ctx, "SELECT count(*) FROM wan_hours").Scan(&n); err != nil || n != 0 {
			return 0, errors.New("line history mismatch")
		}
	}
	total := 0
	counts := make([]int, len(tables))
	for i, t := range tables {
		var after []any
		for {
			a, err := t.read(ctx, src, after)
			if err != nil {
				return 0, fmt.Errorf("read source %s: %w", t.name, err)
			}
			b, err := t.read(ctx, dst, after)
			if err != nil {
				return 0, fmt.Errorf("read target %s: %w", t.name, err)
			}
			if !reflect.DeepEqual(a.cols, b.cols) || len(b.rows) > len(a.rows) {
				return 0, fmt.Errorf("schema or count mismatch: %s", t.name)
			}
			for i, row := range b.rows {
				if !t.equal(a.rows[i], row) {
					return 0, fmt.Errorf("row mismatch: %s", t.name)
				}
			}
			if len(a.rows) != len(b.rows) {
				if !write {
					return 0, fmt.Errorf("incomplete table: %s", t.name)
				}
				missing := a
				missing.rows = missing.rows[len(b.rows):]
				if err = t.insert(ctx, dst, missing); err != nil {
					return 0, fmt.Errorf("copy %s: %w", t.name, err)
				}
				b, err = t.read(ctx, dst, after)
				if err != nil {
					return 0, fmt.Errorf("readback %s: %w", t.name, err)
				}
				if !reflect.DeepEqual(a.cols, b.cols) || len(a.rows) != len(b.rows) || !reflect.DeepEqual(a.last, b.last) {
					return 0, fmt.Errorf("readback failed: %s", t.name)
				}
				for i, row := range b.rows {
					if !t.equal(a.rows[i], row) {
						return 0, fmt.Errorf("readback mismatch: %s", t.name)
					}
				}
			}
			total += len(a.rows)
			counts[i] += len(a.rows)
			if len(a.rows) < pageSize {
				break
			}
			after = a.last
		}
	}
	// Count independently of the cursor. Baseline chunks form one logical row.
	var queries []string
	for _, t := range tables {
		if t.name == "baseline" {
			queries = append(queries, "EXISTS(SELECT 1 FROM baseline)")
		} else {
			queries = append(queries, "(SELECT count(*) FROM "+t.name+")")
		}
	}
	for _, q := range []queryer{src, dst} {
		got := make([]int, len(tables))
		args := make([]any, len(tables))
		for i := range got {
			args[i] = &got[i]
		}
		if err := q.QueryRowContext(ctx, "SELECT "+strings.Join(queries, ",")).Scan(args...); err != nil {
			return 0, err
		}
		if !reflect.DeepEqual(counts, got) {
			return 0, errors.New("storage count mismatch")
		}
	}
	return total, nil
}

const catalog = "SELECT name,type,sql FROM sqlite_master WHERE name NOT GLOB 'sqlite_*' AND type IN ('table','view','trigger')"
const metadataDDL = "CREATE TABLE homelab_storage(id INTEGER PRIMARY KEY CHECK(id=1),ready INTEGER NOT NULL CHECK(ready IN (0,1)))"

// sqlite_master omits IF NOT EXISTS. Match the known DDL (including the
// primary key used by the cursor) before writing even a single page.
func normalizedDDL(ddl string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.Replace(ddl, "IF NOT EXISTS ", "", 1))), "")
}

func checkCatalog(ctx context.Context, q queryer, remote bool) error {
	expected := map[string]string{}
	for _, stmt := range strings.Split(schema, ";") {
		ddl := strings.TrimSpace(stmt)
		if name, ok := strings.CutPrefix(ddl, "CREATE TABLE IF NOT EXISTS "); ok {
			name, _, _ = strings.Cut(name, "(")
			expected[strings.TrimSpace(name)] = normalizedDDL(ddl)
		}
	}
	if remote {
		expected["homelab_storage"] = normalizedDDL(metadataDDL)
		expected["baseline"] = normalizedDDL(remoteBaselineDDL)
	}
	rows, err := q.QueryContext(ctx, catalog)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, kind, ddl string
		if err = rows.Scan(&name, &kind, &ddl); err != nil {
			return err
		}
		if kind != "table" || expected[name] == "" || expected[name] != normalizedDDL(ddl) {
			return errors.New("unrecognized database object; use a dedicated HomeLab database")
		}
		delete(expected, name)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	delete(expected, "wan_hours") // optional only on pre-monitoring sites
	if len(expected) > 0 {
		return errors.New("incomplete HomeLab schema")
	}
	return nil
}

func initialize(ctx context.Context, db *sql.DB, empty bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM ("+catalog+")").Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		var state int
		if empty || checkCatalog(ctx, tx, true) != nil || tx.QueryRowContext(ctx, "SELECT ready FROM homelab_storage WHERE id=1").Scan(&state) != nil || state != 0 {
			return errors.New("target must be empty or an unfinished HomeLab migration")
		}
		if err = ensureHours(ctx, tx, sql.NullString{}); err != nil {
			return err
		}
		return tx.Commit()
	}
	if _, err = tx.ExecContext(ctx, metadataDDL); err != nil {
		return err
	}
	if err = createSchema(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO homelab_storage VALUES(1,?)", empty); err != nil {
		return err
	}
	return tx.Commit()
}

// Maintain is only called by the one-shot CLI. Stop all writers for the cutover.
func (s Store) Maintain(ctx context.Context, action, output string) (int, error) {
	if s.remote == nil {
		return 0, errors.New("storage action requires Turso configuration")
	}
	// Dedicated CLI client. Bulk copies may run over a slower link than
	// interactive reports; do not change the service's polling deadlines.
	s.remote = &client{url: s.remote.url, token: s.remote.token, http: s.remote.http, bulkTimeout: 40 * time.Second}
	if action == "restore" {
		return s.restore(ctx, output)
	}
	if output != "" {
		return 0, errors.New("output is only valid for restore")
	}
	dst := s.remoteDB(false)
	defer dst.Close()
	if action == "init" {
		return 0, initialize(ctx, dst, true)
	}
	if action != "migrate" && action != "verify" {
		return 0, errors.New("unknown storage action")
	}
	src, err := (Store{Path: s.Path}).Reader()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	tx, err := src.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, errors.New("cannot open existing local database")
	}
	defer tx.Rollback()
	if err = checkCatalog(ctx, tx, false); err != nil {
		return 0, err
	}
	if action == "migrate" {
		if err = initialize(ctx, dst, false); err != nil {
			return 0, err
		}
	} else if err = checkCatalog(ctx, dst, true); err != nil {
		return 0, err
	}
	n, err := transfer(ctx, tx, dst, action == "migrate")
	if err != nil {
		return 0, err
	}
	if action == "migrate" {
		if _, err = dst.ExecContext(ctx, "UPDATE homelab_storage SET ready=1 WHERE id=1 AND ready=0"); err != nil {
			return 0, err
		}
	}
	var ready int
	if err = dst.QueryRowContext(ctx, "SELECT ready FROM homelab_storage WHERE id=1").Scan(&ready); err != nil || ready != 1 {
		return 0, errors.New("migration incomplete")
	}
	return n, nil
}

// Publish a new SQLite file only after complete readback and checkpoint. Never
// replace the old local copy, including when the requested path is a symlink.
func (s Store) restore(ctx context.Context, path string) (int, error) {
	if !filepath.IsAbs(path) {
		return 0, errors.New("restore requires an absolute output path")
	}
	for _, suffix := range []string{"", "-shm", "-wal", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			return 0, errors.New("restore requires a new, unused path")
		}
	}
	src := s.remoteDB(true)
	defer src.Close()
	var ready int
	if err := src.QueryRowContext(ctx, "SELECT ready FROM homelab_storage WHERE id=1").Scan(&ready); err != nil || ready != 1 {
		return 0, errors.New("Turso unavailable or not initialized")
	}
	var err error
	if err = checkCatalog(ctx, src, true); err != nil {
		return 0, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".homelab-restore-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "restore.sqlite")
	dst, err := (Store{Path: tmp}).Open(ctx)
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	n, err := transfer(ctx, src, dst, true)
	if err != nil {
		return 0, err
	}
	var busy, log, done int
	if err = dst.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &done); err != nil || busy != 0 || log != done {
		return 0, errors.New("restore checkpoint failed")
	}
	if err = dst.Close(); err != nil {
		return 0, err
	}
	if err = os.Chmod(tmp, 0600); err != nil {
		return 0, err
	}
	if err = os.Link(tmp, path); err != nil {
		return 0, err
	}
	return n, nil
}
