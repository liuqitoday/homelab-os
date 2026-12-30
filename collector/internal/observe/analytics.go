package observe

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"maps"
	"net/netip"
	"strings"
	"time"

	mmdb "github.com/oschwald/maxminddb-golang/v2"
	"homelab-os/collector/internal/storage"
)

// Only observed OpenClash intervals are stored. Raw destination IPs and
// connection IDs never enter the database. All dimensions use the same cut.
type Analytics struct {
	remoteQueue chan proxyObservation
	db          *sql.DB
	reader      *sql.DB
	countries   countryDB
	retention   int64
}

func NewAnalytics(db *sql.DB, store storage.Store, file string, days int) (*Analytics, error) {
	a := &Analytics{db: db, reader: db, retention: int64(min(90, days)) * 86400}
	if storage.Remote(db) {
		a.remoteQueue = make(chan proxyObservation, 1)
	}
	if store.Path != "" {
		var err error
		// Separate report pool: long reports cannot queue telemetry or archive writes.
		a.reader, err = store.Reader()
		if err != nil {
			return nil, err
		}
		a.reader.SetMaxOpenConns(1)
	}
	a.countries.path = file
	return a, nil
}

func (a *Analytics) Close() {
	if a.reader != a.db {
		a.reader.Close()
	}
}

var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("64:ff9b::/96"),
}

func country(reader *mmdb.Reader, ip netip.Addr) string {
	if reader == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return ""
	}
	for _, p := range excluded {
		if p.Contains(ip) {
			return ""
		}
	}
	return countryCode(reader.Lookup(ip))
}

func countryCode(row mmdb.Result) string {
	if !row.Found() || row.Err() != nil {
		return ""
	}
	var cc string
	if row.DecodePath(&cc, "country", "iso_code") != nil || cc == "" {
		_ = row.Decode(&cc)
	}
	cc = strings.ToUpper(cc)
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' || cc == "ZZ" {
		return ""
	}
	return cc
}

type usageKey struct {
	country                 string
	via                     bool
	domain, rule, node, mac string
}
type usage struct{ up, down, conns uint64 }

type proxyObservation struct {
	cur     *proxyTrafficSnapshot
	clients []Client
}

// The monitor owns the original snapshots. The cloud worker gets a private
// copy because record marks connections counted only after a confirmed commit.
func (a *Analytics) enqueue(cur *proxyTrafficSnapshot, clients []Client) {
	if cur != nil {
		cur = &proxyTrafficSnapshot{at: cur.at, connections: maps.Clone(cur.connections)}
	}
	select {
	case a.remoteQueue <- proxyObservation{cur, clients}:
	default:
		log.Print("proxy history queue full")
	}
}
func (a *Analytics) writeRemote(ctx context.Context) {
	var prev *proxyTrafficSnapshot
	for {
		select {
		case <-ctx.Done():
			return
		case v := <-a.remoteQueue:
			a.record(ctx, prev, v.cur, v.clients)
			prev = v.cur
		}
	}
}

func (a *Analytics) record(ctx context.Context, prev, cur *proxyTrafficSnapshot, clients []Client) {
	if !validInterval(prev, cur) {
		return
	}
	byIP := map[string]string{}
	for _, c := range clients {
		if c.IP != "" && c.Online != nil && *c.Online {
			if _, exists := byIP[c.IP]; exists {
				byIP[c.IP] = ""
			} else {
				byIP[c.IP] = c.MAC
			}
		}
	}
	reader := a.countries.current.Load()
	var pending []string
	batch := map[usageKey]usage{}
	measured := len(cur.connections) == 0 && len(prev.connections) == 0
	for id, c := range cur.connections {
		up, down, ok := proxyDelta(prev, cur, id, c)
		if !ok {
			continue
		}
		measured = true
		c.counted = prev.connections[id].counted
		cur.connections[id] = c
		if up == 0 && down == 0 {
			continue
		}
		domain := strings.ToLower(c.host)
		if _, e := netip.ParseAddr(domain); e == nil || strings.ContainsAny(domain, " /:@?#") {
			domain = ""
		}
		k := usageKey{country(reader, c.ip), c.isProxy, domain, c.rule, c.exit, byIP[c.source]}
		v := batch[k]
		v.up += up
		v.down += down
		if !c.counted {
			v.conns++
			pending = append(pending, id)
		}
		batch[k] = v
	}
	if !measured {
		return
	}
	timeout := 400 * time.Millisecond
	if a.remoteQueue != nil {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := a.store(ctx, cur.at.Unix(), cur.at.Unix()-prev.at.Unix(), batch); err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Print("proxy sample unavailable")
		}
		return
	}
	for _, id := range pending {
		v := cur.connections[id]
		v.counted = true
		cur.connections[id] = v
	}
}

