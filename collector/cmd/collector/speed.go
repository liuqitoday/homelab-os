package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab-os/collector/internal/observe"
)

// No target, duration or command comes from the browser. The LAN upload
// endpoint only counts bytes; it cannot store or forward a request body.
const (
	blockSize      = 2 << 20
	maxLANDownload = 64 << 20
	maxLANUpload   = 16 << 20
	maxSpeedRuns   = 200
	maxSpeedBytes  = 1 << 40

	maxOpenClashConfigBytes = 256 << 10
	maxOpenClashSecretBytes = 16 << 10
	proxySpeedTarget        = "当前代理链路"
)

var block = make([]byte, blockSize)

type speedTests struct {
	enabled             bool
	client              *http.Client
	openClashClient     *http.Client
	openClashURL        string
	openClashSecretFile string
	proxyClientFactory  func(*url.URL) *http.Client
	busy                sync.RWMutex
	lanBusy             chan struct{}
	histMu              sync.Mutex
	// Speed history is deliberately process-local: it contains only runs
	// initiated in this collector lifetime and is cleared on service restart.
	history  []speedHistoryItem
	histNext uint64
}

func (s *speedTests) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/speed", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"external": s.enabled})
	})
	mux.HandleFunc("GET /api/v1/speed/ping", s.manual(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	mux.HandleFunc("GET /api/v1/speed/download", s.manual(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.Header().Set("Content-Length", fmt.Sprint(blockSize))
		_, _ = w.Write(block)
	}))
	mux.HandleFunc("POST /api/v1/speed/upload", s.manual(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != blockSize {
			http.Error(w, "invalid block size", 400)
			return
		}
		n, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, blockSize))
		if err != nil || n != blockSize {
			http.Error(w, "incomplete upload", 400)
			return
		}
		writeJSON(w, map[string]int64{"bytes": n})
	}))
	mux.HandleFunc("POST /api/v1/speed/wan", s.manual(s.wan))
	mux.HandleFunc("GET /api/v1/lan-speed/ping", s.fullUIManual(s.lanPing))
	mux.HandleFunc("GET /api/v1/lan-speed/down", s.fullUIManual(s.lanDown))
	mux.HandleFunc("POST /api/v1/lan-speed/up", s.fullUIManual(s.lanUp))
	mux.HandleFunc("GET /api/v1/speedtest/stream", s.fullUIManual(s.speedStream))
	mux.HandleFunc("GET /api/v1/proxy-speedtest/stream", s.fullUIManual(s.proxySpeedStream))
	mux.HandleFunc("GET /api/v1/speed-history", s.speedHistory)
	mux.HandleFunc("POST /api/v1/speed-history", s.fullUIManual(s.addSpeedHistory))
	mux.HandleFunc("DELETE /api/v1/speed-history", s.fullUIManual(s.deleteSpeedHistory))
}

func (s *speedTests) manual(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Console-Speed") != "manual" || !fullUIManualRequest(r) {
			http.Error(w, "manual request required", 403)
			return
		}
		if !s.busy.TryLock() {
			http.Error(w, "busy", 429)
			return
		}
		defer s.busy.Unlock()
		c := http.NewResponseController(w)
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		_ = c.SetWriteDeadline(time.Now().Add(25 * time.Second))
		next(w, r)
	}
}

// The original console sends ordinary same-origin requests and EventSource
// connections. Newer browsers provide Sec-Fetch-Site; Origin and Referer are
// compatible fallbacks for same-origin clients that do not send it. CLI callers
// may explicitly mark a manual request with X-Console-Speed. Sec-Fetch-Site is
// authoritative because reverse proxies may rewrite Host before forwarding.
func fullUIManualRequest(r *http.Request) bool {
	site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if site == "same-origin" {
		return true
	}
	if site != "" {
		return false
	}
	manual := r.Header.Get("X-Console-Speed") == "manual"
	hasProvenance := false
	for _, header := range []string{"Origin", "Referer"} {
		raw := strings.TrimSpace(r.Header.Get(header))
		if raw == "" {
			continue
		}
		hasProvenance = true
		if !sameOriginURL(r, raw, header == "Origin") {
			return false
		}
	}
	return manual || hasProvenance
}

