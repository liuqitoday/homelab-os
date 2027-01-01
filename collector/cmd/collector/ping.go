package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"homelab-os/collector/internal/probe"
)

type pingRequest struct {
	IP    string `json:"ip"`
	Count int    `json:"count"`
}

type echoFunc func(context.Context, string) probe.Result

func registerPing(mux *http.ServeMux, echo echoFunc) {
	slots := make(chan struct{}, 2)
	mux.HandleFunc("POST /api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		handlePing(w, r, echo, slots)
	})
}

func handlePing(w http.ResponseWriter, r *http.Request, echo echoFunc, slots chan struct{}) {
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
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		http.Error(w, "ping busy", http.StatusTooManyRequests)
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
		result := echo(r.Context(), addr.String())
		if r.Context().Err() != nil {
			return
		}
		value := -1.0
		if result.MS != nil {
			value = math.Round(*result.MS*10) / 10
		} else if !result.Lost {
			http.Error(w, "ping unavailable", http.StatusServiceUnavailable)
			return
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
	var minMS, avgMS, maxMS *float64
	if len(valid) > 0 {
		low, sum, high := valid[0], 0.0, valid[0]
		for _, value := range valid {
			low = math.Min(low, value)
			high = math.Max(high, value)
			sum += value
		}
		avg := math.Round(sum/float64(len(valid))*10) / 10
		minMS, avgMS, maxMS = &low, &avg, &high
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