func (a *Analytics) store(ctx context.Context, at, seconds int64, batch map[usageKey]usage) error {
	minute := at - at%60
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO proxy_coverage VALUES(?,?) ON CONFLICT(minute) DO UPDATE SET seconds=seconds+excluded.seconds`, minute, seconds); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO proxy_usage VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET up=up+excluded.up,down=down+excluded.down,conns=conns+excluded.conns`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for k, v := range batch {
		if _, err = stmt.ExecContext(ctx, minute, k.country, k.via, k.domain, k.rule, k.node, k.mac, v.up, v.down, v.conns); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM proxy_usage WHERE minute<?", minute-a.retention); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM proxy_coverage WHERE minute<?", minute-a.retention); err != nil {
		return err
	}
	return tx.Commit()
}

type countryUsage struct {
	Up     int64 `json:"up"`
	Down   int64 `json:"down"`
	Proxy  int64 `json:"proxy"`
	Direct int64 `json:"direct"`
	Conns  int64 `json:"conns"`
}

var windows = map[string]int64{"15m": 900, "1h": 3600, "6h": 21600, "24h": 86400, "7d": 604800, "30d": 2592000, "90d": 7776000}

func (a *Analytics) Report(ctx context.Context, win string, now time.Time) (map[string]any, error) {
	duration, ok := windows[win]
	if !ok || a == nil {
		return nil, errors.New("no proxy observations")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	end := now.Unix() / 60 * 60
	since := end - duration + 60
	tx, err := a.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var seconds int64
	if err = tx.QueryRowContext(ctx, "SELECT sum(seconds) FROM proxy_coverage WHERE minute BETWEEN ? AND ?", since, end).Scan(&seconds); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT country,via,sum(up),sum(down),sum(conns) FROM proxy_usage WHERE minute BETWEEN ? AND ? GROUP BY country,via`, since, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	countries := map[string]countryUsage{}
	var pu, pd, du, dd, connections int64
	for rows.Next() {
		var cc string
		var via bool
		var up, down, conns int64
		if err = rows.Scan(&cc, &via, &up, &down, &conns); err != nil {
			return nil, err
		}
		v := countries[cc]
		v.Up += up
		v.Down += down
		v.Conns += conns
		connections += conns
		if via {
			pu += up
			pd += down
			v.Proxy += up + down
		} else {
			du += up
			dd += down
			v.Direct += up + down
		}
		if cc != "" {
			countries[cc] = v
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	report := map[string]any{"ok": true, "window": win, "observedSeconds": seconds, "countries": countries, "summary": map[string]int64{
		"proxyUp": pu, "proxyDown": pd, "directUp": du, "directDown": dd, "totalUp": pu + du, "totalDown": pd + dd, "totalConns": connections}}
	// Columns are constants, never request parameters. Mixed routes/countries
	// are not collapsed into a single arbitrary label.
	for name, col := range map[string]string{"topDomains": "domain", "topProxies": "node", "topRules": "rule", "topClients": "mac"} {
		extra := ""
		if col == "node" {
			extra = " AND via=1"
		}
		q := `SELECT ` + col + `,sum(up),sum(down),sum(conns),sum((up+down)*via),
 CASE WHEN min(country)=max(country) THEN min(country) ELSE '' END,
 CASE WHEN min(node)=max(node) THEN min(node) ELSE '' END,
 CASE WHEN min(rule)=max(rule) THEN min(rule) ELSE '' END
 FROM proxy_usage WHERE minute BETWEEN ? AND ? AND ` + col + `<>''` + extra + ` GROUP BY ` + col + ` ORDER BY sum(up+down) DESC,1 LIMIT 100`
		rows, err := tx.QueryContext(ctx, q, since, end)
		if err != nil {
			return nil, err
		}
		list := []map[string]any{}
		for rows.Next() {
			var key, cc, node, rule string
			var up, down, n, via int64
			if err = rows.Scan(&key, &up, &down, &n, &via, &cc, &node, &rule); err != nil {
				rows.Close()
				return nil, err
			}
			item := map[string]any{"key": key, "up": up, "down": down, "total": up + down, "conns": n, "proxyBytes": via, "isProxy": via == up+down, "country": cc, "egress": node, "rule": rule}
			if col == "mac" {
				item["mac"] = key
			}
			list = append(list, item)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return nil, err
		}
		report[name] = list
	}
	return report, nil
}