func sameOriginURL(r *http.Request, raw string, bareOrigin bool) bool {
	if r.Host == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if bareOrigin && (u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery) {
		return false
	}
	return true
}

func (s *speedTests) fullUIManual(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !fullUIManualRequest(r) {
			http.Error(w, "same-origin manual request required", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func noSpeedRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Reuse connections within the run. No redirects, cookies or ambient proxy.
func newSpeedTests(enabled bool, configs ...observe.Config) *speedTests {
	s := &speedTests{
		enabled: enabled,
		lanBusy: make(chan struct{}, 2),
		client: &http.Client{
			Transport:     &http.Transport{DisableCompression: true, MaxConnsPerHost: 1, IdleConnTimeout: 10 * time.Second},
			Timeout:       8 * time.Second,
			CheckRedirect: noSpeedRedirect,
		},
		openClashClient:    newOpenClashConfigClient(),
		proxyClientFactory: newProxySpeedClient,
	}
	if len(configs) > 0 {
		s.openClashURL = configs[0].OpenClash.URL
		s.openClashSecretFile = configs[0].OpenClash.SecretFile
	}
	return s
}

func (s *speedTests) transfer(ctx context.Context, stage string) bool {
	_, err := s.transferBytes(ctx, stage)
	return err == nil
}

// transferBytes returns bytes actually downloaded or uploaded. Upstream
// responses are deliberately not counted as throughput, and ping transfers
// are zero-byte probes.
func (s *speedTests) transferBytes(ctx context.Context, stage string) (int64, error) {
	return transferBytesWithClient(ctx, s.client, stage)
}

func transferBytesWithClient(ctx context.Context, client *http.Client, stage string) (int64, error) {
	if client == nil {
		return 0, errors.New("speed client unavailable")
	}
	method, url := http.MethodGet, "https://speed.cloudflare.com/__down?bytes=0"
	var body io.Reader
	var limit int64 = 4096
	if stage == "down" {
		url = fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", blockSize)
		limit = blockSize
	}
	if stage == "up" {
		method = http.MethodPost
		url = "https://speed.cloudflare.com/__up"
		body = bytes.NewReader(block)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Cache-Control", "no-store")
	if stage == "up" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return 0, fmt.Errorf("unexpected upstream status %d", res.StatusCode)
	}
	n, err := io.Copy(io.Discard, io.LimitReader(res.Body, limit+1))
	if err != nil {
		return 0, err
	}
	if n > limit || stage == "down" && n != blockSize {
		return 0, fmt.Errorf("incomplete upstream response")
	}
	switch stage {
	case "down":
		return n, nil
	case "up":
		return blockSize, nil
	default:
		return 0, nil
	}
}

func newOpenClashConfigClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			MaxConnsPerHost:   1,
			IdleConnTimeout:   10 * time.Second,
			DisableKeepAlives: false,
		},
		Timeout:       3 * time.Second,
		CheckRedirect: noSpeedRedirect,
	}
}

func newProxySpeedClient(proxyURL *url.URL) *http.Client {
	if proxyURL == nil {
		return nil
	}
	proxy := *proxyURL
	return &http.Client{
		Transport: &http.Transport{
			Proxy:              http.ProxyURL(&proxy),
			DisableCompression: true,
			MaxConnsPerHost:    1,
			MaxIdleConns:       1,
			IdleConnTimeout:    10 * time.Second,
		},
		Timeout:       8 * time.Second,
		CheckRedirect: noSpeedRedirect,
	}
}

type openClashConfig struct {
	MixedPort int  `json:"mixed-port"`
	AllowLAN  bool `json:"allow-lan"`
}

