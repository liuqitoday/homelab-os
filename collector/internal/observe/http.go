package observe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxProxyEntries  = 2000
	maxProxyOptions  = 2000
	maxProxyHistory  = 20
	maxProxyFlows    = 500
	maxProxyFlowText = 640
)

type ProxyHistoryPoint struct {
	Time  string `json:"time,omitempty"`
	Delay *int   `json:"delay,omitempty"`
}

// ProxyEntry contains only the fields the read-only console renders from
// OpenClash. Credentials, server addresses, UUIDs and transport options are
// deliberately not part of this type, so response fields cannot leak through
// JSON decoding.
type ProxyEntry struct {
	Name    string              `json:"name,omitempty"`
	Type    string              `json:"type,omitempty"`
	Now     string              `json:"now,omitempty"`
	All     []string            `json:"all,omitempty"`
	Alive   *bool               `json:"alive,omitempty"`
	Hidden  bool                `json:"hidden,omitempty"`
	History []ProxyHistoryPoint `json:"history,omitempty"`
}

// ProxyFlow matches the read-only flow shape consumed by the original UI.
// Every flow is explicitly non-controllable: the collector never closes it.
type ProxyFlow struct {
	Source       string  `json:"source"`
	Controllable bool    `json:"controllable"`
	ID           string  `json:"id"`
	Time         string  `json:"time"`
	SourceIP     string  `json:"sourceIp"`
	Host         string  `json:"host"`
	Port         *int    `json:"port,omitempty"`
	Network      string  `json:"network,omitempty"`
	Rule         string  `json:"rule"`
	RulePayload  string  `json:"rulePayload"`
	Egress       string  `json:"egress"`
	IsProxy      bool    `json:"isProxy"`
	DownloadMB   float64 `json:"downloadMb"`
	UploadMB     float64 `json:"uploadMb"`
}

type proxyTrafficCounters struct {
	upload                   uint64
	download                 uint64
	isProxy                  bool
	unknown                  bool
	started                  time.Time
	direct                   bool
	ip                       netip.Addr
	host, rule, exit, source string
	counted                  bool
}

type proxyTrafficSnapshot struct {
	at          time.Time
	connections map[string]proxyTrafficCounters
}

type Proxy struct {
	Version        string                `json:"version"`
	Node           string                `json:"node"`
	Connections    *int                  `json:"connections"`
	Mode           string                `json:"mode,omitempty"`
	Group          string                `json:"group,omitempty"`
	Selection      []string              `json:"selection,omitempty"`
	Proxies        map[string]ProxyEntry `json:"proxies,omitempty"`
	Flows          []ProxyFlow           `json:"flows,omitempty"`
	FlowsTruncated bool                  `json:"flowsTruncated,omitempty"`
	// Rates contains proxy-attributed connection throughput in bytes per second.
	// A nil element records an interval without two valid monotonic snapshots.
	Rates    []*Rate               `json:"rates,omitempty"`
	snapshot *proxyTrafficSnapshot `json:"-"`
}

