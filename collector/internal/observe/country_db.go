package observe

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"sync/atomic"
	"time"

	mmdb "github.com/oschwald/maxminddb-golang/v2"
	"golang.org/x/sys/unix"
)

// The collector has a 100 MiB service limit. Keep at most two bounded
// snapshots while replacing the database. Never mmap a mutable file.
const maxCountryDBBytes = 12 << 20

type countryDB struct {
	path    string
	current atomic.Pointer[mmdb.Reader]
	file    os.FileInfo // worker only; identifies the last successfully loaded file
}

func sameCountryFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (db *countryDB) reload() error {
	// Do not follow a symlink or block opening a FIFO if the file is
	// replaced between inspection and open.
	before, err := os.Lstat(db.path)
	if err != nil {
		return err
	}
	if sameCountryFile(before, db.file) {
		return nil
	}
	if !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > maxCountryDBBytes {
		return errors.New("invalid country database file")
	}
	fd, err := unix.Open(db.path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), db.path)
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !sameCountryFile(before, opened) {
		return errors.New("country database changed while opening")
	}
	body := make([]byte, opened.Size())
	if _, err = io.ReadFull(f, body); err != nil {
		return err
	}
	after, err := os.Lstat(db.path)
	if err != nil || !sameCountryFile(opened, after) {
		return errors.New("country database changed while reading")
	}
	reader, err := mmdb.OpenBytes(body)
	if err != nil {
		return err
	}
	if err = reader.Verify(); err != nil {
		return err
	}
	// A structurally valid ASN or city-only file cannot replace a country database.
	usable := false
	for row := range reader.Networks() {
		if countryCode(row) != "" {
			usable = true
			break
		}
	}
	if !usable {
		return errors.New("missing country data")
	}
	// OpenBytes readers own no OS mapping. Let in-flight batches finish with
	// the old reader and let Go collect the last reference naturally.
	db.current.Store(reader)
	db.file = after
	return nil
}

func (a *Analytics) Run(ctx context.Context) {
	if a != nil && a.remoteQueue != nil {
		go a.writeRemote(ctx)
	}
	if a == nil || a.countries.path == "" {
		return
	}
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if a.countries.reload() != nil {
				log.Print("offline country database update unavailable")
			}
			t.Reset(5 * time.Minute)
		}
	}
}