func parseOpenClashAPIBase(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.User != nil || u.Host == "" || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return nil, errors.New("invalid OpenClash endpoint")
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsPrivate() && !ip.IsLoopback() {
		return nil, errors.New("OpenClash endpoint must be private")
	}
	if rawPort := u.Port(); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid OpenClash port")
		}
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func readOpenClashSecret(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("invalid OpenClash secret path")
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm() != 0o600 || before.Size() > maxOpenClashSecretBytes {
		return "", errors.New("unsafe OpenClash secret file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("OpenClash secret unavailable")
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() ||
		after.Mode().Perm() != 0o600 || after.Size() > maxOpenClashSecretBytes {
		return "", errors.New("unsafe OpenClash secret file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxOpenClashSecretBytes+1))
	if err != nil || len(data) > maxOpenClashSecretBytes {
		return "", errors.New("OpenClash secret unavailable")
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" || strings.ContainsAny(secret, "\r\n") {
		return "", errors.New("invalid OpenClash secret")
	}
	return secret, nil
}

func fetchOpenClashConfig(ctx context.Context, client *http.Client, base *url.URL, secret string) (openClashConfig, error) {
	var configs openClashConfig
	if err := ctx.Err(); err != nil {
		return configs, err
	}
	if client == nil || base == nil {
		return configs, errors.New("OpenClash client unavailable")
	}
	endpoint := *base
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/configs"
	endpoint.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return configs, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	res, err := client.Do(req)
	if err != nil {
		return configs, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return configs, fmt.Errorf("OpenClash configs status %d", res.StatusCode)
	}
	if res.ContentLength > maxOpenClashConfigBytes {
		return configs, errors.New("OpenClash configs response too large")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxOpenClashConfigBytes+1))
	if err != nil || len(body) > maxOpenClashConfigBytes {
		return configs, errors.New("OpenClash configs response unavailable")
	}
	if err := json.Unmarshal(body, &configs); err != nil {
		return configs, errors.New("invalid OpenClash configs response")
	}
	if configs.MixedPort < 1 || configs.MixedPort > 65535 {
		return configs, errors.New("OpenClash mixed port unavailable")
	}
	return configs, nil
}

func deriveOpenClashProxyURL(apiBase *url.URL, configs openClashConfig) (*url.URL, error) {
	if apiBase == nil {
		return nil, errors.New("OpenClash endpoint unavailable")
	}
	if configs.MixedPort < 1 || configs.MixedPort > 65535 {
		return nil, errors.New("OpenClash mixed port unavailable")
	}
	ip, err := netip.ParseAddr(apiBase.Hostname())
	if err != nil || !ip.IsPrivate() && !ip.IsLoopback() {
		return nil, errors.New("OpenClash endpoint must be private")
	}
	if !ip.IsLoopback() && !configs.AllowLAN {
		return nil, errors.New("OpenClash mixed port is not available on the LAN")
	}
	return &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(apiBase.Hostname(), strconv.Itoa(configs.MixedPort)),
	}, nil
}

func (s *speedTests) resolveProxyEndpoint(ctx context.Context) (*url.URL, error) {
	base, err := parseOpenClashAPIBase(s.openClashURL)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	secret, err := readOpenClashSecret(s.openClashSecretFile)
	if err != nil {
		return nil, err
	}
	if s.openClashClient == nil {
		return nil, errors.New("OpenClash client unavailable")
	}
	configCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	defer s.openClashClient.CloseIdleConnections()
	configs, err := fetchOpenClashConfig(configCtx, s.openClashClient, base, secret)
	if err != nil {
		return nil, err
	}
	return deriveOpenClashProxyURL(base, configs)
}

func (s *speedTests) lanPing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.WriteHeader(http.StatusNoContent)
}

func (s *speedTests) acquireLAN() bool {
	if !s.busy.TryRLock() {
		return false
	}
	select {
	case s.lanBusy <- struct{}{}:
		return true
	default:
		s.busy.RUnlock()
		return false
	}
}

func (s *speedTests) releaseLAN() {
	<-s.lanBusy
	s.busy.RUnlock()
}

func (s *speedTests) lanDown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.acquireLAN() {
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	defer s.releaseLAN()

	downloadBytes := int64(32 << 20)
	if raw := strings.TrimSpace(r.URL.Query().Get("bytes")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			downloadBytes = parsed
		}
	}
	if downloadBytes > maxLANDownload {
		downloadBytes = maxLANDownload
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("Content-Length", strconv.FormatInt(downloadBytes, 10))
	for remaining := downloadBytes; remaining > 0; {
		if r.Context().Err() != nil {
			return
		}
		chunk := int64(len(block))
		if remaining < chunk {
			chunk = remaining
		}
		n, err := w.Write(block[:chunk])
		if err != nil || int64(n) != chunk {
			return
		}
		remaining -= chunk
	}
}

func (s *speedTests) lanUp(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > maxLANUpload {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if !s.acquireLAN() {
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	defer s.releaseLAN()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(15 * time.Second))
	if r.Context().Err() != nil {
		return
	}
	start := time.Now()
	reader := http.MaxBytesReader(w, r.Body, maxLANUpload+1)
	n, err := io.Copy(io.Discard, reader)
	if err != nil {
		var maxErr *http.MaxBytesError
		if n > maxLANUpload || errors.As(err, &maxErr) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "upload stream interrupted", http.StatusBadRequest)
		return
	}
	if n > maxLANUpload {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	seconds := time.Since(start).Seconds()
	mbps := 0.0
	if seconds > 0 {
		mbps = float64(n) * 8 / 1_000_000 / seconds
	}
	writeJSON(w, map[string]any{
		"ok":      true,
		"bytes":   n,
		"seconds": math.Round(seconds*1000) / 1000,
		"mbps":    math.Round(mbps*10) / 10,
	})
}

type speedSample struct {
	Ms   int64   `json:"ms"`
	Mbps float64 `json:"mbps"`
}

type speedHistoryItem struct {
	DownSamples []speedSample `json:"downSamples,omitempty"`
	UpSamples   []speedSample `json:"upSamples,omitempty"`
	ID          string        `json:"id"`
	Type        string        `json:"type"`
	Timestamp   string        `json:"timestamp"`
	TsMs        int64         `json:"tsMs,omitempty"`
	DownMbps    float64       `json:"downMbps"`
	UpMbps      *float64      `json:"upMbps"`
	DownBytes   int64         `json:"downBytes,omitempty"`
	UpBytes     int64         `json:"upBytes,omitempty"`
	LatencyMs   float64       `json:"latencyMs"`
	JitterMs    float64       `json:"jitterMs"`
	Target      string        `json:"target"`
	Room        string        `json:"room,omitempty"`
	PointX      float64       `json:"pointX,omitempty"`
	PointY      float64       `json:"pointY,omitempty"`
	Device      string        `json:"device,omitempty"`
	Note        string        `json:"note,omitempty"`
	Source      string        `json:"source,omitempty"`
}

func finiteMetric(v float64, max float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= max
}

func validSpeedSamples(samples []speedSample) bool {
	if len(samples) > 180 {
		return false
	}
	for i, sample := range samples {
		if sample.Ms < 0 || sample.Ms > 180_000 || !finiteMetric(sample.Mbps, 100_000) ||
			i > 0 && sample.Ms <= samples[i-1].Ms {
			return false
		}
	}
	return true
}

func validSpeedHistory(item speedHistoryItem) bool {
	if item.Type != "lan" && item.Type != "wan" && item.Type != "proxy" {
		return false
	}
	if !finiteMetric(item.DownMbps, 100_000) ||
		!finiteMetric(item.LatencyMs, 60_000) ||
		!finiteMetric(item.JitterMs, 60_000) ||
		item.DownBytes < 0 || item.DownBytes > maxSpeedBytes ||
		item.UpBytes < 0 || item.UpBytes > maxSpeedBytes ||
		!validSpeedSamples(item.DownSamples) ||
		!validSpeedSamples(item.UpSamples) ||
		item.UpMbps != nil && !finiteMetric(*item.UpMbps, 100_000) {
		return false
	}
	return true
}

func clippedText(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

func sanitizeSpeedHistory(item speedHistoryItem) speedHistoryItem {
	item.Target = clippedText(item.Target, 200)
	item.Room = clippedText(item.Room, 60)
	item.Device = clippedText(item.Device, 60)
	item.Note = clippedText(item.Note, 200)
	item.Source = clippedText(item.Source, 60)
	if item.PointX < 0 || item.PointX > 12_000 {
		item.PointX = 0
	}
	if item.PointY < 0 || item.PointY > 15_000 {
		item.PointY = 0
	}
	return item
}

func (s *speedTests) appendHistory(item speedHistoryItem) ([]speedHistoryItem, error) {
	if !validSpeedHistory(item) {
		return nil, fmt.Errorf("invalid speed history")
	}
	s.histMu.Lock()
	defer s.histMu.Unlock()
	now := time.Now()
	s.histNext++
	item = sanitizeSpeedHistory(item)
	item.ID = fmt.Sprintf("sp-%d-%x", now.UnixMilli(), s.histNext)
	item.Timestamp = now.In(time.FixedZone("CST", 8*60*60)).Format("2006-01-02 15:04:05")
	item.TsMs = now.UnixMilli()
	s.history = append([]speedHistoryItem{item}, s.history...)
	if len(s.history) > maxSpeedRuns {
		s.history = s.history[:maxSpeedRuns]
	}
	return append([]speedHistoryItem(nil), s.history...), nil
}

func (s *speedTests) historySnapshot() []speedHistoryItem {
	s.histMu.Lock()
	defer s.histMu.Unlock()
	return append([]speedHistoryItem{}, s.history...)
}

func (s *speedTests) speedHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"ok": true, "ephemeral": true, "items": s.historySnapshot()})
}