func privateURL(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	ip, e := netip.ParseAddr(u.Hostname())
	return e == nil && (ip.IsPrivate() || ip.IsLoopback())
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var reader = &http.Client{Timeout: 3 * time.Second, CheckRedirect: noRedirect, Transport: &http.Transport{MaxIdleConns: 3, IdleConnTimeout: 30 * time.Second}}

func get(ctx context.Context, client *http.Client, endpoint, key string, dst any) bool {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if e != nil {
		return false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, e := client.Do(req)
	if e != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(dst) == nil
}

// Only metadata is reusable. Never retain connection counters, rate history
// or raw API responses in this cache. The monitor serializes access.
type proxyMetadata struct {
	version             string
	versionAt, policyAt time.Time
	mode, node, group   string
	selection           []string
	entries             map[string]ProxyEntry
}

func (c Config) proxyEndpoint() (string, string, bool) {
	p := c.OpenClash
	base := strings.TrimRight(p.URL, "/")
	if !privateURL(base) {
		return "", "", false
	}
	key := ""
	if p.SecretFile != "" {
		info, err := os.Lstat(p.SecretFile)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return "", "", false
		}
		data, e := os.ReadFile(p.SecretFile)
		if e != nil {
			return "", "", false
		}
		key = strings.TrimSpace(string(data))
		if key == "" {
			return "", "", false
		}
	}
	return base, key, true
}

func (c Config) proxyCounters(ctx context.Context) *proxyTrafficSnapshot {
	base, key, ok := c.proxyEndpoint()
	if !ok {
		return nil
	}
	var active struct{ Connections []rawProxyConnection }
	if !get(ctx, reader, base+"/connections", key, &active) || active.Connections == nil {
		return nil
	}
	return &proxyTrafficSnapshot{at: time.Now(), connections: proxyConnectionCounters(active.Connections)}
}

func (c Config) proxy(ctx context.Context) *Proxy {
	return new(proxyMetadata).read(ctx, c, time.Now())
}

func (cache *proxyMetadata) read(ctx context.Context, c Config, now time.Time) (out *Proxy) {
	defer func() {
		if out == nil || out.snapshot == nil || ctx.Err() != nil {
			*cache = proxyMetadata{}
		}
	}()
	p := c.OpenClash
	base, key, ok := c.proxyEndpoint()
	if !ok {
		return nil
	}

	if cache.version == "" || now.Sub(cache.versionAt) >= 30*time.Minute {
		var version struct{ Version string }
		if !get(ctx, reader, base+"/version", key, &version) || version.Version == "" {
			return nil
		}
		*cache = proxyMetadata{version: version.Version, versionAt: now}
	}
	out = &Proxy{Version: cache.version}
	var active struct {
		Connections []rawProxyConnection `json:"connections"`
	}
	if get(ctx, reader, base+"/connections", key, &active) && active.Connections != nil {
		n := len(active.Connections)
		out.Connections = &n
		out.Flows, out.FlowsTruncated = proxyFlows(active.Connections)
		out.snapshot = &proxyTrafficSnapshot{
			at:          time.Now(),
			connections: proxyConnectionCounters(active.Connections),
		}
	} else if !cache.policyAt.IsZero() {
		return nil
	}

	if cache.entries != nil && now.Sub(cache.policyAt) < time.Minute {
		out.Mode, out.Group, out.Node = cache.mode, cache.group, cache.node
		out.Proxies, out.Selection = cache.entries, cache.selection
		return out
	}
	var config struct{ Mode string }
	if get(ctx, reader, base+"/configs", key, &config) {
		out.Mode = proxyToken(config.Mode, 24)
	}
	var groups struct {
		Proxies map[string]rawProxy `json:"proxies"`
	}
	if !get(ctx, reader, base+"/proxies", key, &groups) || groups.Proxies == nil {
		return out
	}
	entries := proxyEntries(groups.Proxies, maxProxyEntries)
	if proxyNeedsProviders(entries, p.Group) {
		entries = mergeProviderEntries(entries, fetchProviderEntries(ctx, base, key))
	}
	out.Proxies = entries
	out.Group = proxyName(p.Group)
	out.Node, out.Selection = resolveProxySelection(entries, p.Group)
	if out.Mode == "" {
		return out
	}
	cache.policyAt = now
	cache.mode, cache.node, cache.group = out.Mode, out.Node, out.Group
	cache.selection, cache.entries = out.Selection, entries
	return out
}

type rawProxyHistory struct {
	Time  string `json:"time"`
	Delay *int   `json:"delay"`
}

type rawProxy struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Now     string            `json:"now"`
	All     []string          `json:"all"`
	Alive   *bool             `json:"alive"`
	Hidden  bool              `json:"hidden"`
	History []rawProxyHistory `json:"history"`
}

type rawProxyConnection struct {
	ID       string `json:"id"`
	Metadata struct {
		SourceIP        string          `json:"sourceIP"`
		SourcePort      json.RawMessage `json:"sourcePort"`
		DestinationIP   string          `json:"destinationIP"`
		Host            string          `json:"host"`
		Network         string          `json:"network"`
		DestinationPort json.RawMessage `json:"destinationPort"`
	} `json:"metadata"`
	Upload      *uint64         `json:"upload"`
	Download    *uint64         `json:"download"`
	Start       json.RawMessage `json:"start"`
	Chains      []string        `json:"chains"`
	Rule        string          `json:"rule"`
	RulePayload string          `json:"rulePayload"`
}

