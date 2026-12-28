package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homelab-os/collector/internal/observe"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestManualSpeedOnly(t *testing.T) {
	s := newSpeedTests(false)
	mux := http.NewServeMux()
	s.register(mux)
	for _, tc := range []struct {
		path, method, header, origin string
		size, status                 int
	}{
		{"wan", "GET", "manual", "", 0, 405}, {"wan", "POST", "manual", "", 0, 403},
		{"download", "GET", "", "", 0, 403}, {"download", "GET", "manual", "cross-site", 0, 403},
		{"upload", "POST", "manual", "same-origin", 32, 400}, {"upload", "POST", "manual", "same-origin", blockSize, 200},
		{"download", "GET", "manual", "same-origin", 0, 200},
	} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, "/api/v1/speed/"+tc.path, bytes.NewReader(block[:tc.size]))
		req.Header.Set("X-Console-Speed", tc.header)
		req.Header.Set("Sec-Fetch-Site", tc.origin)
		mux.ServeHTTP(rr, req)
		if rr.Code != tc.status || tc.path == "download" && tc.status == 200 && rr.Body.Len() != blockSize {
			t.Errorf("%+v got %d size %d", tc, rr.Code, rr.Body.Len())
		}
	}
}

func TestExternalCancelAndBusy(t *testing.T) {
	s := newSpeedTests(true)
	mux := http.NewServeMux()
	s.register(mux)
	started := make(chan struct{})
	done := make(chan struct{})
	s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	req := httptest.NewRequest("POST", "/api/v1/speed/wan", nil)
	req.Header.Set("X-Console-Speed", "manual")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { defer close(done); mux.ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx)) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("never started")
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != 429 {
		t.Fatalf("busy status %d", rr.Code)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not cancel")
	}
}

func TestExternalSpeedBoundedAndIsolated(t *testing.T) {
	for _, short := range []bool{true, false} {
		s := newSpeedTests(true)
		calls := 0
		s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Host != "speed.cloudflare.com" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
				t.Fatal("unexpected target or headers")
			}
			var body []byte
			if req.Method == "POST" {
				n, e := io.Copy(io.Discard, req.Body)
				if n != blockSize || e != nil {
					t.Fatal("bad payload")
				}
			} else if calls != 1 && !short {
				body = block
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
		})
		req := httptest.NewRequest("POST", "/api/v1/speed/wan?url=ignored", nil)
		req.Header.Set("Cookie", "example")
		rr := httptest.NewRecorder()
		s.wan(rr, req)
		if short && (calls != 2 || !strings.Contains(rr.Body.String(), "failed")) || !short && (calls != 33 || !strings.Contains(rr.Body.String(), "done")) {
			t.Fatalf("bad result: %d requests %s", calls, rr.Body.String())
		}
	}
}

func TestFullUISpeedGuardsAndLANLimits(t *testing.T) {
	s := newSpeedTests(false)
	mux := http.NewServeMux()
	s.register(mux)

	for _, tc := range []struct {
		name, method, path, site, origin string
		status                           int
	}{
		{"missing provenance", "GET", "/api/v1/lan-speed/ping", "", "", 403},
		{"cross site", "GET", "/api/v1/lan-speed/ping", "cross-site", "", 403},
		{"same site is insufficient", "GET", "/api/v1/lan-speed/ping", "same-site", "", 403},
		{"same origin fetch metadata", "GET", "/api/v1/lan-speed/ping", "same-origin", "", 204},
		{"same origin header fallback", "GET", "/api/v1/lan-speed/ping", "", "http://example.com", 204},
		{"proxied https origin fallback", "GET", "/api/v1/lan-speed/ping", "", "https://example.com", 204},
		{"origin with path rejected", "GET", "/api/v1/lan-speed/ping", "", "http://example.com/console", 403},
		{"non-http scheme rejected", "GET", "/api/v1/lan-speed/ping", "", "ftp://example.com", 403},
		{"userinfo rejected", "GET", "/api/v1/lan-speed/ping", "", "http://user@example.com", 403},
		{"post ping rejected", "POST", "/api/v1/lan-speed/ping", "same-origin", "", 405},
		{"head download rejected", "HEAD", "/api/v1/lan-speed/down", "same-origin", "", 405},
		{"head stream rejected", "HEAD", "/api/v1/speedtest/stream", "same-origin", "", 405},
		{"disabled external stream", "GET", "/api/v1/speedtest/stream", "same-origin", "", 403},
		{"history put rejected", "PUT", "/api/v1/speed-history", "same-origin", "", 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Host = "example.com"
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("Origin", tc.origin)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("got %d, want %d (%s)", rr.Code, tc.status, rr.Body.String())
			}
		})
	}

	for _, tc := range []struct {
		name, site, origin, referer, manual string
		status                              int
	}{
		{"manual header alone", "", "", "", "manual", 204},
		{"manual header with matching origin", "", "http://example.com", "", "manual", 204},
		{"manual header cannot override cross-origin header", "", "http://evil.example", "", "manual", 403},
		{"referer path fallback", "", "", "http://example.com/console/speed", "", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/api/v1/lan-speed/ping", nil)
			req.Host = "example.com"
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Referer", tc.referer)
			req.Header.Set("X-Console-Speed", tc.manual)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("got %d, want %d (%s)", rr.Code, tc.status, rr.Body.String())
			}
		})
	}

	req := httptest.NewRequest("GET", "/api/v1/lan-speed/down?bytes=4096", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.Len() != 4096 ||
		rr.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("small download: code=%d size=%d headers=%v", rr.Code, rr.Body.Len(), rr.Header())
	}

	req = httptest.NewRequest("POST", "/api/v1/lan-speed/up", bytes.NewReader(make([]byte, 4096)))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	var uploaded struct {
		OK    bool  `json:"ok"`
		Bytes int64 `json:"bytes"`
	}
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &uploaded) != nil ||
		!uploaded.OK || uploaded.Bytes != 4096 {
		t.Fatalf("upload: code=%d body=%s", rr.Code, rr.Body.String())
	}

	req = httptest.NewRequest("POST", "/api/v1/lan-speed/up", strings.NewReader("x"))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.ContentLength = maxLANUpload + 1
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("declared oversized upload: code=%d", rr.Code)
	}

	req = httptest.NewRequest("POST", "/api/v1/lan-speed/up", io.LimitReader(zeroReader{}, maxLANUpload+1))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("streamed oversized upload: code=%d", rr.Code)
	}

	req = httptest.NewRequest("POST", "/api/v1/lan-speed/up", io.LimitReader(zeroReader{}, maxLANUpload))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	uploaded.Bytes = 0
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &uploaded) != nil || uploaded.Bytes != maxLANUpload {
		t.Fatalf("max upload: code=%d body=%s", rr.Code, rr.Body.String())
	}

	s.lanBusy <- struct{}{}
	s.lanBusy <- struct{}{}
	req = httptest.NewRequest("GET", "/api/v1/lan-speed/down?bytes=1", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	<-s.lanBusy
	<-s.lanBusy
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("busy LAN download: code=%d", rr.Code)
	}
}