func (s *speedTests) addSpeedHistory(w http.ResponseWriter, r *http.Request) {
	var item speedHistoryItem
	reader := http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	writeDecodeError := func(err error) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad json", http.StatusBadRequest)
	}
	if err := decoder.Decode(&item); err != nil {
		writeDecodeError(err)
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeDecodeError(err)
		return
	}
	if !validSpeedHistory(item) {
		http.Error(w, "invalid metrics", http.StatusBadRequest)
		return
	}
	items, err := s.appendHistory(item)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "ephemeral": true, "items": items})
}

func (s *speedTests) deleteSpeedHistory(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	clearAll := r.URL.Query().Get("all") == "1"
	if id == "" && !clearAll {
		http.Error(w, "specify id or all=1", http.StatusBadRequest)
		return
	}
	s.histMu.Lock()
	if clearAll {
		s.history = []speedHistoryItem{}
	} else {
		filtered := make([]speedHistoryItem, 0, len(s.history))
		for _, item := range s.history {
			if item.ID != id {
				filtered = append(filtered, item)
			}
		}
		s.history = filtered
	}
	items := append([]speedHistoryItem{}, s.history...)
	s.histMu.Unlock()
	writeJSON(w, map[string]any{"ok": true, "ephemeral": true, "items": items})
}

