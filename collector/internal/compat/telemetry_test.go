package compat

import (
	"encoding/json"
	"strings"
	"testing"

	"homelab-os/collector/internal/observe"
)

func float(v float64) *float64 { return &v }
func intv(v int) *int          { return &v }
func int64v(v int64) *int64    { return &v }
func uint64v(v uint64) *uint64 { return &v }
func boolv(v bool) *bool       { return &v }

func TestTelemetryMapsLiveDataWithoutFabricatingRateOrPortState(t *testing.T) {
	const (
		gatewayIP = "192.0.2.1"
		apIP      = "192.0.2.2"
		apMAC     = "02:00:00:00:00:22"
	)
	cfg := observe.Config{
		Gateway:    observe.Target{Address: gatewayIP},
		PingTarget: "198.51.100.10",
		Interfaces: struct {
			WAN      string `json:"wan"`
			Physical string `json:"physical"`
			LAN      string `json:"lan"`
			IPTV     string `json:"iptv"`
		}{WAN: "wan0", Physical: "port-wan", LAN: "port-lan", IPTV: "port-iptv"},
		Topology: []observe.Node{{
			ID:     "ap-main",
			Parent: "gateway",
			Name:   "示例接入点",
			Kind:   "ap",
			MAC:    apMAC,
		}},
		DockerSocket: "/synthetic/docker.sock",
	}
	state := observe.State{
		At:         1_700_000_000,
		WAN:        &observe.Rate{Up: 9, Down: 2, At: 1_700_000_000},
		Physical:   &observe.Rate{Up: 8, Down: 4, At: 1_700_000_000},
		LAN:        nil,
		GatewayMS:  float(1.5),
		InternetMS: float(4.2),
		Gateway: &observe.Health{
			CPU:           float(23),
			Load:          float(0.4),
			Temperature:   float(47),
			MemUsedBytes:  uint64v(512 * 1024 * 1024),
			MemTotalBytes: uint64v(2 * 1024 * 1024 * 1024),
		},
		AccessPoint: &observe.AccessPoint{
			At:       1_700_000_000,
			Address:  apIP,
			Hostname: "demo-ap",
			Model:    "ExampleAP",
			Radios: []observe.Radio{
				{Interface: "wlan0", SSID: "Lab-5G", Band: "5 GHz", Channel: 149, Clients: intv(1)},
				{Interface: "wlan1", SSID: "Lab-IoT", Band: "2.4 GHz", Channel: 6, Clients: intv(1)},
			},
		},
		WirelessOK: true,
		Clients: []observe.Client{
			{
				Wireless: true, Interface: "wlan0", MAC: "02:00:00:00:00:31", IP: "192.0.2.31",
				Hostname: "phone", Online: boolv(true), Band: "5 GHz",
				Signal: intv(-55), SNR: intv(30), Rx: float(866.7), Tx: float(433.3), ConnectedSec: int64v(120),
			},
			{
				Wireless: true, Interface: "wlan1", MAC: "02:00:00:00:00:32", IP: "192.0.2.32",
				Hostname: "sensor", Identified: true, Online: boolv(true), Band: "2.4 GHz",
				Signal: intv(-68), Rx: float(72.2), Tx: float(57.8),
			},
			{
				Wireless: false, MAC: apMAC, IP: apIP, Hostname: "ap-neighbor", Online: boolv(true),
			},
			{
				Wireless: false, MAC: "02:00:00:00:00:40", IP: "192.0.2.40",
				Hostname: "server", Online: boolv(true),
			},
			{
				Wireless: false, MAC: "02:00:00:00:00:41", IP: "192.0.2.41",
				Hostname: "lease-only", Online: nil,
			},
		},
		Containers: []observe.Container{{
			ID:   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Name: "web", Image: "example/web:1", State: "running", Memory: uint64v(128 * 1024 * 1024),
		}},
		Proxy: &observe.Proxy{
			Version:        "v1.2.3",
			Mode:           "Rule",
			Group:          "Main",
			Node:           "Node-A",
			Connections:    intv(1),
			FlowsTruncated: true,
			Proxies: map[string]observe.ProxyEntry{
				"Main":   {Name: "Main", Type: "Selector", Now: "Node-A", All: []string{"Node-A"}},
				"Node-A": {Name: "Node-A", Type: "Shadowsocks"},
			},
			Flows: []observe.ProxyFlow{{
				Source: "mihomo", Controllable: false, ID: "flow-1", SourceIP: "192.0.2.31",
				Host: "example.test", Port: intv(443), Network: "tcp", Rule: "Match",
				Egress: "Node-A", IsProxy: true, DownloadMB: 2, UploadMB: 1,
			}},
		},
	}

	got := Telemetry(state, cfg, Options{History: true})

	if got.Mode != "live" || got.Timestamp != 1_700_000_000_000 {
		t.Fatalf("unexpected envelope: %+v", got)
	}
	if len(got.WANRates) != 1 || got.WANRates[0] == nil ||
		got.WANRates[0].At != 1_700_000_000_000 ||
		got.WANRates[0].Up != 1_000_000 || got.WANRates[0].Down != 500_000 {
		t.Fatalf("physical WAN rate mapping mismatch: %#v", got.WANRates)
	}
	if got.System.CPUPercent == nil || *got.System.CPUPercent != 23 ||
		got.System.MemUsedGB == nil || *got.System.MemUsedGB != 0.5 ||
		got.System.MemTotalGB == nil || *got.System.MemTotalGB != 2 {
		t.Fatalf("gateway health mapping mismatch: %+v", got.System)
	}
	if got.System.WANOnline == nil || !*got.System.WANOnline ||
		got.System.WANLatency == nil || *got.System.WANLatency != 4.2 ||
		got.System.GatewayMS == nil || *got.System.GatewayMS != 1.5 {
		t.Fatalf("wan observation mapping mismatch: %+v", got.System)
	}

	if len(got.Ports) != 2 {
		t.Fatalf("ports=%+v", got.Ports)
	}
	wan := got.Ports[0]
	if wan.ID != "port-wan" || wan.Role != "WAN1" || !wan.RatesValid ||
		wan.RXMbps == nil || *wan.RXMbps != 4 || wan.TXMbps == nil || *wan.TXMbps != 8 {
		t.Fatalf("wan port mapping mismatch: %+v", wan)
	}
	lan := got.Ports[1]
	if lan.ID != "port-lan" || lan.Role != "LAN" || lan.RatesValid ||
		lan.RXMbps != nil || lan.TXMbps != nil || lan.Status != "unknown" {
		t.Fatalf("missing lan rate was fabricated: %+v", lan)
	}
	raw, err := json.Marshal(got.Ports)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"speedMbps"`, `"duplex"`, `"crcErrors"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("ports contain unmeasured field %s: %s", forbidden, raw)
		}
	}

	if len(got.APNodes) != 1 {
		t.Fatalf("ap nodes=%+v", got.APNodes)
	}
	ap := got.APNodes[0]
	if ap.ID != "ap-main" || ap.Name != "示例接入点" || ap.IP != apIP || ap.MAC != apMAC ||
		ap.Channel5G != "CH 149" || ap.Channel24G != "CH 6" ||
		ap.Clients5G == nil || *ap.Clients5G != 1 ||
		ap.Clients24G != nil ||
		ap.ClientsIoT == nil || *ap.ClientsIoT != 1 {
		t.Fatalf("ap mapping mismatch: %+v", ap)
	}

	byMAC := map[string]Client{}
	for _, client := range got.Clients {
		byMAC[client.MAC] = client
	}
	if len(byMAC) != 5 {
		t.Fatalf("expected all five observed clients, got %+v", got.Clients)
	}
	leaseOnly, ok := byMAC["02:00:00:00:00:41"]
	if !ok || leaseOnly.Online != nil {
		t.Fatalf("client with unknown online state was changed or omitted: %+v", leaseOnly)
	}
	phone := byMAC["02:00:00:00:00:31"]
	if phone.Online == nil || !*phone.Online ||
		phone.Band != "5g" || phone.UplinkNode != "ap-main" || phone.SSID != "Lab-5G" ||
		phone.LinkSpeedMbps == nil || *phone.LinkSpeedMbps != 866.7 ||
		phone.Hostname != "phone" || phone.Alias != "" {
		t.Fatalf("wireless client mapping mismatch: %+v", phone)
	}
	sensor := byMAC["02:00:00:00:00:32"]
	if sensor.Band != "iot" || sensor.Alias != "sensor" {
		t.Fatalf("iot alias mapping mismatch: %+v", sensor)
	}
	server := byMAC["02:00:00:00:00:40"]
	if server.Band != "wired" || server.UplinkNode != "router" || server.Interface != "port-lan" {
		t.Fatalf("wired client mapping mismatch: %+v", server)
	}
	apClient := byMAC[apMAC]
	if apClient.Model != "ExampleAP" || apClient.APNodeID != "ap-main" {
		t.Fatalf("ap client mapping mismatch: %+v", apClient)
	}
	clientsJSON, _ := json.Marshal(got.Clients)
	if strings.Contains(string(clientsJSON), `"rxMbps"`) || strings.Contains(string(clientsJSON), `"txMbps"`) {
		t.Fatalf("station link rates leaked into live throughput: %s", clientsJSON)
	}

	if len(got.Docker) != 1 || got.Docker[0].Status != "running" ||
		got.Docker[0].ID != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" ||
		!got.DockerAvailable ||
		got.Docker[0].MemMB == nil || *got.Docker[0].MemMB != 128 {
		t.Fatalf("docker mapping mismatch: %+v", got.Docker)
	}
	if got.Mihomo == nil || !got.Mihomo.Online || got.Mihomo.Mode != "rule" ||
		got.Mihomo.Node != "Node-A" || got.Mihomo.Selections["Main"] != "Node-A" ||
		len(got.Mihomo.Flows) != 1 || !got.Mihomo.FlowsTruncated ||
		got.Mihomo.ProxyRates == nil || len(got.Mihomo.ProxyRates) != 0 {
		t.Fatalf("proxy mapping mismatch: %+v", got.Mihomo)
	}
	allJSON, _ := json.Marshal(got)
	if strings.Contains(string(allJSON), "secret") || strings.Contains(string(allJSON), "password") {
		t.Fatalf("proxy secret-shaped field leaked: %s", allJSON)
	}
}

