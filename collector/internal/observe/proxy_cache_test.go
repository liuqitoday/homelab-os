package observe

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPolicyCacheOnlyReusesMetadataAndRecovers(t *testing.T) {
	var versions, configs, groups, flows atomic.Int32
	var offline, configFail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			versions.Add(1)
			fmt.Fprint(w, `{"version":"test"}`)
		case "/configs":
			configs.Add(1)
			if configFail.Load() {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"mode":"rule"}`)
		case "/connections":
			count := flows.Add(1)
			if offline.Load() {
				w.WriteHeader(503)
				return
			}
			fmt.Fprintf(w, `{"connections":[{"id":"a","upload":%d,"download":2,"chains":["DIRECT"]}]}`, count)
		case "/proxies":
			groups.Add(1)
			fmt.Fprint(w, `{"proxies":{"Main":{"type":"Selector","now":"DIRECT","all":["DIRECT"]}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := proxyTestConfig(t, server.URL, "Main")
	var cache proxyMetadata
	start := time.Now()
	read := func(sec int) *Proxy { return cache.read(t.Context(), c, start.Add(time.Duration(sec)*time.Second)) }
	for i := 0; i < 7; i++ {
		p := read(10 * i)
		if p == nil || p.snapshot == nil || p.snapshot.connections["a"].upload != uint64(i+1) || p.Mode != "rule" {
			t.Fatalf("snapshot %d not current: %+v", i, p)
		}
	}
	if versions.Load() != 1 || configs.Load() != 2 || groups.Load() != 2 || flows.Load() != 7 {
		t.Fatalf("requests: %d %d %d %d", versions.Load(), configs.Load(), groups.Load(), flows.Load())
	}
	read(1800)
	if versions.Load() != 2 {
		t.Fatal("version did not expire")
	}
	offline.Store(true)
	if read(1810) != nil {
		t.Fatal("served stale data during outage")
	}
	offline.Store(false)
	configFail.Store(true)
	if p := read(1820); p == nil || p.Mode != "" {
		t.Fatal("mode unavailable")
	}
	configFail.Store(false)
	if p := read(1830); p == nil || p.Mode != "rule" || versions.Load() != 3 {
		t.Fatal("metadata failed to recover")
	}
}