type speedStreamProfile struct {
	initialMessage string
	failureMessage string
	historyType    string
	historyTarget  string
	historySource  string
	proxyDone      bool
	prepare        func(context.Context) (*http.Client, func(), error)
}

func (s *speedTests) speedStream(w http.ResponseWriter, r *http.Request) {
	s.runSpeedStream(w, r, speedStreamProfile{
		initialMessage: "探测延迟…",
		failureMessage: "外网测速未完成，请稍后重试",
		historyType:    "wan",
		historyTarget:  "speed.cloudflare.com",
		historySource:  "collector-speedtest",
		prepare: func(context.Context) (*http.Client, func(), error) {
			if s.client == nil {
				return nil, nil, errors.New("speed client unavailable")
			}
			return s.client, s.client.CloseIdleConnections, nil
		},
	})
}

func (s *speedTests) proxySpeedStream(w http.ResponseWriter, r *http.Request) {
	s.runSpeedStream(w, r, speedStreamProfile{
		initialMessage: "探测当前代理链路…",
		failureMessage: "当前代理链路不可用，测速未完成",
		historyType:    "proxy",
		historyTarget:  proxySpeedTarget,
		historySource:  "cloudflare-proxy",
		proxyDone:      true,
		prepare: func(ctx context.Context) (*http.Client, func(), error) {
			proxyURL, err := s.resolveProxyEndpoint(ctx)
			if err != nil {
				return nil, nil, err
			}
			if s.proxyClientFactory == nil {
				return nil, nil, errors.New("proxy speed client unavailable")
			}
			client := s.proxyClientFactory(proxyURL)
			if client == nil {
				return nil, nil, errors.New("proxy speed client unavailable")
			}
			return client, client.CloseIdleConnections, nil
		},
	})
}

