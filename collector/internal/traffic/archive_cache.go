package traffic

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"homelab-os/collector/internal/storage"
)

// HistoryReader belongs to one DB pool. Only immutable archive rows are
// reused; live coverage, labels and the archive manifest are always fresh.
type HistoryReader struct {
	db   *sql.DB
	gate chan struct{}
	days archiveCache
}

type archivedDay struct {
	version string
	rows    map[string]raw
	wan     *wanStatus
	cost    int
}
type archiveCache struct {
	days map[string]archivedDay
	size int
}

// Account conservatively for map buckets and strings. Prefer recent days
// when a long report exceeds the cache budget.
func (c *archiveCache) put(date string, day archivedDay) {
	const budget = 12 << 20
	if day.cost > budget {
		return
	}
	if c.days == nil {
		c.days = make(map[string]archivedDay)
	}
	c.size += day.cost - c.days[date].cost
	c.days[date] = day
	for c.size > budget {
		oldest := date
		for k := range c.days {
			oldest = min(k, oldest)
		}
		c.size -= c.days[oldest].cost
		delete(c.days, oldest)
	}
}

func NewHistoryReader(db *sql.DB) *HistoryReader {
	h := &HistoryReader{db: db}
	if storage.Remote(db) {
		h.gate = make(chan struct{}, 1)
	}
	return h
}

// Fetch the current and preceding month once at startup. No gateway probes
// or polling. An interrupted warmup leaves normal on-demand reads available.
func (h *HistoryReader) Warm(ctx context.Context) {
	if h.gate == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	end, err := LatestDate(ctx, h.db)
	if err != nil || end == "" {
		return
	}
	start, err := HistoryRange(end, 32)
	if err != nil {
		return
	}
	_, _ = h.Read(ctx, start, end, Names{})
}

type archiveRead struct {
	cache    *archiveCache
	versions map[string]string
	pending  archiveCache
}

func (h *HistoryReader) beginArchive(version string) *archiveRead {
	if h.gate == nil {
		return nil
	}
	a := &archiveRead{cache: &h.days, versions: map[string]string{}}
	for _, part := range strings.Split(version, ",") {
		if d, v, ok := strings.Cut(part, ":"); ok {
			a.versions[d] = v
		}
	}
	return a
}
func (a *archiveRead) load(ctx context.Context, w *historyWindow, q queryer, d time.Time, end, latest string, g groups) error {
	date := d.Format(time.DateOnly)
	if a == nil || date > latest || date <= w.end {
		return w.load(ctx, q, d, end, latest, g)
	}
	if day, ok := a.cache.days[date]; ok && day.version != "" && day.version == a.versions[date] {
		*w = historyWindow{end: date, counts: map[string]map[string]raw{date: day.rows}, wan: map[string]*wanStatus{date: day.wan}}
		return nil
	}
	// Stop at the next cached day, so one corrected snapshot does not force
	// another download of an entire week.
	for i := 1; i < 7; i++ {
		next := d.AddDate(0, 0, i).Format(time.DateOnly)
		if day, ok := a.cache.days[next]; ok && day.version == a.versions[next] {
			end = min(end, d.AddDate(0, 0, i-1).Format(time.DateOnly))
			break
		}
	}
	if err := w.load(ctx, q, d, end, latest, g); err != nil {
		return err
	}
	for k, rows := range w.counts {
		if a.versions[k] == "" {
			continue
		}
		cost := 512
		for key, v := range rows {
			cost += 256 + len(key) + len(v.mac) + len(v.ip)
		}
		a.pending.put(k, archivedDay{a.versions[k], rows, w.wan[k], cost})
	}
	return nil
}