func TestInternalMemoryBytesDoNotChangeLegacyHealthJSON(t *testing.T) {
	encoded, err := json.Marshal(observe.Health{
		Memory:        float(25),
		MemUsedBytes:  uint64v(512 * 1024 * 1024),
		MemTotalBytes: uint64v(2 * 1024 * 1024 * 1024),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "memUsedBytes") || strings.Contains(string(encoded), "memTotalBytes") {
		t.Fatalf("compat-only byte counters changed legacy health JSON: %s", encoded)
	}
}

func TestRateSeriesKeepsGapsAndUsesExactBytePerSecondUnits(t *testing.T) {
	series := make([]*observe.Rate, 1201)
	series[0] = &observe.Rate{Up: 99, Down: 99, At: 1}
	series[1] = &observe.Rate{Up: 8, Down: 4, At: 2}
	series[1200] = nil

	recent := rateSeries(series, false)
	if len(recent) != defaultRatePoints || recent[len(recent)-1] != nil {
		t.Fatalf("recent series did not preserve tail and gap: len=%d tail=%#v", len(recent), recent[len(recent)-1])
	}
	history := rateSeries(series, true)
	if len(history) != maxRatePoints {
		t.Fatalf("history len=%d", len(history))
	}
	first := history[0]
	if first == nil || first.At != 2_000 || first.Up != 1_000_000 || first.Down != 500_000 {
		t.Fatalf("unit conversion mismatch: %#v", history[0])
	}
	if history[len(history)-1] != nil {
		t.Fatal("nil gap was filled")
	}
}

func TestWANOnlinePreservesMeasuredTriState(t *testing.T) {
	zero := 0.0
	online := Telemetry(observe.State{
		InternetOnline: boolv(true),
		InternetMS:     &zero,
	}, observe.Config{}, Options{})
	if online.System.WANOnline == nil || !*online.System.WANOnline {
		t.Fatalf("online probe did not preserve true state: %+v", online.System)
	}

	offline := Telemetry(observe.State{
		InternetOnline: boolv(false),
	}, observe.Config{}, Options{})
	if offline.System.WANOnline == nil || *offline.System.WANOnline {
		t.Fatalf("failed probe did not preserve false state: %+v", offline.System)
	}

	legacy := Telemetry(observe.State{
		InternetMS: &zero,
	}, observe.Config{}, Options{})
	if legacy.System.WANOnline == nil || !*legacy.System.WANOnline {
		t.Fatalf("a successful zero-latency probe should confirm WAN online: %+v", legacy.System)
	}

	countersOnly := Telemetry(observe.State{
		WAN: &observe.Rate{Up: zero, Down: zero, At: 1_700_000_000},
	}, observe.Config{}, Options{})
	if countersOnly.System.WANOnline != nil {
		t.Fatalf("interface counters alone fabricated WAN online state: %+v", countersOnly.System)
	}

	missing := Telemetry(observe.State{}, observe.Config{}, Options{})
	if missing.System.WANOnline != nil {
		t.Fatalf("missing probe fabricated WAN online state: %+v", missing.System)
	}
	raw, err := json.Marshal(missing.System)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"wanOnline":null`) {
		t.Fatalf("unknown WAN state was not explicit: %s", raw)
	}
}

func TestPhysicalWANAndAPCountsRequireMeasuredObservations(t *testing.T) {
	var cfg observe.Config
	cfg.Interfaces.Physical = "port-upstream"
	state := observe.State{
		Physical:   &observe.Rate{Up: 6, Down: 3, At: 1_700_000_000},
		WirelessOK: true,
		AccessPoint: &observe.AccessPoint{
			Address: "192.0.2.2",
			Model:   "ExampleAP",
		},
		Clients: []observe.Client{{
			Wireless: true, MAC: "02:00:00:00:00:31", IP: "192.0.2.31",
			Hostname: "phone", Online: boolv(true), Band: "5 GHz",
		}},
	}

	got := Telemetry(state, cfg, Options{})
	if len(got.Ports) != 1 || got.Ports[0].ID != "port-upstream" ||
		!got.Ports[0].RatesValid || got.Ports[0].RXMbps == nil || *got.Ports[0].RXMbps != 3 ||
		got.Ports[0].TXMbps == nil || *got.Ports[0].TXMbps != 6 {
		t.Fatalf("physical WAN was not mapped: %+v", got.Ports)
	}
	if len(got.APNodes) != 1 || got.APNodes[0].Clients5G != nil ||
		got.APNodes[0].Clients24G != nil || got.APNodes[0].ClientsIoT != nil {
		t.Fatalf("AP client counts were fabricated without measured radios: %+v", got.APNodes)
	}
}

func TestPhysicalWANDoesNotUseLogicalWANOrItsSeries(t *testing.T) {
	var cfg observe.Config
	cfg.Interfaces.WAN = "wan0"
	cfg.Interfaces.Physical = "port-wan"
	logical := &observe.Rate{Up: 9, Down: 2, At: 1_700_000_000}
	state := observe.State{
		WAN: logical,
		Series: []*observe.Rate{
			{Up: 1, Down: 1, At: 1_699_999_995},
			logical,
		},
	}

	got := Telemetry(state, cfg, Options{History: true})
	if len(got.Ports) != 1 || got.Ports[0].ID != "port-wan" ||
		got.Ports[0].RatesValid || got.Ports[0].RXMbps != nil || got.Ports[0].TXMbps != nil {
		t.Fatalf("logical WAN leaked into the physical port: %+v", got.Ports)
	}
	if len(got.WANRates) != 0 {
		t.Fatalf("logical WAN history leaked into the physical WAN chart: %+v", got.WANRates)
	}

	state.Physical = &observe.Rate{Up: 6, Down: 3, At: 1_700_000_005}
	got = Telemetry(state, cfg, Options{History: true})
	if len(got.Ports) != 1 || got.Ports[0].RXMbps == nil || *got.Ports[0].RXMbps != 3 ||
		got.Ports[0].TXMbps == nil || *got.Ports[0].TXMbps != 6 {
		t.Fatalf("physical WAN port mapping mismatch: %+v", got.Ports)
	}
	if len(got.WANRates) != 1 || got.WANRates[0] == nil ||
		got.WANRates[0].At != 1_700_000_005_000 ||
		got.WANRates[0].Up != 750_000 || got.WANRates[0].Down != 375_000 {
		t.Fatalf("physical WAN chart mixed in logical history: %+v", got.WANRates)
	}

	state.PhysicalSeries = []*observe.Rate{
		{Up: 2, Down: 1, At: 1_700_000_000},
		{Up: 6, Down: 3, At: 1_700_000_005},
	}
	got = Telemetry(state, cfg, Options{History: true})
	if len(got.WANRates) != 2 || got.WANRates[0] == nil || got.WANRates[1] == nil ||
		got.WANRates[0].Up != 250_000 || got.WANRates[0].Down != 125_000 ||
		got.WANRates[1].Up != 750_000 || got.WANRates[1].Down != 375_000 {
		t.Fatalf("independent physical WAN history mismatch: %+v", got.WANRates)
	}

	// Older configurations that do not name a physical interface retain the
	// logical WAN mapping.
	cfg.Interfaces.Physical = ""
	got = Telemetry(state, cfg, Options{History: true})
	if len(got.Ports) != 1 || got.Ports[0].ID != "wan0" ||
		!got.Ports[0].RatesValid || len(got.WANRates) != 2 {
		t.Fatalf("legacy logical WAN configuration did not remain compatible: ports=%+v rates=%+v", got.Ports, got.WANRates)
	}
}

func TestMissingObservationsStayMissing(t *testing.T) {
	got := Telemetry(observe.State{}, observe.Config{}, Options{})
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["mihomo"] != nil {
		t.Fatalf("proxy fabricated: %#v", decoded["mihomo"])
	}
	if _, exists := decoded["timestamp"]; exists {
		t.Fatalf("zero observation timestamp became a fabricated epoch value: %s", raw)
	}
	if got.DockerAvailable || decoded["dockerAvailable"] != false {
		t.Fatalf("missing Docker observation was marked available: %s", raw)
	}
	if len(got.Ports) != 0 || len(got.Clients) != 0 || len(got.APNodes) != 0 ||
		len(got.Docker) != 0 || len(got.Disks) != 0 || len(got.WANRates) != 0 {
		t.Fatalf("empty state fabricated values: %+v", got)
	}
	if decoded["wanRates"] == nil || decoded["clients"] == nil || decoded["apNodes"] == nil || decoded["docker"] == nil {
		t.Fatalf("empty collections should encode as arrays: %s", raw)
	}
	for _, forbidden := range []string{`"rxMbps"`, `"txMbps"`, `"speedMbps"`, `"crcErrors"`, `"duplex"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("missing observation emitted %s: %s", forbidden, raw)
		}
	}
}

