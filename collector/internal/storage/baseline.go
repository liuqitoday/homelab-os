package storage

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"time"
)

// A full nlbwmon CSV can exceed libSQL's single-value limit. Cloud-only
// chunks are one gzip stream (with length and CRC), replaced in the very
// same transaction as the sample. The local SQLite format is unchanged.
const maxCSV = 5 << 20
const readBaselineSQL = "SELECT stamp,length(body),substr(body,?,?) FROM baseline WHERE id=?"
const remoteBaselineDDL = "CREATE TABLE baseline(id INTEGER PRIMARY KEY CHECK(id>=1), stamp INTEGER NOT NULL, body BLOB NOT NULL)"

var errBaseline = errors.New("invalid traffic baseline")

type baseline struct {
	stamp int64
	body  []byte
}

// Only the live sampler can reuse the last confirmed baseline. Maintenance
// and verification always fetch and validate the bytes from the server.
func CaptureBaseline(ctx context.Context, db *sql.DB) (int64, []byte, error) {
	c := db.Driver().(*connector).c
	if b := c.baseline.Load(); b != nil {
		var current sql.NullInt64
		if err := db.QueryRowContext(ctx, "SELECT (SELECT stamp FROM baseline WHERE id=1)").Scan(&current); err != nil {
			return 0, nil, err
		}
		if current.Valid && current.Int64 == b.stamp {
			return b.stamp, b.body, nil
		}
	}
	return ReadBaseline(ctx, db)
}

func RememberBaseline(db *sql.DB, stamp int64, body []byte) {
	if c, ok := db.Driver().(*connector); ok {
		c.c.baseline.Store(&baseline{stamp, bytes.Clone(body)})
	}
}

func WriteBaseline(ctx context.Context, tx *sql.Tx, remote bool, stamp int64, body []byte) error {
	if !remote {
		_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO baseline VALUES(1,?,?)", stamp, body)
		return err
	}
	if len(body) == 0 || len(body) > maxCSV {
		return errBaseline
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(body); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM baseline"); err != nil {
		return err
	}
	for id := 1; buf.Len() > 0; id++ {
		if _, err := tx.ExecContext(ctx, "INSERT INTO baseline VALUES(?,?,?)", id, stamp, buf.Next(1<<20)); err != nil {
			return err
		}
	}
	return nil
}

func ReadBaseline(ctx context.Context, q queryer) (int64, []byte, error) {
	// Small, independently versioned reads avoid a long-lived transaction on
	// a slow link. A changed stamp or incomplete gzip stream fails the sample.
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var parts int
	if err := q.QueryRowContext(ctx, "SELECT count(*) FROM baseline").Scan(&parts); err != nil {
		return 0, nil, err
	}
	if parts == 0 {
		return 0, nil, sql.ErrNoRows
	}
	if parts > 6 {
		return 0, nil, errBaseline
	}
	var compressed bytes.Buffer
	var stamp int64
	const size = 32 << 10
	for id := 1; id <= parts; id++ {
		total := 1 << 20
		for offset := 0; offset < total; offset += size {
			var at int64
			var length int
			var data []byte
			err := q.QueryRowContext(ctx, readBaselineSQL, offset+1, size, id).Scan(&at, &length, &data)
			if err == sql.ErrNoRows {
				return 0, nil, errBaseline
			}
			if err != nil {
				return 0, nil, err
			}
			if length <= offset || length > 1<<20 || (offset > 0 && total != length) || (compressed.Len() > 0 && stamp != at) || len(data) != min(size, length-offset) {
				return 0, nil, errBaseline
			}
			stamp = at
			total = length
			compressed.Write(data)
		}
	}
	zr, err := gzip.NewReader(&compressed)
	if err != nil {
		return 0, nil, errBaseline
	}
	defer zr.Close()
	data, err := io.ReadAll(io.LimitReader(zr, maxCSV+1))
	if err != nil || len(data) == 0 || len(data) > maxCSV {
		return 0, nil, errBaseline
	}
	return stamp, data, nil
}
