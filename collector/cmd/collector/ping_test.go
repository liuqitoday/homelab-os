package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPingIsBoundedPrivateManualAndHonest(t *testing.T) {
	previous := runPing
	t.Cleanup(func() { runPing = previous })
	calls := 0
	runPing = func(_ context.Context, ip string) []byte {
		calls++
		if calls == 2 {
			return []byte("timeout")
		}
		return []byte("64 bytes from " + ip + ": icmp_seq=1 ttl=64 time=2.34 ms\n")
	}
	mux := http.NewServeMux()
	registerPing(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ping", strings.NewReader(`{"ip":"192.168.10.9","count":2}`))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Received int       `json:"received"`
		LossPct  float64   `json:"lossPct"`
		Samples  []float64 `json:"samples"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Received != 1 || got.LossPct != 50 || len(got.Samples) != 2 || got.Samples[0] != 2.3 || got.Samples[1] != -1 {
		t.Fatalf("unexpected ping result: %+v", got)
	}

	const largeCount = `{"ip":"192.168.10.9","count":999999999}`
	for _, target := range []string{`{"ip":"8.8.8.8"}`, `{"ip":"not-an-ip"}`, largeCount} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/ping", strings.NewReader(target))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if target == largeCount {
			if rec.Code != http.StatusOK || calls != 2+20 {
				t.Fatalf("count should clamp to 20, status=%d calls=%d", rec.Code, calls-2)
			}
		} else if rec.Code != http.StatusBadRequest {
			t.Fatalf("target %s status=%d", target, rec.Code)
		}
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/ping", strings.NewReader(`{"ip":"192.168.10.9"}`))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site ping status=%d", rec.Code)
	}
}
