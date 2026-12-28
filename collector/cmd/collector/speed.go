package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// No target, duration or command comes from the browser. The LAN upload
// endpoint only counts bytes; it cannot store or forward a request body.
const blockSize = 2 << 20

var block = make([]byte, blockSize)

type speedTests struct {
	enabled bool
	client  *http.Client
	busy    sync.Mutex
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
}
func (s *speedTests) manual(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if site := r.Header.Get("Sec-Fetch-Site"); r.Header.Get("X-Console-Speed") != "manual" || site != "" && site != "same-origin" {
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

// Reuse connections within the run. No redirects, cookies or ambient proxy.
func newSpeedTests(enabled bool) *speedTests {
	return &speedTests{enabled: enabled, client: &http.Client{
		Transport: &http.Transport{DisableCompression: true, MaxConnsPerHost: 1, IdleConnTimeout: 10 * time.Second},
		Timeout:   8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
func (s *speedTests) transfer(ctx context.Context, stage string) bool {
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
		return false
	}
	req.Header.Set("Cache-Control", "no-store")
	if stage == "up" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false
	}
	n, err := io.Copy(io.Discard, io.LimitReader(res.Body, limit+1))
	return err == nil && n <= limit && (stage != "down" || n == blockSize)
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
