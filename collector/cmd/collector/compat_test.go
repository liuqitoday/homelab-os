package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"homelab-os/collector/internal/observe"
	"homelab-os/collector/internal/traffic"
)

func testRoutes(t *testing.T) http.Handler {
	t.Helper()
	db, err := traffic.Open(filepath.Join(t.TempDir(), "traffic.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	monitor := &observe.Monitor{Config: observe.Config{
		Interfaces: struct {
			WAN      string `json:"wan"`
			Physical string `json:"physical"`
			LAN      string `json:"lan"`
			IPTV     string `json:"iptv"`
		}{WAN: "wan0", Physical: "port-wan", LAN: "port-lan"},
	}}
	return routes(db, monitor, false)
}

func getJSON(t *testing.T, handler http.Handler, target string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var body map[string]any
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: invalid JSON: %v (%s)", target, err, rec.Body.String())
		}
	}
	return rec.Code, body
}

func TestFullTelemetryCompatibilityRoutes(t *testing.T) {
	handler := testRoutes(t)

	status, legacy := getJSON(t, handler, "/api/v1/telemetry")
	if status != http.StatusOK {
		t.Fatalf("legacy telemetry status=%d", status)
	}
	if _, ok := legacy["at"]; !ok {
		t.Fatalf("legacy telemetry shape changed: %#v", legacy)
	}
	if _, ok := legacy["system"]; ok {
		t.Fatalf("legacy telemetry unexpectedly became full shape: %#v", legacy)
	}

	status, full := getJSON(t, handler, "/api/v1/telemetry?format=full&history=1")
	if status != http.StatusOK || full["mode"] != "live" {
		t.Fatalf("full telemetry status=%d body=%#v", status, full)
	}
	if _, ok := full["at"]; ok {
		t.Fatalf("full telemetry leaked compact envelope: %#v", full)
	}
	for _, key := range []string{"rules", "iptvRunning", "playlist", "clientsOk", "wirelessOk", "series"} {
		if _, ok := full[key]; ok {
			t.Fatalf("full telemetry leaked compact field %q: %#v", key, full)
		}
	}
	if _, ok := full["system"]; !ok {
		t.Fatalf("full telemetry lacks system object: %#v", full)
	}
	for _, key := range []string{"clients", "ports", "apNodes", "docker", "disks", "wanRates"} {
		if _, ok := full[key].([]any); !ok {
			t.Fatalf("full telemetry %s is not an array: %#v", key, full[key])
		}
	}
	status, compact := getJSON(t, handler, "/api/v1/telemetry?format=full&compact=1&history=long")
	if status != http.StatusOK || compact["compact"] != true {
		t.Fatalf("compact full telemetry status=%d body=%#v", status, compact)
	}

	status, auth := getJSON(t, handler, "/api/v1/auth/status")
	if status != http.StatusOK || auth["authenticated"] != true || auth["authEnabled"] != false || auth["method"] != "lan" {
		t.Fatalf("auth status=%d body=%#v", status, auth)
	}
	status, overview := getJSON(t, handler, "/api/v1/observe/overview")
	if status != http.StatusOK || overview["ok"] != true {
		t.Fatalf("overview status=%d body=%#v", status, overview)
	}
	status, radios := getJSON(t, handler, "/api/v1/radios")
	if status != http.StatusOK || radios["ok"] != false {
		t.Fatalf("radios status=%d body=%#v", status, radios)
	}
	status, history := getJSON(t, handler, "/api/v1/ports/history")
	if status != http.StatusOK || history["ok"] != false {
		t.Fatalf("port history status=%d body=%#v", status, history)
	}
	status, analytics := getJSON(t, handler, "/api/v1/analytics/traffic")
	if status != http.StatusOK || analytics["ok"] != false {
		t.Fatalf("analytics status=%d body=%#v", status, analytics)
	}
	status, timeline := getJSON(t, handler, "/api/v1/timeline?since=1&until=2")
	if status != http.StatusServiceUnavailable || timeline != nil {
		t.Fatalf("timeline status=%d body=%#v", status, timeline)
	}
	status, events := getJSON(t, handler, "/api/v1/observe/topology/events?hours=9999")
	if status != http.StatusServiceUnavailable || events != nil {
		t.Fatalf("topology events status=%d body=%#v", status, events)
	}
	status, throughput := getJSON(t, handler, "/api/v1/clients/throughput?mac=02:00:00:00:00:01&window=1h")
	if status != http.StatusNotFound || throughput != nil {
		t.Fatalf("empty client throughput status=%d body=%#v", status, throughput)
	}
	status, audit := getJSON(t, handler, "/api/v1/clients/audit?mac=02:00:00:00:00:01")
	if status != http.StatusServiceUnavailable || audit != nil {
		t.Fatalf("unavailable client audit status=%d body=%#v", status, audit)
	}
}

func TestCompatibilityRoutesRejectWritesAndCrossSiteRequests(t *testing.T) {
	handler := testRoutes(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry?format=full", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST telemetry status=%d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site status=%d", rec.Code)
	}
}
