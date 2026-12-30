package storage

import (
	"math"
	"path/filepath"
	"testing"
)

func TestPortDurationRoundTrip(t *testing.T) {
	tbl := table{"port_intervals", "stamp,id"}
	values := func(s float64) []any { return []any{int64(1), "port", int64(42), int64(100), s} }
	a := values(5.123456789)
	b := values(math.Nextafter(5.123456789, 6))
	if !tbl.equal(a, b) || tbl.equal(a, values(5.123456790)) || tbl.equal(a, values(math.Nextafter(b[4].(float64), 6))) {
		t.Fatal("duration precision mismatch")
	}
	b[2] = int64(43)
	if tbl.equal(a, b) {
		t.Fatal("allowed byte difference")
	}
}

func TestTransferResumesOnlyAnIdenticalPrefix(t *testing.T) {
	ctx := t.Context()
	src, err := (Store{Path: filepath.Join(t.TempDir(), "source.sqlite")}).Open(ctx)
	must(t, err)
	defer src.Close()
	dst, err := (Store{Path: filepath.Join(t.TempDir(), "target.sqlite")}).Open(ctx)
	must(t, err)
	defer dst.Close()
	const seed = "WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<?) INSERT INTO samples SELECT x,x-1,'sample',x,NULL FROM n"
	_, err = src.Exec(seed, 2*pageSize)
	must(t, err)
	_, err = dst.Exec(seed, pageSize+2)
	must(t, err)
	if _, err = transfer(ctx, src, dst, false); err == nil {
		t.Fatal("verify accepted partial copy")
	}
	_, err = dst.Exec("UPDATE samples SET tx=0 WHERE stamp=?", pageSize+1)
	must(t, err)
	if _, err = transfer(ctx, src, dst, true); err == nil {
		t.Fatal("overwrote mismatched prefix")
	}
	var value int
	must(t, dst.QueryRow("SELECT tx FROM samples WHERE stamp=?", pageSize+1).Scan(&value))
	if value != 0 {
		t.Fatal("changed mismatched row")
	}
	_, err = dst.Exec("UPDATE samples SET tx=stamp")
	must(t, err)
	count, err := transfer(ctx, src, dst, true)
	must(t, err)
	if count != 2*pageSize {
		t.Fatal("incorrect count")
	}
	_, err = transfer(ctx, src, dst, false)
	must(t, err)
	_, err = dst.Exec("CREATE VIEW unexpected AS SELECT 1")
	must(t, err)
	if checkCatalog(ctx, dst, false) == nil {
		t.Fatal("accepted unknown view")
	}
}
