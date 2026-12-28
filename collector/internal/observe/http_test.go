package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const syntheticOpenClashToken = "fixture-auth-token"

func proxyTestConfig(t *testing.T, tlsURL, group string) Config {
	t.Helper()
	secret := filepath.Join(t.TempDir(), "openclash-secret")
	if err := os.WriteFile(secret, []byte(syntheticOpenClashToken+"\n"), 0600); err != nil {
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
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+syntheticOpenClashToken {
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

func TestProxySnapshotMapsOnlyReadableFields(t *testing.T) {
	var providerRequests atomic.Int32
	var authFailures atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+syntheticOpenClashToken {
			authFailures.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"version":"v-test","meta":true}`)
		case "/configs":
			fmt.Fprint(w, `{"mode":"Rule","mixed-port":7890}`)
		case "/connections":
			fmt.Fprint(w, `{"connections":[
				{
					"id":"flow-1",
					"metadata":{
						"network":"tcp",
						"sourceIP":"192.0.2.10",
						"destinationIP":"198.51.100.20",
						"destinationPort":"443",
						"host":"synthetic.example",
						"processPath":"/secret/process",
						"dnsMode":"fake-ip"
					},
					"upload":1048576,
					"download":2097152,
					"start":"2026-01-02T03:04:05Z",
					"chains":["Provider Exit","Main","GLOBAL"],
					"rule":"Domain",
					"rulePayload":"synthetic.example"
				},
				{
					"id":"flow-2",
					"metadata":{
						"network":"udp",
						"sourceIP":"192.0.2.11",
						"destinationIP":"198.51.100.8",
						"destinationPort":53
					},
					"upload":1024,
					"download":2048,
					"start":"1767323045",
					"chains":["DIRECT","Direct","GLOBAL"],
					"rule":"IP-CIDR",
					"rulePayload":"198.51.100.0/24"
				},
				{
					"id":"flow-3",
					"metadata":{
						"sourceIP":"192.0.2.12",
						"destinationIP":"198.51.100.9"
					},
					"upload":128,
					"download":256,
					"start":"2026-01-02T03:04:05Z",
					"chains":["REJECT"]
				}
			]}`)
		case "/proxies":
			fmt.Fprint(w, `{"proxies":{
				"GLOBAL":{"type":"Selector","now":"Main","all":["Main","DIRECT"],"hidden":true},
				"Main":{"type":"Selector","now":"Automatic","all":["Automatic","Provider Exit","DIRECT"]},
				"Automatic":{"type":"URLTest","now":"Provider Exit","all":["Provider Exit","Other Exit"],"history":[{"time":"2026-01-02T03:00:00Z","delay":0},{"time":"2026-01-02T03:01:00Z","delay":42}]},
				"DIRECT":{"type":"Direct"},
				"Local Secret Placeholder":{"type":"Vless","server":"server.internal","pass\u0077ord":"fixture-provider-password","uuid":"fixture-provider-uuid"}
			}}`)
		case "/providers/proxies":
			providerRequests.Add(1)
			fmt.Fprint(w, `{"providers":{"Synthetic Provider":{"proxies":[
				{"name":"Provider Exit","type":"Vless","server":"server.internal","pass\u0077ord":"fixture-provider-password","uuid":"fixture-provider-uuid","sni":"fixture-provider-sni","history":[{"time":"2026-01-02T03:01:00Z","delay":37}]},
				{"name":"Other Exit","type":"Trojan","server":"server.internal","pass\u0077ord":"fixture-provider-password","uuid":"fixture-provider-uuid","history":[{"time":"2026-01-02T03:01:00Z","delay":0}]}
			]}}}`)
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
	if got.Version != "v-test" || got.Mode != "rule" || got.Group != "Main" || got.Node != "Provider Exit" {
		t.Fatalf("unexpected proxy header: %+v", got)
	}
	if len(got.Selection) != 2 || got.Selection[0] != "Main" || got.Selection[1] != "Automatic" {
		t.Fatalf("unexpected selection chain: %#v", got.Selection)
	}
	if got.Connections == nil || *got.Connections != 3 || len(got.Flows) != 3 {
		t.Fatalf("unexpected connection snapshot: count=%v flows=%d", got.Connections, len(got.Flows))
	}
	if got.snapshot == nil || len(got.snapshot.connections) != 3 || got.snapshot.at.IsZero() {
		t.Fatalf("connection counters were not captured: %+v", got.snapshot)
	}
	if !got.snapshot.connections["flow-1"].isProxy ||
		got.snapshot.connections["flow-2"].isProxy ||
		got.snapshot.connections["flow-3"].isProxy {
		t.Fatalf("connection proxy attribution mismatch: %+v", got.snapshot.connections)
	}
	if got.FlowsTruncated {
		t.Fatal("small connection list marked truncated")
	}
	if got.Proxies["GLOBAL"].Hidden != true || len(got.Proxies["GLOBAL"].All) != 2 {
		t.Fatalf("GLOBAL group was not preserved: %+v", got.Proxies["GLOBAL"])
	}
	history := got.Proxies["Automatic"].History
	if len(history) != 2 || history[0].Delay == nil || *history[0].Delay != 0 ||
		history[1].Delay == nil || *history[1].Delay != 42 {
		t.Fatalf("history delays were not preserved: %#v", history)
	}
	if got.Proxies["Provider Exit"].Type != "Vless" || got.Proxies["Other Exit"].Type != "Trojan" {
		t.Fatalf("provider nodes were not merged: %#v", got.Proxies)
	}
	if got.Proxies["Other Exit"].History[0].Delay == nil || *got.Proxies["Other Exit"].History[0].Delay != 0 {
		t.Fatalf("zero provider delay was not preserved: %#v", got.Proxies["Other Exit"].History)
	}

	proxyFlow := got.Flows[0]
	if proxyFlow.Source != "mihomo" || proxyFlow.Controllable ||
		proxyFlow.ID != "flow-1" || proxyFlow.Time != "01/02 11:04:05" ||
		proxyFlow.SourceIP != "192.0.2.10" || proxyFlow.Host != "synthetic.example" ||
		proxyFlow.Port == nil || *proxyFlow.Port != 443 || proxyFlow.Network != "tcp" ||
		proxyFlow.Rule != "Domain" || proxyFlow.RulePayload != "synthetic.example" ||
		proxyFlow.Egress != "Provider Exit" || !proxyFlow.IsProxy ||
		proxyFlow.DownloadMB != 2 || proxyFlow.UploadMB != 1 {
		t.Fatalf("unexpected proxied flow: %+v", proxyFlow)
	}
	directFlow := got.Flows[1]
	if directFlow.Host != "198.51.100.8" || directFlow.Port == nil || *directFlow.Port != 53 ||
		directFlow.Time != "01/02 11:04:05" ||
		directFlow.Network != "udp" || directFlow.Egress != "DIRECT" || directFlow.IsProxy {
		t.Fatalf("unexpected direct flow: %+v", directFlow)
	}
	rejectedFlow := got.Flows[2]
	if rejectedFlow.Port != nil || rejectedFlow.Network != "" ||
		rejectedFlow.Time != "01/02 11:04:05" ||
		rejectedFlow.Egress != "REJECT" || rejectedFlow.IsProxy {
		t.Fatalf("unexpected rejected flow: %+v", rejectedFlow)
	}

	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, secret := range []string{syntheticOpenClashToken, "server.internal", "sni.internal", "fixture-provider-password", "fixture-provider-uuid", "fixture-provider-sni", "/secret/process", "fake-ip"} {
		if strings.Contains(body, secret) {
			t.Errorf("proxy snapshot leaked ignored field %q", secret)
		}
	}
	for _, fabricated := range []string{`"port":0`, `"network":""`} {
		if strings.Contains(body, fabricated) {
			t.Fatalf("unknown flow field was fabricated as %s: %s", fabricated, body)
		}
	}
	if providerRequests.Load() != 1 || authFailures.Load() != 0 {
		t.Fatalf("provider requests = %d, auth failures = %d", providerRequests.Load(), authFailures.Load())
	}
}

func TestProxyLoadsProvidersWhenGroupNeedsTheirNodes(t *testing.T) {
	var providerRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"version":"v-test"}`)
		case "/connections":
			fmt.Fprint(w, `{"connections":[]}`)
		case "/proxies":
			fmt.Fprint(w, `{"proxies":{
				"Main":{"type":"Selector","now":"Local Exit","all":["Local Exit","Provider Exit"]},
				"Local Exit":{"type":"Vless"}
			}}`)
		case "/providers/proxies":
			providerRequests.Add(1)
			fmt.Fprint(w, `{"providers":{"Synthetic Provider":{"proxies":[{"name":"Provider Exit","type":"Trojan"}]}}}`)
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
	if providerRequests.Load() != 1 {
		t.Fatalf("provider requests = %d, want 1", providerRequests.Load())
	}
	if got.Proxies["Provider Exit"].Type != "Trojan" {
		t.Fatalf("provider node missing from group options: %#v", got.Proxies)
	}
}

func TestProxyFlowsStayBounded(t *testing.T) {
	raw := make([]rawProxyConnection, maxProxyFlows+2)
	for i := range raw {
		raw[i].Upload, raw[i].Download = new(uint64), new(uint64)
		raw[i].ID = fmt.Sprintf("flow-%d", i)
		raw[i].Chains = []string{"DIRECT"}
	}
	flows, truncated := proxyFlows(raw)
	if !truncated || len(flows) != maxProxyFlows {
		t.Fatalf("flows = %d, truncated = %v", len(flows), truncated)
	}
}