func TestClientsPreserveOnlineTriState(t *testing.T) {
	state := observe.State{Clients: []observe.Client{
		{MAC: "02:00:00:00:00:51", IP: "192.0.2.51", Online: boolv(true)},
		{MAC: "02:00:00:00:00:52", IP: "192.0.2.52", Online: boolv(false)},
		{MAC: "02:00:00:00:00:53", IP: "192.0.2.53", Online: nil},
	}}
	got := Telemetry(state, observe.Config{}, Options{})
	if len(got.Clients) != 3 {
		t.Fatalf("online tri-state clients were dropped: %+v", got.Clients)
	}
	raw, err := json.Marshal(got.Clients)
	if err != nil {
		t.Fatal(err)
	}
	var encoded []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &encoded); err != nil {
		t.Fatal(err)
	}
	online := map[string]string{}
	for _, item := range encoded {
		var mac string
		if err := json.Unmarshal(item["mac"], &mac); err != nil {
			t.Fatal(err)
		}
		value, exists := item["online"]
		if !exists {
			t.Fatalf("client %s omitted online state", mac)
		}
		online[mac] = string(value)
	}
	if online["02:00:00:00:00:51"] != "true" ||
		online["02:00:00:00:00:52"] != "false" ||
		online["02:00:00:00:00:53"] != "null" {
		t.Fatalf("client online states changed: %#v", online)
	}
}

