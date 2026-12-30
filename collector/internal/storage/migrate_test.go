package storage

import (
	"path/filepath"
	"testing"
)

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
