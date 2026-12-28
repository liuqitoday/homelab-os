package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