func proxyText(s string, max int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ""
		}
	}
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		return string(r[:max])
	}
	return s
}

func proxyName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > 512 {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return s
}

func proxyToken(s string, max int) string {
	s = strings.ToLower(proxyText(s, max))
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.' {
			return ""
		}
	}
	return s
}

func proxyBuiltin(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return true
	default:
		return false
	}
}

func proxyHistory(in []rawProxyHistory) []ProxyHistoryPoint {
	if len(in) == 0 {
		return nil
	}
	start := max(0, len(in)-maxProxyHistory)
	out := make([]ProxyHistoryPoint, 0, min(len(in), maxProxyHistory))
	for _, v := range in[start:] {
		point := ProxyHistoryPoint{Time: proxyText(v.Time, 64)}
		if v.Delay != nil && *v.Delay >= 0 {
			delay := *v.Delay
			point.Delay = &delay
		}
		if point.Time != "" || point.Delay != nil {
			out = append(out, point)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeProxyEntry(key string, raw rawProxy) (string, ProxyEntry, bool) {
	name := proxyName(key)
	if name == "" {
		name = proxyName(raw.Name)
	}
	if name == "" {
		return "", ProxyEntry{}, false
	}
	entry := ProxyEntry{
		Name:    name,
		Type:    proxyName(raw.Type),
		Now:     proxyName(raw.Now),
		Hidden:  raw.Hidden,
		History: proxyHistory(raw.History),
	}
	if raw.Alive != nil {
		alive := *raw.Alive
		entry.Alive = &alive
	}
	if len(raw.All) > 0 {
		seen := map[string]bool{}
		for i, option := range raw.All {
			if i >= maxProxyOptions {
				break
			}
			option = proxyName(option)
			if option == "" || seen[option] {
				continue
			}
			seen[option] = true
			entry.All = append(entry.All, option)
		}
	}
	if entry.Type == "" && entry.Now == "" && len(entry.All) == 0 && len(entry.History) == 0 && entry.Alive == nil {
		return "", ProxyEntry{}, false
	}
	return name, entry, true
}

func proxyEntries(raw map[string]rawProxy, limit int) map[string]ProxyEntry {
	out := make(map[string]ProxyEntry, min(len(raw), limit))
	for key, value := range raw {
		if len(out) >= limit {
			break
		}
		if name, entry, ok := normalizeProxyEntry(key, value); ok {
			out[name] = entry
		}
	}
	return out
}

func proxyNeedsProviders(entries map[string]ProxyEntry, group string) bool {
	needed := false
	for _, entry := range entries {
		for _, option := range entry.All {
			if _, ok := entries[option]; !ok && !proxyBuiltin(option) {
				needed = true
			}
		}
	}
	if group != "" {
		name := group
		selected := false
		for range 12 {
			entry, ok := entries[name]
			if !ok {
				return needed || selected && !proxyBuiltin(name)
			}
			if entry.Now == "" {
				return needed
			}
			selected = true
			name = entry.Now
		}
		return needed
	}
	return needed
}

func fetchProviderEntries(ctx context.Context, base, key string) map[string]ProxyEntry {
	var providers struct {
		Providers map[string]struct {
			Proxies []rawProxy `json:"proxies"`
		} `json:"providers"`
	}
	if !get(ctx, reader, base+"/providers/proxies", key, &providers) {
		return nil
	}
	out := map[string]ProxyEntry{}
	for _, provider := range providers.Providers {
		for _, raw := range provider.Proxies {
			if len(out) >= maxProxyEntries {
				return out
			}
			name, entry, ok := normalizeProxyEntry(raw.Name, raw)
			if !ok || entry.Type == "" {
				continue
			}
			if _, exists := out[name]; !exists {
				out[name] = entry
			}
		}
	}
	return out
}

func mergeProviderEntries(entries, providers map[string]ProxyEntry) map[string]ProxyEntry {
	for name, provider := range providers {
		entry, exists := entries[name]
		if exists {
			if entry.Type == "" {
				entry.Type = provider.Type
			}
			if len(entry.History) == 0 && len(provider.History) > 0 {
				entry.History = provider.History
			}
			if entry.Alive == nil && provider.Alive != nil {
				alive := *provider.Alive
				entry.Alive = &alive
			}
			entries[name] = entry
			continue
		}
		if len(entries) >= maxProxyEntries {
			break
		}
		entries[name] = provider
	}
	return entries
}

func resolveProxySelection(entries map[string]ProxyEntry, group string) (string, []string) {
	if group == "" {
		return "", nil
	}
	name := group
	selected := false
	seen := map[string]bool{}
	var selection []string
	for range 12 {
		if seen[name] {
			break
		}
		seen[name] = true
		entry, ok := entries[name]
		if !ok {
			break
		}
		if entry.Now == "" {
			if selected && entry.Type != "" && !strings.EqualFold(entry.Type, "LoadBalance") {
				return name, selection
			}
			break
		}
		if len(selection) == 0 || selection[len(selection)-1] != name {
			selection = append(selection, name)
		}
		selected = true
		name = entry.Now
	}
	return "", selection
}

func proxyPort(raw json.RawMessage) *int {
	value := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return nil
	}
	return &port
}

var proxyTimeZone = time.FixedZone("CST", 8*60*60)

func proxyStart(raw json.RawMessage) string {
	value := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if value == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t.In(proxyTimeZone).Format("01/02 15:04:05")
	}
	if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
		return time.Unix(n, 0).In(proxyTimeZone).Format("01/02 15:04:05")
	}
	return ""
}

