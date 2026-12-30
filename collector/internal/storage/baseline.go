package storage

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
)

// A full nlbwmon CSV can exceed libSQL's single-value limit. Cloud-only
// chunks are one gzip stream (with length and CRC), replaced in the very
// same transaction as the sample. The local SQLite format is unchanged.
const maxCSV = 5 << 20
const remoteBaselineDDL = "CREATE TABLE baseline(id INTEGER PRIMARY KEY CHECK(id>=1), stamp INTEGER NOT NULL, body BLOB NOT NULL)"

var errBaseline = errors.New("invalid traffic baseline")

func WriteBaseline(ctx context.Context, tx *sql.Tx, remote bool, stamp int64, body []byte) error {
	if !remote {
		_, err := tx.ExecContext(ctx, "INSERT OR REPLACE INTO baseline VALUES(1,?,?)", stamp, body)
		return err
	}
	if len(body) == 0 || len(body) > maxCSV {
		return errBaseline
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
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
	rows, err := q.QueryContext(ctx, "SELECT id,stamp,body FROM baseline ORDER BY id")
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var compressed bytes.Buffer
	var stamp int64
	part := 0
	for rows.Next() {
		var id int
		var at int64
		var data []byte
		if err = rows.Scan(&id, &at, &data); err != nil {
			return 0, nil, err
		}
		if id != part+1 || (part > 0 && stamp != at) || len(data) == 0 || len(data) > 1<<20 {
			return 0, nil, errBaseline
		}
		part = id
		stamp = at
		compressed.Write(data)
	}
	if err = rows.Err(); err != nil {
		return 0, nil, err
	}
	if part == 0 {
		return 0, nil, sql.ErrNoRows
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