type intervalSpeed struct {
	seconds float64
	mbps    float64
}

// Keep the middle 60 percent by duration, including partial boundary
// intervals. Sort a separate set of intervals, preserving chart order.
func trimmedDownload(intervals []intervalSpeed) float64 {
	sort.Slice(intervals, func(i, j int) bool { return intervals[i].mbps < intervals[j].mbps })
	var total, elapsed, weighted float64
	for _, v := range intervals {
		total += v.seconds
	}
	for _, v := range intervals {
		end := elapsed + v.seconds
		seconds := min(end, total*0.9) - max(elapsed, total*0.3)
		if seconds > 0 {
			weighted += seconds * v.mbps
		}
		elapsed = end
	}
	return weighted / (total * 0.6)
}

func (s *speedTests) runSpeedStream(w http.ResponseWriter, r *http.Request, profile speedStreamProfile) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.enabled {
		http.Error(w, "disabled", http.StatusForbidden)
		return
	}
	if !s.busy.TryLock() {
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	defer s.busy.Unlock()
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	emit := func(payload map[string]any) bool {
		body, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	initial := map[string]any{"phase": "ping", "message": profile.initialMessage}
	if profile.proxyDone {
		initial["node"] = proxySpeedTarget
	}
	if !emit(initial) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	fail := func() {
		if r.Context().Err() == nil {
			payload := map[string]any{"phase": "error", "error": profile.failureMessage}
			if profile.proxyDone {
				payload["node"] = proxySpeedTarget
			}
			emit(payload)
		}
	}
	client, cleanup, err := profile.prepare(ctx)
	if err != nil || client == nil {
		fail()
		return
	}
	if cleanup != nil {
		defer cleanup()
	}

	// Verify the socket after the first zero-byte request. Refuse a new
	// tunnel during the transfer, which may use a different policy/exit.
	controlCtx := ctx
	var local netip.AddrPort
	var tunnel net.Conn
	var socketMu sync.Mutex
	if profile.proxyDone {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			socketMu.Lock()
			defer socketMu.Unlock()
			if tunnel != nil && tunnel != info.Conn {
				cancel()
				return
			}
			tunnel = info.Conn
			local, _ = netip.ParseAddrPort(info.Conn.LocalAddr().String())
		}})
	}
	// Two zero-byte probes establish latency and provide a real jitter sample.
	const pingCount = 2
	var pings []float64
	for i := 0; i < pingCount; i++ {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		if _, err := transferBytesWithClient(ctx, client, "ping"); err != nil {
			fail()
			return
		}
		pings = append(pings, float64(time.Since(start))/float64(time.Millisecond))
		if profile.proxyDone && i == 0 {
			socketMu.Lock()
			addr := local
			socketMu.Unlock()
			key, err := readOpenClashSecret(s.openClashSecretFile)
			if err != nil {
				fail()
				return
			}
			profile.historyTarget = observe.SpeedEgress(controlCtx, s.openClashClient, s.openClashURL, key, addr)
			if profile.historyTarget == "" {
				fail()
				return
			}
		}
	}
	latency := (pings[0] + pings[1]) / pingCount
	jitter := math.Abs(pings[1] - pings[0])
	latencyValue := math.Round(latency*10) / 10
	latencyOK := latencyValue > 0
	if profile.proxyDone {
		if !emit(map[string]any{
			"phase": "ping_done", "latencyMs": latencyValue, "latencyOk": latencyOK,
			"node": profile.historyTarget, "resolvedNode": profile.historyTarget,
		}) {
			return
		}
	} else {
		if !emit(map[string]any{"phase": "ping", "ms": latencyValue, "message": "开始吞吐测速…"}) {
			return
		}
	}

	type stageResult struct {
		samples []speedSample
		bytes   int64
		mbps    float64
	}
	runStage := func(stage string) (stageResult, bool) {
		start := time.Now()
		var out stageResult
		var intervals []intervalSpeed
		lastMS := int64(0)
		for i := 0; i < 16; i++ {
			if ctx.Err() != nil {
				return out, false
			}
			before := time.Now()
			n, err := transferBytesWithClient(ctx, client, stage)
			seconds := time.Since(before).Seconds()
			if err != nil || ctx.Err() != nil || seconds <= 0 {
				return out, false
			}
			if profile.proxyDone && stage == "down" {
				intervals = append(intervals, intervalSpeed{seconds, float64(n) * 8 / 1e6 / seconds})
			}
			out.bytes += n
			elapsedDuration := time.Since(start)
			elapsed := elapsedDuration.Seconds()
			if elapsed <= 0 {
				elapsed = 1e-9
			}
			// Report cumulative average, never a single request as the result.
			out.mbps = float64(out.bytes) * 8 / 1_000_000 / elapsed
			elapsedMS := elapsedDuration.Milliseconds()
			if elapsedMS <= lastMS {
				elapsedMS = lastMS + 1
			}
			lastMS = elapsedMS
			sample := speedSample{
				Ms:   elapsedMS,
				Mbps: math.Round(out.mbps*100) / 100,
			}
			out.samples = append(out.samples, sample)
			if !emit(map[string]any{"phase": stage, "ms": sample.Ms, "mbps": sample.Mbps}) {
				return out, false
			}
			if elapsed >= 4 {
				break
			}
		}
		if len(intervals) > 0 {
			out.mbps = trimmedDownload(intervals)
		}
		return out, out.bytes > 0
	}
	down, ok := runStage("down")
	if !ok {
		fail()
		return
	}
	up, ok := runStage("up")
	if !ok {
		fail()
		return
	}
	if r.Context().Err() != nil {
		return
	}
	upValue := math.Round(up.mbps*100) / 100
	downValue := math.Round(down.mbps*100) / 100
	jitterValue := math.Round(jitter*10) / 10
	result := map[string]any{
		"downMbps":  downValue,
		"upMbps":    upValue,
		"latencyMs": latencyValue,
		"jitterMs":  jitterValue,
	}
	historySaved := false
	if _, err := s.appendHistory(speedHistoryItem{
		Type:        profile.historyType,
		DownMbps:    downValue,
		UpMbps:      &upValue,
		DownBytes:   down.bytes,
		UpBytes:     up.bytes,
		LatencyMs:   latencyValue,
		JitterMs:    jitterValue,
		Target:      profile.historyTarget,
		Source:      profile.historySource,
		DownSamples: down.samples,
		UpSamples:   up.samples,
	}); err == nil {
		historySaved = true
	}
	done := map[string]any{"phase": "done", "result": result, "historySaved": historySaved}
	if profile.proxyDone {
		done["ok"] = true
		done["latencyOk"] = latencyOK
		done["throughputOk"] = true
		done["downloadOk"] = true
		done["uploadOk"] = true
		done["upOk"] = true
		done["routed"] = true
		done["node"] = profile.historyTarget
		done["resolvedNode"] = profile.historyTarget
		done["latencyMs"] = latencyValue
		done["downMbps"] = downValue
		done["upMbps"] = upValue
		done["bytes"] = down.bytes + up.bytes
		done["downBytes"] = down.bytes
		done["upBytes"] = up.bytes
		done["source"] = "cloudflare"
	}
	emit(done)
}

func (s *speedTests) wan(w http.ResponseWriter, r *http.Request) {
	if !s.enabled {
		http.Error(w, "disabled", 403)
		return
	}
	if r.ContentLength != 0 {
		http.Error(w, "no body expected", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	defer s.client.CloseIdleConnections()
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	emit := func(stage string, ms float64, n int) bool {
		return encoder.Encode(map[string]any{"stage": stage, "ms": ms, "bytes": n}) == nil && http.NewResponseController(w).Flush() == nil
	}
	for _, stage := range []string{"ping", "down", "up"} {
		start := time.Now()
		for i := 1; i <= 16; i++ {
			if ctx.Err() != nil || !s.transfer(ctx, stage) {
				emit("failed", 0, 0)
				return
			}
			elapsed := time.Since(start)
			n := i * blockSize
			if stage == "ping" {
				n = 0
			}
			if !emit(stage, float64(elapsed)/float64(time.Millisecond), n) {
				return
			}
			if stage == "ping" || elapsed >= 4*time.Second {
				break
			}
		}
	}
	emit("done", 0, 0)
}
