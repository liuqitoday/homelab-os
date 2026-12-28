package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type pingRequest struct {
	IP    string `json:"ip"`
	Count int    `json:"count"`
}

var runPing = func(ctx context.Context, ip string) []byte {
	out, _ := exec.CommandContext(ctx, "ping", "-n", "-c", "1", "-W", "1", ip).CombinedOutput()
	return out
}

func registerPing(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/ping", handlePing)
}

func handlePing(w http.ResponseWriter, r *http.Request) {
	if !fullUIManualRequest(r) {
		http.Error(w, "same-origin manual request required", http.StatusForbidden)
		return
	}
	reader := http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var req pingRequest
	if err := decoder.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "bad json", http.StatusBadRequest)
		}
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(req.IP))
	if err != nil || !addr.Is4() || !addr.IsPrivate() {
		http.Error(w, "invalid private ipv4", http.StatusBadRequest)
		return
	}
	count := req.Count
	if count <= 0 {
		count = 12
	}
	if count > 20 {
		count = 20
	}
	samples := make([]float64, 0, count)
	valid := make([]float64, 0, count)
	for i := 0; i < count; i++ {
		if r.Context().Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		body := runPing(ctx, addr.String())
		cancel()
		value := -1.0
		for _, line := range strings.Split(string(body), "\n") {
			_, rest, ok := strings.Cut(line, "time=")
			if !ok {
				continue
			}
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				continue
			}
			raw := strings.TrimPrefix(fields[0], "<")
			if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed >= 0 {
				value = math.Round(parsed*10) / 10
				break
			}
		}
		samples = append(samples, value)
		if value >= 0 {
			valid = append(valid, value)
		}
		if i+1 < count {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(120 * time.Millisecond):
			}
		}
	}
	var minMS, avgMS, maxMS float64
	if len(valid) > 0 {
		minMS, maxMS = valid[0], valid[0]
		for _, value := range valid {
			minMS = math.Min(minMS, value)
			maxMS = math.Max(maxMS, value)
			avgMS += value
		}
		avgMS = math.Round(avgMS/float64(len(valid))*10) / 10
	}
	writeJSON(w, map[string]any{
		"ok":       true,
		"ip":       addr.String(),
		"sent":     count,
		"received": len(valid),
		"lossPct":  math.Round(float64(count-len(valid))*1000/float64(count)) / 10,
		"minMs":    minMS,
		"avgMs":    avgMS,
		"maxMs":    maxMS,
		"samples":  samples,
	})
}