func proxyFlowID(raw string) string {
	id := proxyText(raw, 128)
	if id == "" {
		return ""
	}
	for _, r := range id {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != ':' && r != '.' {
			return ""
		}
	}
	return id
}

func proxySourceIP(raw string) string {
	raw = strings.TrimSpace(raw)
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return ""
	}
	return addr.Unmap().String()
}

func proxyFlowTarget(host, destination string) string {
	if value := proxyText(host, 512); value != "" {
		return value
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(destination))
	if err != nil {
		return ""
	}
	return addr.String()
}

func proxyEgress(chains []string) (string, bool) {
	// Mihomo reports chains from the leaf exit back toward the policy group,
	// e.g. ["Provider Exit", "Main", "GLOBAL"]. The first entry is the
	// outbound that actually handled the connection.
	if len(chains) == 0 {
		return "", false
	}
	value := proxyName(chains[0])
	switch upper := strings.ToUpper(value); upper {
	case "DIRECT", "REJECT", "REJECT-DROP":
		return upper, false
	case "", "PASS", "COMPATIBLE", "UNKNOWN":
		return "", false
	default:
		return value, true
	}
}

// SpeedEgress verifies the particular CONNECT tunnel used by the test. A
// policy selection alone cannot prove how the rules routed this destination.
func SpeedEgress(ctx context.Context, client *http.Client, base, key string, local netip.AddrPort) string {
	var active struct{ Connections []rawProxyConnection }
	if !local.IsValid() || !get(ctx, client, strings.TrimRight(base, "/")+"/connections", key, &active) {
		return ""
	}
	for _, c := range active.Connections {
		m := c.Metadata
		addr, err := netip.ParseAddr(m.SourceIP)
		port := proxyPort(m.SourcePort)
		if err != nil || port == nil || addr.Unmap() != local.Addr().Unmap() || *port != int(local.Port()) || !strings.EqualFold(m.Host, "speed.cloudflare.com") {
			continue
		}
		if exit, proxied := proxyEgress(c.Chains); proxied {
			return exit
		}
	}
	return ""
}

func proxyConnectionCounters(raw []rawProxyConnection) map[string]proxyTrafficCounters {
	out := make(map[string]proxyTrafficCounters, len(raw))
	for _, conn := range raw {
		id := proxyFlowID(conn.ID)
		if _, dup := out[id]; id == "" || dup || conn.Upload == nil || conn.Download == nil {
			out[id] = proxyTrafficCounters{unknown: true}
			continue
		}
		egress, isProxy := proxyEgress(conn.Chains)
		var started time.Time
		if len(conn.Start) > 0 {
			_ = json.Unmarshal(conn.Start, &started)
		}
		ip, _ := netip.ParseAddr(conn.Metadata.DestinationIP)
		out[id] = proxyTrafficCounters{
			started: started, direct: egress == "DIRECT", ip: ip.Unmap(), exit: egress, host: proxyText(conn.Metadata.Host, 253), rule: proxyText(conn.Rule, 128), source: proxySourceIP(conn.Metadata.SourceIP),
			upload:   *conn.Upload,
			download: *conn.Download,
			isProxy:  isProxy,
			unknown:  egress == "",
		}
	}
	return out
}