func TestLANDownloadCapsSizeAndStopsOnCancel(t *testing.T) {
	s := newSpeedTests(false)
	mux := http.NewServeMux()
	s.register(mux)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &cancelAfterWrite{cancel: cancel, header: make(http.Header)}
	req := httptest.NewRequest("GET", "/api/v1/lan-speed/down?bytes=999999999", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	mux.ServeHTTP(writer, req.WithContext(ctx))
	if writer.writes != 1 {
		t.Fatalf("download kept writing after cancellation: %d writes", writer.writes)
	}
	if writer.header.Get("Content-Length") != fmt.Sprint(maxLANDownload) {
		t.Fatalf("download was not capped: %q", writer.header.Get("Content-Length"))
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

type cancelAfterWrite struct {
	header  http.Header
	cancel  context.CancelFunc
	writes  int
	status  int
	cancelW sync.Once
}

func (w *cancelAfterWrite) Header() http.Header { return w.header }

func (w *cancelAfterWrite) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *cancelAfterWrite) Write(p []byte) (int, error) {
	w.writes++
	w.cancelW.Do(w.cancel)
	return len(p), nil
}

type sseEvent struct {
	Phase        string  `json:"phase"`
	Ms           float64 `json:"ms"`
	Mbps         float64 `json:"mbps"`
	Error        string  `json:"error"`
	HistorySaved bool    `json:"historySaved"`
	Node         string  `json:"node"`
	ResolvedNode string  `json:"resolvedNode"`
	OK           bool    `json:"ok"`
	LatencyOK    bool    `json:"latencyOk"`
	ThroughputOK bool    `json:"throughputOk"`
	DownloadOK   bool    `json:"downloadOk"`
	UploadOK     bool    `json:"uploadOk"`
	UpOK         bool    `json:"upOk"`
	Routed       bool    `json:"routed"`
	DownMbps     float64 `json:"downMbps"`
	UpMbps       float64 `json:"upMbps"`
	LatencyMs    float64 `json:"latencyMs"`
	Bytes        int64   `json:"bytes"`
	DownBytes    int64   `json:"downBytes"`
	UpBytes      int64   `json:"upBytes"`
	Result       struct {
		DownMbps  float64 `json:"downMbps"`
		UpMbps    float64 `json:"upMbps"`
		LatencyMs float64 `json:"latencyMs"`
		JitterMs  float64 `json:"jitterMs"`
	} `json:"result"`
}

func parseSSE(body string) ([]sseEvent, error) {
	var events []sseEvent
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		if !strings.HasPrefix(block, "data: ") {
			return nil, fmt.Errorf("malformed SSE block")
		}
		var event sseEvent
		if err := json.Unmarshal([]byte(strings.TrimPrefix(block, "data: ")), &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func TestFullUIWANStreamUsesCumulativeRealTransfers(t *testing.T) {
	s := newSpeedTests(true)
	mux := http.NewServeMux()
	s.register(mux)
	calls := 0
	downCalls := 0
	upCalls := 0
	s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "speed.cloudflare.com" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			return nil, fmt.Errorf("unexpected external request")
		}
		var body []byte
		if req.Method == http.MethodPost {
			upCalls++
			n, err := io.Copy(io.Discard, req.Body)
			if err != nil || n != blockSize {
				return nil, fmt.Errorf("bad upload size %d: %v", n, err)
			}
			// Slow late transfers make a per-request peak diverge sharply from
			// the truthful cumulative average.
			if upCalls <= 8 {
				time.Sleep(time.Millisecond)
			} else {
				time.Sleep(12 * time.Millisecond)
			}
		} else if req.URL.Query().Get("bytes") != "0" {
			downCalls++
			if downCalls <= 8 {
				time.Sleep(time.Millisecond)
			} else {
				time.Sleep(12 * time.Millisecond)
			}
			body = block
		} else {
			time.Sleep(time.Millisecond)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})

	req := httptest.NewRequest("GET", "/api/v1/speedtest/stream?ignored=1", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream response: code=%d headers=%v body=%s", rr.Code, rr.Header(), rr.Body.String())
	}
	events, err := parseSSE(rr.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	var done *sseEvent
	lastMS := map[string]float64{}
	count := map[string]int{}
	checked := map[string]int{}
	lastMbps := map[string]float64{}
	for i := range events {
		event := &events[i]
		if event.Phase == "down" || event.Phase == "up" {
			count[event.Phase]++
			if event.Ms <= lastMS[event.Phase] || event.Mbps <= 0 {
				t.Fatalf("non-monotonic %s sample %+v after %v", event.Phase, *event, lastMS[event.Phase])
			}
			lastMS[event.Phase] = event.Ms
			lastMbps[event.Phase] = event.Mbps
			if event.Ms >= 25 {
				expected := float64(count[event.Phase]*blockSize) * 8 / float64(event.Ms*1000)
				if math.Abs(event.Mbps-expected) > expected*0.1 {
					t.Fatalf("%s sample %d did not report cumulative bytes/time: got %.2f want %.2f",
						event.Phase, count[event.Phase], event.Mbps, expected)
				}
				checked[event.Phase]++
			}
		}
		if event.Phase == "done" {
			done = event
		}
		if event.Phase == "error" {
			t.Fatalf("unexpected stream error: %s", event.Error)
		}
	}
	if done == nil || !done.HistorySaved || done.Result.DownMbps <= 0 || done.Result.UpMbps <= 0 ||
		done.Result.LatencyMs <= 0 || done.Result.JitterMs < 0 {
		t.Fatalf("missing final result: %+v", done)
	}
	if calls != 34 || count["down"] != 16 || count["up"] != 16 {
		t.Fatalf("calls=%d down=%d up=%d", calls, count["down"], count["up"])
	}
	if checked["down"] == 0 || checked["up"] == 0 {
		t.Fatalf("cumulative averages were not exercised: %v", checked)
	}
	if done.Result.DownMbps != lastMbps["down"] || done.Result.UpMbps != lastMbps["up"] {
		t.Fatalf("final result was not the cumulative average: result=%+v last=%v", done.Result, lastMbps)
	}
	if events[len(events)-1].Phase != "done" {
		t.Fatalf("done was not final event: %+v", events[len(events)-1])
	}

	history := s.historySnapshot()
	if len(history) != 1 {
		t.Fatalf("history=%d", len(history))
	}
	item := history[0]
	if item.Type != "wan" || item.DownBytes != 16*blockSize || item.UpBytes != 16*blockSize ||
		item.DownMbps != done.Result.DownMbps || item.UpMbps == nil || *item.UpMbps != done.Result.UpMbps {
		t.Fatalf("bad saved history: %+v", item)
	}
	if len(item.DownSamples) != 16 || len(item.UpSamples) != 16 {
		t.Fatalf("history samples down=%d up=%d", len(item.DownSamples), len(item.UpSamples))
	}
}

func TestFullUIWANStreamErrorFrame(t *testing.T) {
	s := newSpeedTests(true)
	mux := http.NewServeMux()
	s.register(mux)
	s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("upstream unavailable")
	})
	req := httptest.NewRequest("GET", "/api/v1/speedtest/stream", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	events, err := parseSSE(rr.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusOK || len(events) != 2 || events[0].Phase != "ping" ||
		events[1].Phase != "error" || events[1].Error == "" {
		t.Fatalf("unexpected error stream: code=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(s.historySnapshot()) != 0 {
		t.Fatal("failed run wrote speed history")
	}
}

func TestWANStreamCancellationAndBusy(t *testing.T) {
	s := newSpeedTests(true)
	mux := http.NewServeMux()
	s.register(mux)
	started := make(chan struct{})
	var startOnce sync.Once
	s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		startOnce.Do(func() { close(started) })
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/api/v1/speedtest/stream", nil).WithContext(ctx)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	done := make(chan struct{})
	streamRR := httptest.NewRecorder()
	go func() {
		defer close(done)
		mux.ServeHTTP(streamRR, req)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stream never started")
	}
	busy := httptest.NewRequest("GET", "/api/v1/speedtest/stream", nil)
	busy.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, busy)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("busy stream: code=%d", rr.Code)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream did not stop after cancellation")
	}
	if body := streamRR.Body.String(); strings.Contains(body, `"phase":"done"`) || strings.Contains(body, `"phase":"error"`) {
		t.Fatalf("canceled stream emitted a terminal frame: %s", body)
	}
}

func TestSpeedHistoryValidationCrudAndLimit(t *testing.T) {
	s := newSpeedTests(false)
	mux := http.NewServeMux()
	s.register(mux)
	post := func(body string, sameOrigin bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/speed-history", strings.NewReader(body))
		if sameOrigin {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	req := httptest.NewRequest("GET", "/api/v1/speed-history", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	var initial struct {
		OK        bool               `json:"ok"`
		Ephemeral bool               `json:"ephemeral"`
		Items     []speedHistoryItem `json:"items"`
	}
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &initial) != nil ||
		!initial.OK || !initial.Ephemeral || len(initial.Items) != 0 {
		t.Fatalf("fresh history must be empty and ephemeral: code=%d body=%s", rr.Code, rr.Body.String())
	}

	rr = post(`{"id":"client-id","timestamp":"client-time","tsMs":1,"type":"lan","downMbps":824.5,"upMbps":731.2,"downBytes":67108864,"upBytes":2097152,"latencyMs":1.8,"jitterMs":0.3,"target":"内网直连","source":"browser-lan","downSamples":[{"ms":200,"mbps":810},{"ms":400,"mbps":824.5}],"upSamples":[{"ms":200,"mbps":720},{"ms":400,"mbps":731.2}]}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("create history: code=%d body=%s", rr.Code, rr.Body.String())
	}
	var created struct {
		OK        bool               `json:"ok"`
		Ephemeral bool               `json:"ephemeral"`
		Items     []speedHistoryItem `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil || !created.OK || !created.Ephemeral || len(created.Items) != 1 {
		t.Fatalf("decode create: err=%v payload=%+v", err, created)
	}
	first := created.Items[0]
	if first.ID == "" || first.ID == "client-id" || first.Timestamp == "" || first.Timestamp == "client-time" ||
		first.TsMs <= 1 || first.DownMbps != 824.5 || first.Source != "browser-lan" {
		t.Fatalf("server did not stamp created item: %+v", first)
	}

	rr = post(`{"type":"lan","downMbps":500,"upMbps":null,"latencyMs":2,"jitterMs":0,"target":"内网"}`, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("second history: code=%d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil || len(created.Items) != 2 {
		t.Fatalf("second create payload=%s err=%v", rr.Body.String(), err)
	}

	for _, bad := range []string{
		`{bad`,
		`{"type":"bad","downMbps":1}`,
		`{"type":"lan","downMbps":-1}`,
		`{"type":"lan","downMbps":1,"upMbps":-1}`,
		`{"type":"lan","downMbps":1,"latencyMs":-1}`,
		`{"type":"lan","downMbps":1,"downSamples":[{"ms":10,"mbps":1},{"ms":10,"mbps":2}]}`,
		`{"type":"lan","downMbps":1,"unknown":true}`,
		`{"type":"lan","downMbps":1}{"type":"lan","downMbps":2}`,
	} {
		if rr := post(bad, true); rr.Code != http.StatusBadRequest {
			t.Fatalf("invalid payload %s: code=%d body=%s", bad, rr.Code, rr.Body.String())
		}
	}
	if rr := post(strings.Repeat(" ", (64<<10)+1), true); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized history payload: code=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := post(`{"type":"lan","downMbps":1}`, false); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin create: code=%d", rr.Code)
	}

	req = httptest.NewRequest("DELETE", "/api/v1/speed-history?id="+first.ID, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), first.ID) {
		t.Fatalf("delete by id: code=%d body=%s", rr.Code, rr.Body.String())
	}

	req = httptest.NewRequest("DELETE", "/api/v1/speed-history", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete without selector: code=%d", rr.Code)
	}
	req = httptest.NewRequest("DELETE", "/api/v1/speed-history?all=1", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cross-origin delete: code=%d", rr.Code)
	}
	req = httptest.NewRequest("DELETE", "/api/v1/speed-history?all=1", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || len(s.historySnapshot()) != 0 {
		t.Fatalf("clear history: code=%d body=%s", rr.Code, rr.Body.String())
	}

	for i := 0; i < maxSpeedRuns+5; i++ {
		item := speedHistoryItem{Type: "lan", DownMbps: float64(i), Target: "synthetic"}
		if _, err := s.appendHistory(item); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	items := s.historySnapshot()
	if len(items) != maxSpeedRuns || items[0].DownMbps != float64(maxSpeedRuns+4) {
		t.Fatalf("history cap/order: len=%d first=%v", len(items), items[0].DownMbps)
	}
	req = httptest.NewRequest("GET", "/api/v1/speed-history", nil)
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"items":[`) {
		t.Fatalf("get history: code=%d", rr.Code)
	}
}

func TestProxySpeedClientConstruction(t *testing.T) {
	proxyURL, err := url.Parse("http://127.0.0.1:17890")
	if err != nil {
		t.Fatal(err)
	}
	client := newProxySpeedClient(proxyURL)
	if client == nil {
		t.Fatal("proxy speed client was nil")
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type %T", client.Transport)
	}
	req, err := http.NewRequest(http.MethodGet, "https://speed.cloudflare.com/__down?bytes=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	gotProxy, err := transport.Proxy(req)
	if err != nil || gotProxy == nil || gotProxy.String() != proxyURL.String() {
		t.Fatalf("proxy=%v err=%v, want %s", gotProxy, err, proxyURL)
	}
	if !transport.DisableCompression || transport.MaxConnsPerHost != 1 || client.Timeout != 8*time.Second {
		t.Fatalf("unexpected proxy client settings: %+v timeout=%s", transport, client.Timeout)
	}
	if err := client.CheckRedirect(req, nil); err != http.ErrUseLastResponse {
		t.Fatalf("redirect policy=%v", err)
	}
	if newProxySpeedClient(nil) != nil {
		t.Fatal("nil proxy must not create a direct client")
	}

	configClient := newOpenClashConfigClient()
	configTransport, ok := configClient.Transport.(*http.Transport)
	if !ok || configTransport.Proxy != nil || configClient.Timeout != 3*time.Second {
		t.Fatalf("OpenClash client must be direct and bounded: %#v", configClient)
	}
}

func TestOpenClashConfigReadAndProxyDerivation(t *testing.T) {
	t.Run("authenticated read only configs", func(t *testing.T) {
		const secretValue = "synthetic-unit-secret"
		secretFile := filepath.Join(t.TempDir(), "clash-secret")
		if err := os.WriteFile(secretFile, []byte(secretValue+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var requests []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			requests = append(requests, r.Method+" "+r.URL.RequestURI())
			mu.Unlock()
			if r.Method != http.MethodGet || r.URL.Path != "/base/configs" ||
				r.Header.Get("Authorization") != "Bearer "+secretValue {
				http.Error(w, "bad config request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"mixed-port":17890,"allow-lan":false,"mode":"Rule"}`)
		}))
		defer server.Close()
		api, err := url.Parse(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		var cfg observe.Config
		cfg.OpenClash.URL = server.URL + "/base/"
		cfg.OpenClash.SecretFile = secretFile
		s := newSpeedTests(true, cfg)
		endpoint, err := s.resolveProxyEndpoint(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := "http://" + net.JoinHostPort(api.Hostname(), "17890")
		if endpoint.String() != want || endpoint.Path != "" || endpoint.RawQuery != "" {
			t.Fatalf("proxy endpoint=%q, want %q", endpoint, want)
		}
		mu.Lock()
		gotRequests := append([]string(nil), requests...)
		mu.Unlock()
		if len(gotRequests) != 1 || gotRequests[0] != "GET /base/configs" {
			t.Fatalf("OpenClash requests=%v", gotRequests)
		}
	})

	for _, tc := range []struct {
		name string
		base string
		cfg  openClashConfig
		want string
		ok   bool
	}{
		{"loopback ignores allow-lan false", "http://127.0.0.1:9090", openClashConfig{MixedPort: 17890}, "http://127.0.0.1:17890", true},
		{"ipv6 loopback", "http://[::1]:9090", openClashConfig{MixedPort: 17890}, "http://[::1]:17890", true},
		{"gateway allows lan", "http://10.0.0.1:9090", openClashConfig{MixedPort: 17890, AllowLAN: true}, "http://10.0.0.1:17890", true},
		{"gateway denies lan", "http://10.0.0.1:9090", openClashConfig{MixedPort: 17890}, "", false},
		{"zero mixed port", "http://127.0.0.1:9090", openClashConfig{MixedPort: 0, AllowLAN: true}, "", false},
		{"oversized mixed port", "http://127.0.0.1:9090", openClashConfig{MixedPort: 65536, AllowLAN: true}, "", false},
		{"public endpoint", "http://8.8.8.8:9090", openClashConfig{MixedPort: 17890, AllowLAN: true}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := url.Parse(tc.base)
			if err != nil {
				t.Fatal(err)
			}
			got, err := deriveOpenClashProxyURL(base, tc.cfg)
			if tc.ok {
				if err != nil || got.String() != tc.want {
					t.Fatalf("proxy=%v err=%v, want %s", got, err, tc.want)
				}
			} else if err == nil {
				t.Fatalf("accepted unsafe/unavailable proxy %v", got)
			}
		})
	}

	for _, raw := range []string{
		"",
		"http://example.com:9090",
		"http://8.8.8.8:9090",
		"http://user@10.0.0.1:9090",
		"http://10.0.0.1:9090?next=public",
		"ftp://10.0.0.1:9090",
	} {
		if _, err := parseOpenClashAPIBase(raw); err == nil {
			t.Errorf("accepted unsafe OpenClash endpoint %q", raw)
		}
	}
	if base, err := parseOpenClashAPIBase("https://10.0.0.1:9090/api/"); err != nil ||
		base.Path != "/api" || base.Scheme != "https" {
		t.Fatalf("valid private API endpoint rejected: base=%v err=%v", base, err)
	}

	dir := t.TempDir()
	goodSecret := filepath.Join(dir, "good")
	if err := os.WriteFile(goodSecret, []byte("  synthetic-token  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readOpenClashSecret(goodSecret); err != nil || got != "synthetic-token" {
		t.Fatalf("secret=%q err=%v", got, err)
	}
	badSecret := filepath.Join(dir, "bad-mode")
	if err := os.WriteFile(badSecret, []byte("synthetic-token"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readOpenClashSecret(badSecret); err == nil {
		t.Fatal("accepted secret file with unsafe permissions")
	}
	linkSecret := filepath.Join(dir, "link")
	if err := os.Symlink(goodSecret, linkSecret); err != nil {
		t.Fatal(err)
	}
	if _, err := readOpenClashSecret(linkSecret); err == nil {
		t.Fatal("accepted symlink secret file")
	}
	emptySecret := filepath.Join(dir, "empty")
	if err := os.WriteFile(emptySecret, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readOpenClashSecret(emptySecret); err == nil {
		t.Fatal("accepted empty secret file")
	}
}

func serveProxySpeedStream(handler http.Handler, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Host = "console.example"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func assertProxySpeedErrorStream(t *testing.T, rr *httptest.ResponseRecorder, s *speedTests, forbidden ...string) {
	t.Helper()
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream response: code=%d headers=%v body=%s", rr.Code, rr.Header(), rr.Body.String())
	}
	events, err := parseSSE(rr.Body.String())
	if err != nil {
		t.Fatalf("parse SSE: %v body=%s", err, rr.Body.String())
	}
	if len(events) < 2 || events[0].Phase != "ping" || events[len(events)-1].Phase != "error" ||
		events[len(events)-1].Error == "" {
		t.Fatalf("unexpected error stream: %+v", events)
	}
	for _, event := range events {
		if event.Phase == "done" {
			t.Fatalf("failed proxy run emitted done: %s", rr.Body.String())
		}
	}
	if len(s.historySnapshot()) != 0 {
		t.Fatal("failed proxy run wrote speed history")
	}
	for _, value := range forbidden {
		if value != "" && strings.Contains(rr.Body.String(), value) {
			t.Fatalf("proxy error leaked %q: %s", value, rr.Body.String())
		}
	}
}

func TestProxySpeedConfigAndPortUnavailable(t *testing.T) {
	t.Run("missing OpenClash configuration", func(t *testing.T) {
		s := newSpeedTests(true)
		mux := http.NewServeMux()
		s.register(mux)
		rr := serveProxySpeedStream(mux, "/api/v1/proxy-speedtest/stream")
		assertProxySpeedErrorStream(t, rr, s)
	})

	t.Run("unsafe secret prevents config request", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			fmt.Fprint(w, `{"mixed-port":17890}`)
		}))
		defer server.Close()
		secretFile := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(secretFile, []byte("synthetic-secret-value"), 0o644); err != nil {
			t.Fatal(err)
		}
		var cfg observe.Config
		cfg.OpenClash.URL = server.URL
		cfg.OpenClash.SecretFile = secretFile
		s := newSpeedTests(true, cfg)
		mux := http.NewServeMux()
		s.register(mux)
		rr := serveProxySpeedStream(mux, "/api/v1/proxy-speedtest/stream")
		assertProxySpeedErrorStream(t, rr, s, "synthetic-secret-value", server.URL)
		if calls.Load() != 0 {
			t.Fatalf("unsafe secret still reached /configs: %d", calls.Load())
		}
	})

	for _, tc := range []struct {
		name     string
		response string
		status   int
	}{
		{"config endpoint error", "private-config-error", http.StatusServiceUnavailable},
		{"malformed config", `{"mixed-port":`, http.StatusOK},
		{"missing mixed port", `{"allow-lan":true}`, http.StatusOK},
		{"invalid mixed port", `{"mixed-port":70000,"allow-lan":true}`, http.StatusOK},
		{"oversized config", `{"mixed-port":17890,"pad":"` + strings.Repeat("x", maxOpenClashConfigBytes) + `"}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/configs" {
					http.Error(w, "wrong method", http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.response)
			}))
			defer server.Close()
			var cfg observe.Config
			cfg.OpenClash.URL = server.URL
			s := newSpeedTests(true, cfg)
			mux := http.NewServeMux()
			s.register(mux)
			rr := serveProxySpeedStream(mux, "/api/v1/proxy-speedtest/stream")
			assertProxySpeedErrorStream(t, rr, s, server.URL, tc.response[:min(len(tc.response), 24)])
			if calls.Load() != 1 {
				t.Fatalf("config requests=%d, want 1", calls.Load())
			}
		})
	}

	t.Run("redirect is not followed", func(t *testing.T) {
		var followed atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			followed.Add(1)
			fmt.Fprint(w, `{"mixed-port":17890,"allow-lan":true}`)
		}))
		defer target.Close()
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/configs", http.StatusFound)
		}))
		defer redirector.Close()
		var cfg observe.Config
		cfg.OpenClash.URL = redirector.URL
		s := newSpeedTests(true, cfg)
		mux := http.NewServeMux()
		s.register(mux)
		rr := serveProxySpeedStream(mux, "/api/v1/proxy-speedtest/stream")
		assertProxySpeedErrorStream(t, rr, s, redirector.URL, target.URL)
		if followed.Load() != 0 {
			t.Fatal("OpenClash config redirect was followed")
		}
	})

	t.Run("mixed port unavailable", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.Method != http.MethodGet || r.URL.Path != "/configs" {
				http.Error(w, "wrong method", http.StatusMethodNotAllowed)
				return
			}
			fmt.Fprintf(w, `{"mixed-port":%d,"allow-lan":false}`, port)
		}))
		defer server.Close()
		var cfg observe.Config
		cfg.OpenClash.URL = server.URL
		s := newSpeedTests(true, cfg)
		mux := http.NewServeMux()
		s.register(mux)
		rr := serveProxySpeedStream(mux, "/api/v1/proxy-speedtest/stream")
		assertProxySpeedErrorStream(t, rr, s, server.URL, fmt.Sprintf(":%d", port))
		if calls.Load() != 1 {
			t.Fatalf("config requests=%d, want 1", calls.Load())
		}
	})
}

func TestProxySpeedDisabledAndSameOriginGuards(t *testing.T) {
	s := newSpeedTests(false)
	mux := http.NewServeMux()
	s.register(mux)
	for _, tc := range []struct {
		name, method, site, origin, manual string
		status                             int
	}{
		{"missing provenance", "GET", "", "", "", http.StatusForbidden},
		{"cross site", "GET", "cross-site", "", "", http.StatusForbidden},
		{"same site is insufficient", "GET", "same-site", "", "", http.StatusForbidden},
		{"manual cannot override cross origin", "GET", "", "http://evil.example", "manual", http.StatusForbidden},
		{"same origin while disabled", "GET", "same-origin", "", "", http.StatusForbidden},
		{"manual header while disabled", "GET", "", "", "manual", http.StatusForbidden},
		{"post rejected", "POST", "same-origin", "", "", http.StatusMethodNotAllowed},
		{"head rejected", "HEAD", "same-origin", "", "", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/v1/proxy-speedtest/stream", nil)
			req.Host = "console.example"
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("X-Console-Speed", tc.manual)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("code=%d want=%d body=%s", rr.Code, tc.status, rr.Body.String())
			}
		})
	}

	enabled := newSpeedTests(true)
	enabledMux := http.NewServeMux()
	enabled.register(enabledMux)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream", nil)
	req.Header.Set("X-Console-Speed", "manual")
	rr := httptest.NewRecorder()
	enabledMux.ServeHTTP(rr, req)
	assertProxySpeedErrorStream(t, rr, enabled)
}

type testTunnel struct{ net.Conn }

func (*testTunnel) LocalAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 4242} }

func TestProxyTrimByDuration(t *testing.T) {
	// 1 second of the slowest and 5 of the middle interval survive.
	got := trimmedDownload([]intervalSpeed{{5, 100}, {1, 1000}, {4, 10}})
	if math.Abs(got-85) > 0.00001 {
		t.Fatalf("trimmed rate=%v", got)
	}
}

func TestProxySpeedStreamUsesCurrentProxyLink(t *testing.T) {
	const secretValue = "synthetic-proxy-secret-value"
	secretFile := filepath.Join(t.TempDir(), "clash-secret")
	if err := os.WriteFile(secretFile, []byte(secretValue+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var configMu sync.Mutex
	var configMethods []string
	configServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		configMu.Lock()
		configMethods = append(configMethods, r.Method+" "+r.URL.RequestURI())
		configMu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/openclash/connections" && r.Header.Get("Authorization") == "Bearer "+secretValue {
			fmt.Fprint(w, `{"connections":[{"metadata":{"sourceIP":"127.0.0.1","sourcePort":"4242","host":"speed.cloudflare.com"},"chains":["Test Exit","Test Group"]}]}`)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/openclash/configs" ||
			r.Header.Get("Authorization") != "Bearer "+secretValue {
			http.Error(w, "bad config request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"mixed-port":17891,"allow-lan":false,"mode":"Rule"}`)
	}))
	defer configServer.Close()
	api, err := url.Parse(configServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	var cfg observe.Config
	cfg.OpenClash.URL = configServer.URL + "/openclash/"
	cfg.OpenClash.SecretFile = secretFile
	s := newSpeedTests(true, cfg)
	mux := http.NewServeMux()
	s.register(mux)

	var proxyURLSeen string
	calls, downCalls, upCalls := 0, 0, 0
	s.proxyClientFactory = func(proxyURL *url.URL) *http.Client {
		proxyURLSeen = proxyURL.String()
		client := newProxySpeedClient(proxyURL)
		conn := &testTunnel{}
		client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			trace := httptrace.ContextClientTrace(req.Context())
			trace.GotConn(httptrace.GotConnInfo{Conn: conn})
			if req.URL.Scheme != "https" || req.URL.Host != "speed.cloudflare.com" ||
				req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
				return nil, fmt.Errorf("unexpected proxy speed request")
			}
			switch {
			case req.Method == http.MethodGet && req.URL.Query().Get("bytes") == "0":
				time.Sleep(time.Millisecond)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			case req.Method == http.MethodGet && req.URL.Query().Get("bytes") == fmt.Sprint(blockSize):
				downCalls++
				if downCalls <= 8 {
					time.Sleep(time.Millisecond)
				} else {
					time.Sleep(8 * time.Millisecond)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(block))}, nil
			case req.Method == http.MethodPost && req.URL.Path == "/__up":
				upCalls++
				if req.ContentLength != blockSize || req.Header.Get("Content-Type") != "application/octet-stream" {
					return nil, fmt.Errorf("bad upload request")
				}
				n, readErr := io.Copy(io.Discard, req.Body)
				if readErr != nil || n != blockSize {
					return nil, fmt.Errorf("bad upload size %d: %v", n, readErr)
				}
				if upCalls <= 8 {
					time.Sleep(time.Millisecond)
				} else {
					time.Sleep(8 * time.Millisecond)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			default:
				return nil, fmt.Errorf("unexpected proxy method or target")
			}
		})
		return client
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/proxy-speedtest/stream?node=attacker-node&streams=99&source=vultr&target=attacker.example",
		nil,
	)
	req.Host = "console.example"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream response: code=%d headers=%v body=%s", rr.Code, rr.Header(), rr.Body.String())
	}
	wantProxy := "http://" + net.JoinHostPort(api.Hostname(), "17891")
	if proxyURLSeen != wantProxy {
		t.Fatalf("proxy URL=%q, want %q", proxyURLSeen, wantProxy)
	}

	events, err := parseSSE(rr.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 || events[0].Phase != "ping" || events[1].Phase != "ping_done" ||
		events[0].Node != proxySpeedTarget || events[0].ResolvedNode != "" ||
		events[1].Node != "Test Exit" || events[1].ResolvedNode != "Test Exit" {
		t.Fatalf("unexpected opening events: %+v", events[:min(len(events), 2)])
	}
	var done *sseEvent
	lastMS := map[string]float64{}
	lastMbps := map[string]float64{}
	count := map[string]int{}
	checked := map[string]int{}
	for i := range events {
		event := &events[i]
		switch event.Phase {
		case "down", "up":
			count[event.Phase]++
			if event.Ms <= lastMS[event.Phase] || event.Mbps <= 0 {
				t.Fatalf("non-monotonic %s sample %+v after %v", event.Phase, *event, lastMS[event.Phase])
			}
			lastMS[event.Phase] = event.Ms
			lastMbps[event.Phase] = event.Mbps
			if event.Ms >= 25 {
				expected := float64(count[event.Phase]*blockSize) * 8 / (event.Ms * 1000)
				if math.Abs(event.Mbps-expected) > expected*0.1 {
					t.Fatalf("%s sample %d did not report cumulative bytes/time: got %.2f want %.2f",
						event.Phase, count[event.Phase], event.Mbps, expected)
				}
				checked[event.Phase]++
			}
		case "done":
			done = event
		case "error":
			t.Fatalf("unexpected proxy stream error: %s", event.Error)
		}
	}
	if calls != 34 || downCalls != 16 || upCalls != 16 {
		t.Fatalf("calls=%d down=%d up=%d", calls, downCalls, upCalls)
	}
	if checked["down"] == 0 || checked["up"] == 0 {
		t.Fatalf("cumulative averages were not exercised: %v", checked)
	}
	if done == nil || !done.OK || !done.ThroughputOK || !done.DownloadOK || !done.UploadOK || !done.UpOK ||
		!done.Routed || !done.HistorySaved || done.Node != "Test Exit" ||
		done.ResolvedNode != "Test Exit" || done.Result.DownMbps <= 0 ||
		done.Result.UpMbps <= 0 || done.Result.LatencyMs <= 0 || done.Result.JitterMs < 0 {
		t.Fatalf("missing final proxy result: %+v", done)
	}
	if done.Bytes != int64(32*blockSize) || done.DownBytes != int64(16*blockSize) ||
		done.UpBytes != int64(16*blockSize) || done.DownMbps != done.Result.DownMbps ||
		done.UpMbps != lastMbps["up"] ||
		done.Result.UpMbps != lastMbps["up"] {
		t.Fatalf("final proxy result did not match cumulative transfers: done=%+v last=%v", done, lastMbps)
	}
	if events[len(events)-1].Phase != "done" {
		t.Fatalf("done was not final event: %+v", events[len(events)-1])
	}
	if strings.Contains(rr.Body.String(), secretValue) || strings.Contains(rr.Body.String(), configServer.URL) ||
		strings.Contains(rr.Body.String(), "attacker-node") {
		t.Fatalf("proxy stream leaked private or browser-supplied details: %s", rr.Body.String())
	}

	configMu.Lock()
	gotConfigMethods := append([]string(nil), configMethods...)
	configMu.Unlock()
	if len(gotConfigMethods) != 2 || gotConfigMethods[0] != "GET /openclash/configs" || gotConfigMethods[1] != "GET /openclash/connections" {
		t.Fatalf("OpenClash methods=%v", gotConfigMethods)
	}
	history := s.historySnapshot()
	if len(history) != 1 {
		t.Fatalf("history=%d", len(history))
	}
	item := history[0]
	if item.Type != "proxy" || item.Target != "Test Exit" || item.Source != "cloudflare-proxy" ||
		item.DownBytes != 16*blockSize || item.UpBytes != 16*blockSize ||
		item.DownMbps != done.Result.DownMbps || item.UpMbps == nil || *item.UpMbps != done.Result.UpMbps ||
		len(item.DownSamples) != 16 || len(item.UpSamples) != 16 {
		t.Fatalf("bad saved proxy history: %+v", item)
	}
	historyJSON, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(historyJSON), secretValue) || strings.Contains(string(historyJSON), configServer.URL) {
		t.Fatalf("proxy history leaked config details: %s", historyJSON)
	}
}

