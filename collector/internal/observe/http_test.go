package observe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func proxyTestConfig(t *testing.T, tlsURL, group string) Config {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "openclash-secret")
	if err := os.WriteFile(secret, []byte("synthetic-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var cfg Config
	cfg.OpenClash.URL = tlsURL
	cfg.OpenClash.SecretFile = secret
	cfg.OpenClash.Group = group
	return cfg
}

func TestProxyResolvesSelectedNodeFromProvider(t *testing.T) {
	var providerRequests atomic.Int32
	var authFailures atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic-secret" {
			authFailures.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"version":"v-test"}`)
		case "/connections":
			fmt.Fprint(w, `{"connections":[{},{}]}`)
		case "/proxies":
			fmt.Fprint(w, `{"proxies":{"Main":{"type":"Selector","now":"Automatic"},"Automatic":{"type":"URLTest","now":"Provider Exit"}}}`)
		case "/providers/proxies":
			providerRequests.Add(1)
			fmt.Fprint(w, `{"providers":{"Synthetic Provider":{"proxies":[{"name":"Provider Exit","type":"Vless"}]}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := proxyTestConfig(t, server.URL, "Main")
	got := cfg.proxy(context.Background())
	if got == nil {
		t.Fatal("proxy snapshot unavailable")
	}
	if got.Version != "v-test" || got.Node != "Provider Exit" || got.Connections == nil || *got.Connections != 2 {
		t.Fatalf("unexpected proxy snapshot: %+v", got)
	}
	if providerRequests.Load() != 1 || authFailures.Load() != 0 {
		t.Fatalf("provider requests = %d, auth failures = %d", providerRequests.Load(), authFailures.Load())
	}
}

func TestProxyDoesNotQueryProvidersForDirectlyResolvedNode(t *testing.T) {
	var providerRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"version":"v-test"}`)
		case "/connections":
			fmt.Fprint(w, `{"connections":[]}`)
		case "/proxies":
			fmt.Fprint(w, `{"proxies":{"Main":{"type":"Selector","now":"Local Exit"},"Local Exit":{"type":"Vless"}}}`)
		case "/providers/proxies":
			providerRequests.Add(1)
			fmt.Fprint(w, `{"providers":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := proxyTestConfig(t, server.URL, "Main")
	got := cfg.proxy(context.Background())
	if got == nil || got.Node != "Local Exit" {
		t.Fatalf("unexpected proxy snapshot: %+v", got)
	}
	if providerRequests.Load() != 0 {
		t.Fatalf("provider endpoint queried %d times for a directly resolved node", providerRequests.Load())
	}
}

func TestProxyDoesNotInventNodeWhenProviderLookupFails(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/version":
					fmt.Fprint(w, `{"version":"v-test"}`)
				case "/connections":
					fmt.Fprint(w, `{"connections":[{}]}`)
				case "/proxies":
					fmt.Fprint(w, `{"proxies":{"Main":{"type":"Selector","now":"Automatic"},"Automatic":{"type":"URLTest","now":"Missing Exit"}}}`)
				case "/providers/proxies":
					if status == http.StatusOK {
						fmt.Fprint(w, `{"providers":{"Synthetic Provider":{"proxies":[{"name":"Other Exit","type":"Vless"}]}}}`)
						return
					}
					http.Error(w, "unavailable", status)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfg := proxyTestConfig(t, server.URL, "Main")
			got := cfg.proxy(context.Background())
			if got == nil {
				t.Fatal("proxy snapshot unavailable")
			}
			if got.Version != "v-test" || got.Node != "" || got.Connections == nil || *got.Connections != 1 {
				t.Fatalf("unexpected proxy snapshot: %+v", got)
			}
		})
	}
}
