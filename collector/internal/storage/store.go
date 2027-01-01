package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

//go:embed schema.sql
var schema string

func (s Store) remoteDB(reader bool) *sql.DB {
	db := sql.OpenDB(&connector{c: s.remote, readOnly: reader})
	db.SetMaxOpenConns(2)
	return db
}

func (s Store) Open(ctx context.Context) (*sql.DB, error) {
	if s.remote != nil {
		db := s.remoteDB(false)
		var ready int
		var hours sql.NullString
		if err := db.QueryRowContext(ctx, "SELECT ready,(SELECT sql FROM sqlite_master WHERE name='wan_hours') FROM homelab_storage WHERE id=1").Scan(&ready, &hours); err != nil || ready != 1 {
			db.Close()
			return nil, errors.New("Turso unavailable or not initialized; check credentials and storage migration")
		}
		// Existing cloud sites predate line monitoring. Only ever add the
		// one missing table, and only after checking the ready marker.
		if err := ensureHours(ctx, db, hours); err != nil {
			db.Close()
			return nil, err
		}
		return db, nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", s.Path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;"+schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func ensureHours(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, existing sql.NullString) error {
	for _, stmt := range strings.Split(schema, ";") {
		if strings.HasPrefix(strings.TrimSpace(stmt), "CREATE TABLE IF NOT EXISTS wan_hours(") {
			if !existing.Valid {
				_, err := db.ExecContext(ctx, stmt)
				return err
			}
			if normalizedDDL(existing.String) == normalizedDDL(stmt) {
				return nil
			}
			break
		}
	}
	return errors.New("unexpected WAN history schema")
}

func (s Store) Reader() (*sql.DB, error) {
	if s.remote != nil {
		return s.remoteDB(true), nil
	}
	abs, err := filepath.Abs(s.Path)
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

func createSchema(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range strings.Split(schema, ";") {
		if strings.HasPrefix(strings.TrimSpace(stmt), "CREATE TABLE IF NOT EXISTS baseline(") {
			stmt = remoteBaselineDDL
		}
		if strings.TrimSpace(stmt) != "" {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
	}
	return nil
}