func TestProxySpeedStreamCancellationAndBusy(t *testing.T) {
	t.Run("cancels active proxy transfer", func(t *testing.T) {
		var configCalls atomic.Int32
		configServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			configCalls.Add(1)
			if r.Method != http.MethodGet || r.URL.Path != "/configs" {
				http.Error(w, "wrong method", http.StatusMethodNotAllowed)
				return
			}
			fmt.Fprint(w, `{"mixed-port":17892,"allow-lan":false}`)
		}))
		defer configServer.Close()
		var cfg observe.Config
		cfg.OpenClash.URL = configServer.URL
		s := newSpeedTests(true, cfg)
		mux := http.NewServeMux()
		s.register(mux)
		started := make(chan struct{})
		var startOnce sync.Once
		s.proxyClientFactory = func(*url.URL) *http.Client {
			return &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
				startOnce.Do(func() { close(started) })
				<-req.Context().Done()
				return nil, req.Context().Err()
			})}
		}
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream", nil).WithContext(ctx)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		streamRR := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			mux.ServeHTTP(streamRR, req)
		}()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("proxy stream never started")
		}
		busyRR := serveProxySpeedStream(mux, "/api/v1/proxy-speedtest/stream")
		if busyRR.Code != http.StatusTooManyRequests {
			t.Fatalf("busy proxy stream: code=%d body=%s", busyRR.Code, busyRR.Body.String())
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("proxy stream did not stop after cancellation")
		}
		if body := streamRR.Body.String(); strings.Contains(body, `"phase":"done"`) || strings.Contains(body, `"phase":"error"`) {
			t.Fatalf("canceled proxy stream emitted a terminal frame: %s", body)
		}
		if configCalls.Load() != 1 {
			t.Fatalf("config requests=%d, want 1", configCalls.Load())
		}
		if len(s.historySnapshot()) != 0 {
			t.Fatal("canceled proxy stream wrote history")
		}
		if !s.busy.TryLock() {
			t.Fatal("proxy busy lock was not released")
		}
		s.busy.Unlock()
	})

	t.Run("cancels config fetch", func(t *testing.T) {
		configStarted := make(chan struct{})
		var startOnce sync.Once
		configServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/configs" {
				http.Error(w, "wrong method", http.StatusMethodNotAllowed)
				return
			}
			startOnce.Do(func() { close(configStarted) })
			<-r.Context().Done()
		}))
		defer configServer.Close()
		var cfg observe.Config
		cfg.OpenClash.URL = configServer.URL
		s := newSpeedTests(true, cfg)
		mux := http.NewServeMux()
		s.register(mux)
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream", nil).WithContext(ctx)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		streamRR := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			mux.ServeHTTP(streamRR, req)
		}()
		select {
		case <-configStarted:
		case <-time.After(time.Second):
			t.Fatal("OpenClash config request never started")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("proxy stream did not cancel during config fetch")
		}
		if body := streamRR.Body.String(); strings.Contains(body, `"phase":"done"`) || strings.Contains(body, `"phase":"error"`) {
			t.Fatalf("canceled config fetch emitted a terminal frame: %s", body)
		}
		if len(s.historySnapshot()) != 0 {
			t.Fatal("canceled config fetch wrote history")
		}
	})
}
