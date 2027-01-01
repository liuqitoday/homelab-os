package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"homelab-os/collector/internal/probe"
)

func TestPingIsBoundedPrivateManualAndHonest(t *testing.T) {
	calls := 0
	echo := func(_ context.Context, ip string) probe.Result {
		calls++
		if calls == 2 {
			return probe.Result{Lost: true}
		}
		return probe.Reply(2.34)
	}
	mux := http.NewServeMux()
	registerPing(mux, echo)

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

func TestPingExecutionFailureIsNotPacketLoss(t *testing.T) {
	for _, lost := range []bool{false, true} {
		mux := http.NewServeMux()
		registerPing(mux, func(context.Context, string) probe.Result { return probe.Result{Lost: lost} })
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ping", strings.NewReader(`{"ip":"10.0.0.8","count":1}`))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if !lost {
			if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "lossPct") {
				t.Fatal(rec.Body.String())
			}
			continue
		}
		var got map[string]any
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got["lossPct"] != float64(100) || got["avgMs"] != nil {
			t.Fatal(rec.Body.String())
		}
	}
}