func proxyFlows(raw []rawProxyConnection) ([]ProxyFlow, bool) {
	out := make([]ProxyFlow, 0, min(len(raw), maxProxyFlows))
	truncated := len(raw) > maxProxyFlows
	for _, conn := range raw {
		if len(out) >= maxProxyFlows {
			break
		}
		id := proxyFlowID(conn.ID)
		if id == "" || conn.Upload == nil || conn.Download == nil {
			continue
		}
		egress, isProxy := proxyEgress(conn.Chains)
		out = append(out, ProxyFlow{
			Source:       "mihomo",
			Controllable: false,
			ID:           id,
			Time:         proxyStart(conn.Start),
			SourceIP:     proxySourceIP(conn.Metadata.SourceIP),
			Host:         proxyFlowTarget(conn.Metadata.Host, conn.Metadata.DestinationIP),
			Port:         proxyPort(conn.Metadata.DestinationPort),
			Network:      proxyToken(conn.Metadata.Network, 16),
			Rule:         proxyText(conn.Rule, 128),
			RulePayload:  proxyText(conn.RulePayload, maxProxyFlowText),
			Egress:       egress,
			IsProxy:      isProxy,
			DownloadMB:   math.Round(float64(*conn.Download)/(1<<20)*1000) / 1000,
			UploadMB:     math.Round(float64(*conn.Upload)/(1<<20)*1000) / 1000,
		})
	}
	if len(out) == 0 {
		return nil, truncated
	}
	return out, truncated
}

func playlist(ctx context.Context, endpoint string) *bool {
	if !privateURL(endpoint) {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	res, err := reader.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
	if err != nil {
		return nil
	}
	ok := res.StatusCode == 200 && strings.Contains(string(body), "#EXTM3U")
	return &ok
}

func (c Config) Validate() error {
	for _, path := range []string{c.PingSocket, c.DockerSocket, c.DockerFeed, c.OpenClash.SecretFile, c.OpenClash.CountryDB} {
		if path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
			return errors.New("absolute local paths required")
		}
	}
	if c.DockerSocket != "" && c.DockerFeed != "" {
		return errors.New("choose one container source")
	}
	for _, u := range c.ContainerLinks {
		v, err := url.Parse(u)
		if err != nil || !privateURL(u) || v.RawQuery != "" || v.Fragment != "" {
			return errors.New("private container links required")
		}
	}
	parents := map[string]string{}
	for _, node := range c.Topology {
		_, exists := parents[node.ID]
		if exists || node.Name == "" || node.ID == "" || node.MAC != "" && macID(node.MAC) == "" {
			return errors.New("invalid topology node")
		}
		parents[node.ID] = node.Parent
	}
	for id := range parents {
		for depth := 0; id != ""; depth++ {
			parent, ok := parents[id]
			if !ok || depth >= 12 {
				return errors.New("invalid topology path")
			}
			id = parent
		}
	}
	for _, t := range []Target{c.Gateway, c.AccessPoint} {
		if err := t.Validate(); err != nil {
			return err
		}
	}
	if c.Gateway.Address != "" && (c.Interfaces.WAN == "" || c.AccessPoint.Address != "" && (c.Gateway.Address == c.AccessPoint.Address || c.Gateway.IdentityFile == c.AccessPoint.IdentityFile)) {
		return errors.New("specify WAN and separate SSH identities")
	}
	for _, v := range []string{c.PlaylistURL, c.OpenClash.URL} {
		if v != "" && !privateURL(v) {
			return errors.New("private endpoints required")
		}
	}
	if c.PingTarget != "" {
		if _, err := netip.ParseAddr(c.PingTarget); err != nil {
			return errors.New("ping requires a fixed IP")
		}
	}
	return nil
}