func TestDockerAvailabilityAndUnmeasuredFields(t *testing.T) {
	cfg := observe.Config{DockerSocket: "/synthetic/docker.sock"}
	empty := []observe.Container{}
	if got := Telemetry(observe.State{Containers: empty}, observe.Config{}, Options{}); got.DockerAvailable {
		t.Fatal("Docker was marked available without a configured socket")
	}
	if got := Telemetry(observe.State{}, cfg, Options{}); got.DockerAvailable {
		t.Fatal("failed Docker observation was marked available")
	}
	if got := Telemetry(observe.State{Containers: empty}, cfg, Options{}); !got.DockerAvailable || len(got.Docker) != 0 {
		t.Fatalf("successful empty Docker observation was not preserved: %+v", got)
	}

	state := observe.State{Containers: []observe.Container{
		{Name: "mystery", Image: "example/mystery:1", State: "invented"},
		{ID: "container-id", Name: "worker", Image: "example/worker:1", State: "restarting"},
	}}
	got := Telemetry(state, cfg, Options{})
	if !got.DockerAvailable || len(got.Docker) != 2 {
		t.Fatalf("Docker mapping unavailable: %+v", got)
	}
	if got.Docker[0].ID != "" || got.Docker[0].Status != "unknown" ||
		got.Docker[1].ID != "container-id" || got.Docker[1].Status != "restarting" {
		t.Fatalf("Docker identity or state was fabricated: %+v", got.Docker)
	}
	for _, status := range []string{"running", "restarting", "paused", "exited", "dead", "created", "stopped"} {
		if containerStatus(status) != status {
			t.Fatalf("Docker status %q was lost", status)
		}
	}
	raw, err := json.Marshal(got.Docker[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{`"id"`, `"stack"`, `"uptime"`, `"ports"`, `"network"`, `"volumes"`} {
		if strings.Contains(string(raw), absent) {
			t.Fatalf("unmeasured Docker field %s was emitted: %s", absent, raw)
		}
	}
}

func TestAPCountsPreserveMeasuredZeroAndIgnoreUnmeasuredBands(t *testing.T) {
	state := observe.State{AccessPoint: &observe.AccessPoint{
		Address: "192.0.2.2",
		Radios: []observe.Radio{
			{Interface: "wlan0", Band: "5 GHz", Clients: intv(0)},
			{Interface: "wlan1", Band: "2.4 GHz"},
		},
	}}
	got := Telemetry(state, observe.Config{}, Options{})
	if len(got.APNodes) != 1 {
		t.Fatalf("AP missing: %+v", got.APNodes)
	}
	ap := got.APNodes[0]
	if ap.Clients5G == nil || *ap.Clients5G != 0 ||
		ap.Clients24G != nil || ap.ClientsIoT != nil {
		t.Fatalf("AP measured zero or missing category mismatch: %+v", ap)
	}
}

func TestProxyRatesUseBytePerSecondUnitsAndKeepGaps(t *testing.T) {
	series := make([]*observe.Rate, 1201)
	series[0] = &observe.Rate{Up: 99, Down: 99, At: 1}
	series[1] = &observe.Rate{Up: 2048, Down: 4096, At: 2}
	series[1200] = nil

	recent := proxyRateSeries(series, false)
	if len(recent) != defaultRatePoints || recent[len(recent)-1] != nil {
		t.Fatalf("recent proxy rates did not preserve tail and gap: len=%d tail=%#v", len(recent), recent[len(recent)-1])
	}
	history := proxyRateSeries(series, true)
	if len(history) != maxRatePoints {
		t.Fatalf("proxy history len=%d", len(history))
	}
	first := history[0]
	if first == nil || first.At != 2_000 || first.Up != 2048 || first.Down != 4096 {
		t.Fatalf("proxy byte-per-second mapping mismatch: %#v", history[0])
	}
	if history[len(history)-1] != nil {
		t.Fatal("proxy nil gap was filled")
	}

	state := observe.State{Proxy: &observe.Proxy{Rates: series}}
	full := Telemetry(state, observe.Config{}, Options{History: true})
	compact := Telemetry(state, observe.Config{}, Options{Compact: true})
	if full.Mihomo == nil || compact.Mihomo == nil {
		t.Fatalf("proxy mapping missing: full=%+v compact=%+v", full.Mihomo, compact.Mihomo)
	}
	if len(full.Mihomo.ProxyRates) != maxRatePoints || len(compact.Mihomo.ProxyRates) != defaultRatePoints {
		t.Fatalf("proxy rate history limits mismatch: full=%d compact=%d", len(full.Mihomo.ProxyRates), len(compact.Mihomo.ProxyRates))
	}
}

func TestProxySelectionsPreserveChainsAndCompactOmitsDetails(t *testing.T) {
	state := observe.State{
		Proxy: &observe.Proxy{
			Version:        "v-test",
			Mode:           "rule",
			Group:          "Entry",
			Node:           "Exit",
			Connections:    intv(1),
			Selection:      []string{"Entry", "Auto", "Exit"},
			FlowsTruncated: true,
			Proxies: map[string]observe.ProxyEntry{
				"Entry": {Name: "Entry", Type: "Selector", Now: "Auto", All: []string{"Auto"}},
				"Auto":  {Name: "Auto", Type: "URLTest", Now: "Exit", All: []string{"Exit"}},
				"Exit":  {Name: "Exit", Type: "Shadowsocks"},
			},
			Flows: []observe.ProxyFlow{{ID: "flow-1", Source: "mihomo", Host: "example.test"}},
		},
	}

	full := Telemetry(state, observe.Config{}, Options{})
	if full.Mihomo == nil || full.Mihomo.Selections["Entry"] != "Auto" ||
		full.Mihomo.Selections["Auto"] != "Exit" {
		t.Fatalf("proxy selection chain was flattened or lost: %+v", full.Mihomo)
	}
	if len(full.Mihomo.Proxies) != 3 || len(full.Mihomo.Flows) != 1 || !full.Mihomo.FlowsTruncated {
		t.Fatalf("full payload omitted proxy details: %+v", full.Mihomo)
	}

	compact := Telemetry(state, observe.Config{}, Options{Compact: true})
	if compact.Mihomo == nil || !compact.Mihomo.Online || !compact.Compact ||
		compact.Mihomo.Proxies != nil || compact.Mihomo.Flows != nil || !compact.Mihomo.FlowsTruncated {
		t.Fatalf("compact payload did not trim heavy proxy details: %+v", compact)
	}
	if compact.Mihomo.Selections["Entry"] != "Auto" || compact.Mihomo.Selections["Auto"] != "Exit" {
		t.Fatalf("compact payload lost the real selection chain: %+v", compact.Mihomo)
	}
}

func TestSensitiveConfigurationAndProxyFieldsAreNotForwarded(t *testing.T) {
	var cfg observe.Config
	cfg.Gateway.Address = "192.0.2.1"
	cfg.Gateway.IdentityFile = "/synthetic/private/gateway-key"
	cfg.Gateway.KnownHostsFile = "/synthetic/private/known-hosts"
	cfg.AccessPoint.Address = "192.0.2.2"
	cfg.AccessPoint.IdentityFile = "/synthetic/private/ap-key"
	cfg.OpenClash.URL = "http://192.0.2.254:9090"
	cfg.OpenClash.SecretFile = "/synthetic/private/proxy-token-file"
	cfg.DockerSocket = "/synthetic/private/docker.sock"
	cfg.PlaylistURL = "http://192.0.2.254/private-playlist.m3u"

	const rawProxy = `{
		"version":"v-test",
		"mode":"rule",
		"server":"203.0.113.9",
		"secret":"fixture-api-secret",
		"password":"fixture-password",
		"uuid":"fixture-uuid",
		"proxies":{
			"Main":{
				"name":"Main",
				"type":"Selector",
				"now":"Exit",
				"server":"203.0.113.9",
				"uuid":"fixture-uuid",
				"sni":"fixture-sni",
				"ws-opts":{"headers":{"Authorization":"fixture-auth-header"}}
			}
		}
	}`
	var proxy observe.Proxy
	if err := json.Unmarshal([]byte(rawProxy), &proxy); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(Telemetry(observe.State{Proxy: &proxy}, cfg, Options{}))
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, forbidden := range []string{
		"synthetic/private",
		"192.0.2.254",
		"private-playlist",
		"203.0.113.9",
		"fixture-api-secret",
		"fixture-password",
		"fixture-uuid",
		"fixture-sni",
		"fixture-auth-header",
		`"secret"`,
		`"password"`,
		`"uuid"`,
		`"sni"`,
		`"ws-opts"`,
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("sensitive field or value %q was forwarded: %s", forbidden, body)
		}
	}
}

func TestAccessPointNeedsAUniqueTopologyMatch(t *testing.T) {
	cfg := observe.Config{Topology: []observe.Node{
		{ID: "ap-one", Name: "一号 AP", Kind: "ap", MAC: "02:00:00:00:00:11"},
		{ID: "ap-two", Name: "二号 AP", Kind: "ap", MAC: "02:00:00:00:00:12"},
	}}
	state := observe.State{AccessPoint: &observe.AccessPoint{Address: "192.0.2.2", Model: "ExampleAP"}}
	got := Telemetry(state, cfg, Options{})
	if len(got.APNodes) != 1 || got.APNodes[0].ID != "ap" {
		t.Fatalf("ambiguous topology was guessed: %+v", got.APNodes)
	}

	cfg.Topology = cfg.Topology[:1]
	state.Clients = []observe.Client{{
		MAC: "02:00:00:00:00:99", IP: "192.0.2.2", Online: boolv(true),
	}}
	got = Telemetry(state, cfg, Options{})
	if len(got.APNodes) != 1 || got.APNodes[0].ID != "ap:02:00:00:00:00:99" ||
		got.APNodes[0].MAC != "02:00:00:00:00:99" {
		t.Fatalf("contradictory observed MAC was associated with topology: %+v", got.APNodes)
	}

	cfg.Topology = []observe.Node{
		{ID: "ap-one", Name: "一号 AP", Kind: "ap", MAC: "02:00:00:00:00:11"},
		{ID: "ap-dup", Name: "重复 AP", Kind: "ap", MAC: "02:00:00:00:00:11"},
	}
	state.Clients = []observe.Client{{
		MAC: "02:00:00:00:00:11", IP: "192.0.2.2", Online: boolv(true),
	}}
	got = Telemetry(state, cfg, Options{})
	if len(got.APNodes) != 1 || got.APNodes[0].ID != "ap:02:00:00:00:00:11" {
		t.Fatalf("duplicate topology MAC was matched by position: %+v", got.APNodes)
	}
}

func TestDuplicateAccessPointIPDoesNotAssociateTopology(t *testing.T) {
	cfg := observe.Config{Topology: []observe.Node{{
		ID: "ap-one", Name: "一号 AP", Kind: "ap", MAC: "02:00:00:00:00:11",
	}}}
	state := observe.State{
		AccessPoint: &observe.AccessPoint{Address: "192.0.2.2", Model: "ExampleAP"},
		Clients: []observe.Client{
			{MAC: "02:00:00:00:00:11", IP: "192.0.2.2", Online: nil},
			{MAC: "02:00:00:00:00:99", IP: "192.0.2.2", Online: boolv(false)},
		},
	}
	got := Telemetry(state, cfg, Options{})
	if len(got.APNodes) != 1 || got.APNodes[0].ID != "ap" || got.APNodes[0].MAC != "" {
		t.Fatalf("conflicting management IP was associated with topology: %+v", got.APNodes)
	}
	for _, client := range got.Clients {
		if client.APNodeID != "" {
			t.Fatalf("conflicting management IP linked a client to the AP: %+v", client)
		}
	}
}

func TestRadiosAndPingsOmitUnknownFields(t *testing.T) {
	if empty := Radios(nil); empty["ok"] != false || len(empty["radios"].([]any)) != 0 {
		t.Fatalf("missing AP fabricated radio availability: %#v", empty)
	}

	ap := &observe.AccessPoint{
		At:     1_700_000_000,
		Model:  "ExampleAP",
		Radios: []observe.Radio{{Interface: "wlan0", SSID: "Lab", Band: "5 GHz", Channel: 149, FrequencyMHz: 5745, MaxRateMbps: float(2402)}},
	}
	radios := Radios(ap)
	if radios["ok"] != true {
		t.Fatalf("measured radios were marked unavailable: %#v", radios)
	}
	list, ok := radios["radios"].([]map[string]any)
	if !ok || len(list) != 1 {
		t.Fatalf("radios=%#v", radios)
	}
	for _, absent := range []string{"widthMhz", "txPowerDbm", "noiseFloorDbm", "clientsCount", "coChannelExternal"} {
		if _, exists := list[0][absent]; exists {
			t.Fatalf("missing radio field %q was fabricated: %#v", absent, list[0])
		}
	}
	if list[0]["freqGhz"] != "5.745 GHz" || list[0]["maxRateMbps"] != float64(2402) {
		t.Fatalf("radio observation mismatch: %#v", list[0])
	}

	cfg := observe.Config{Gateway: observe.Target{Address: "192.0.2.1"}, PingTarget: "198.51.100.10"}
	overview := OverviewPings(observe.State{}, cfg)
	pings, ok := overview["pings"].([]map[string]any)
	if !ok || len(pings) != 2 {
		t.Fatalf("pings=%#v", overview["pings"])
	}
	for _, item := range pings {
		if _, exists := item["latencyMs"]; exists {
			t.Fatalf("unattempted or failed ping gained a latency: %#v", item)
		}
	}

	overview = OverviewPings(observe.State{GatewayMS: float(1.2), InternetMS: float(8.4)}, cfg)
	pings = overview["pings"].([]map[string]any)
	if pings[0]["id"] != "gateway" || pings[0]["latencyMs"] != 1.2 ||
		pings[1]["id"] != "internet" || pings[1]["latencyMs"] != 8.4 {
		t.Fatalf("real ping observations were not mapped: %#v", pings)
	}
}

func TestNetifdAndReachabilityStaySeparate(t *testing.T) {
	state := observe.State{WANProbed: true, InternetOnline: boolv(true), InternetMS: float(3)}
	if got := system(state, observe.Config{}); got.WANOnline != nil || got.InternetOnline == nil || !*got.InternetOnline {
		t.Fatal("ping was substituted for netifd")
	}
	state.WANStatus = &observe.WANStatus{Protocol: "dhcp", Up: false}
	if got := system(state, observe.Config{}); got.WANOnline == nil || *got.WANOnline || got.WANProtocol != "dhcp" {
		t.Fatal("explicit offline indication lost")
	}
}
