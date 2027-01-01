// Package compat converts the collector's compact observations into the
// read-only payloads consumed by the original HomeLab UI.
package compat

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"homelab-os/collector/internal/observe"
	"homelab-os/collector/internal/traffic"
)

const (
	defaultRatePoints = 60
	maxRatePoints     = 1200
	bytesPerGiB       = 1024 * 1024 * 1024
)

// Options controls the optional fields in a live telemetry reply.
type Options struct {
	Compact bool
	History bool
}

type RateSample struct {
	At   int64   `json:"at"`
	Up   float64 `json:"up"`
	Down float64 `json:"down"`
}

type WANAddress struct {
	IPv6Prefix string `json:"ipv6Prefix,omitempty"`
	Redials    *int   `json:"redials,omitempty"`
}

type System struct {
	WANIP          string      `json:"wanIp,omitempty"`
	WANProtocol    string      `json:"wanProtocol,omitempty"`
	WANAddress     *WANAddress `json:"wanAddress,omitempty"`
	InternetOnline *bool       `json:"internetOnline,omitempty"`
	Host           string      `json:"host"`
	OSVersion      string      `json:"osVersion"`
	CPUPercent     *float64    `json:"cpuPct,omitempty"`
	MemUsedGB      *float64    `json:"memUsedGb,omitempty"`
	MemTotalGB     *float64    `json:"memTotalGb,omitempty"`
	TemperatureC   *float64    `json:"tempC,omitempty"`
	Load1          *float64    `json:"load1,omitempty"`
	LANIP          string      `json:"lanIp,omitempty"`
	WANOnline      *bool       `json:"wanOnline"`
	WANLatency     *float64    `json:"wanLatencyMs,omitempty"`
	GatewayMS      *float64    `json:"gatewayMs,omitempty"`
	LineMonitoring bool        `json:"lineMonitoring,omitempty"`
}

// Port carries only observed interface rates. Negotiated link speed,
// duplex and CRC counters are omitted because these sources do not measure
// them; callers must render missing values as unknown rather than zero.
type Port struct {
	ID         string   `json:"id"`
	Role       string   `json:"role"`
	Label      string   `json:"label"`
	Status     string   `json:"status,omitempty"`
	Zone       string   `json:"zone"`
	VLANLabel  string   `json:"vlanLabel,omitempty"`
	RXMbps     *float64 `json:"rxMbps,omitempty"`
	TXMbps     *float64 `json:"txMbps,omitempty"`
	RatesValid bool     `json:"ratesValid"`
}

type APNode struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Model          string   `json:"model,omitempty"`
	IP             string   `json:"ip,omitempty"`
	MAC            string   `json:"mac,omitempty"`
	Channel5G      string   `json:"channel5g,omitempty"`
	Channel24G     string   `json:"channel24g,omitempty"`
	Clients5G      *int     `json:"clients5g,omitempty"`
	Clients24G     *int     `json:"clients24g,omitempty"`
	ClientsIoT     *int     `json:"clientsIot,omitempty"`
	Online         bool     `json:"online"`
	BackhaulSpeed  *float64 `json:"backhaulSpeedMbps,omitempty"`
	BackhaulSignal *float64 `json:"backhaulSignalDbm,omitempty"`
}

type ClientRates struct {
	Recent    *traffic.ClientRate `json:"recent,omitempty"`
	OpenClash *traffic.ClientRate `json:"openClash,omitempty"`
}

type Client struct {
	Rates         ClientRates `json:"rates"`
	MAC           string      `json:"mac"`
	IP            string      `json:"ip"`
	Hostname      string      `json:"hostname"`
	Alias         string      `json:"alias,omitempty"`
	Model         string      `json:"model,omitempty"`
	Online        *bool       `json:"online"`
	Interface     string      `json:"iface,omitempty"`
	Band          string      `json:"band,omitempty"`
	SSID          string      `json:"ssid,omitempty"`
	UplinkNode    string      `json:"uplinkNode,omitempty"`
	APNodeID      string      `json:"apNodeId,omitempty"`
	SignalDbm     *int        `json:"signalDbm,omitempty"`
	SNR           *int        `json:"snr,omitempty"`
	LinkSpeedMbps *float64    `json:"linkSpeedMbps,omitempty"`
	UptimeSec     *int64      `json:"uptimeSec,omitempty"`
}

type Docker struct {
	CPU     *float64 `json:"cpuPct,omitempty"`
	Limit   *float64 `json:"memLimitMb,omitempty"`
	Up      *float64 `json:"upBps,omitempty"`
	Down    *float64 `json:"downBps,omitempty"`
	Link    string   `json:"webUrl,omitempty"`
	ID      string   `json:"id,omitempty"`
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	Stack   string   `json:"stack,omitempty"`
	Status  string   `json:"status"`
	Uptime  string   `json:"uptime,omitempty"`
	Ports   string   `json:"ports,omitempty"`
	Network string   `json:"network,omitempty"`
	Volumes []string `json:"volumes,omitempty"`
	MemMB   *float64 `json:"memMb,omitempty"`
}

type Mihomo struct {
	Online         bool                          `json:"online"`
	Version        string                        `json:"version,omitempty"`
	Mode           string                        `json:"mode,omitempty"`
	Group          string                        `json:"group,omitempty"`
	Node           string                        `json:"node,omitempty"`
	Connections    *int                          `json:"connections,omitempty"`
	Proxies        map[string]observe.ProxyEntry `json:"proxies,omitempty"`
	Selections     map[string]string             `json:"selections,omitempty"`
	Flows          []observe.ProxyFlow           `json:"flows,omitempty"`
	ProxyRates     []*RateSample                 `json:"proxyRates"`
	FlowsTruncated bool                          `json:"flowsTruncated,omitempty"`
}

type TelemetryPayload struct {
	WANHours        []observe.WANHour               `json:"wanHours,omitempty"`
	ClientRatesAt   int64                           `json:"clientRatesAt,omitempty"`
	Sources         map[string]observe.SourceStatus `json:"sources,omitempty"`
	Mode            string                          `json:"mode"`
	Compact         bool                            `json:"compact,omitempty"`
	Timestamp       int64                           `json:"timestamp,omitempty"`
	WANRates        []*RateSample                   `json:"wanRates"`
	System          System                          `json:"system"`
	Ports           []Port                          `json:"ports"`
	APNodes         []APNode                        `json:"apNodes"`
	Clients         []Client                        `json:"clients"`
	Host            *observe.HostStatus             `json:"server,omitempty"`
	Docker          []Docker                        `json:"docker"`
	DockerAvailable bool                            `json:"dockerAvailable"`
	Disks           []any                           `json:"disks"`
	Mihomo          *Mihomo                         `json:"mihomo,omitempty"`
}

// Telemetry maps the collector state onto the original UI's live payload.
// It never manufactures throughput, negotiated link state, proxy attribution
// or historical values that the collector did not observe.
func Telemetry(state observe.State, cfg observe.Config, opt Options) TelemetryPayload {
	timestamp := int64(0)
	if state.At > 0 {
		timestamp = state.At * 1000
	}
	payload := TelemetryPayload{
		WANHours:  state.WANHours,
		Sources:   state.Sources,
		Mode:      "live",
		Compact:   opt.Compact,
		Timestamp: timestamp,
		WANRates:  wanRateSeries(state, cfg, opt.History),
		System:    system(state, cfg),
		Ports:     ports(state, cfg),
		APNodes:   []APNode{},
		Clients:   []Client{},
		Host:      state.Host, Docker: docker(state.Containers),
		DockerAvailable: (cfg.DockerSocket != "" || cfg.DockerFeed != "") && state.Containers != nil,
		Disks:           []any{},
	}

	apID, apName, apMAC, apClientMAC := accessPointIdentity(state, cfg)
	if state.AccessPoint != nil {
		payload.APNodes = append(payload.APNodes, accessPointNode(state, apID, apName, apMAC))
	}

	radios := buildRadioMap(state)
	for _, client := range state.Clients {
		item := mapClient(state, cfg, client, radios, apID, apClientMAC)
		if item == nil {
			continue
		}
		if apMAC != "" && strings.EqualFold(client.MAC, apMAC) && state.AccessPoint != nil {
			item.Model = state.AccessPoint.Model
		}
		if payload.ClientRatesAt == 0 && (item.Rates.Recent != nil || item.Rates.OpenClash != nil) {
			payload.ClientRatesAt = time.Now().UnixMilli()
		}
		payload.Clients = append(payload.Clients, *item)
	}

	if state.Proxy != nil {
		payload.Mihomo = mihomo(state.Proxy, opt.Compact, opt.History)
	}
	return payload
}

func buildRadioMap(state observe.State) radioMap {
	out := radioMap{}
	if state.AccessPoint != nil {
		for _, radio := range state.AccessPoint.Radios {
			out[radio.Interface] = radio
		}
	}
	return out
}

func wanRateSeries(state observe.State, cfg observe.Config, history bool) []*RateSample {
	series := state.Series
	if cfg.Interfaces.Physical != "" && cfg.Interfaces.Physical != cfg.Interfaces.WAN {
		series = state.PhysicalSeries
		if series == nil && state.Physical != nil {
			series = []*observe.Rate{state.Physical}
		}
	}
	return rateSeries(series, history)
}

func rateSeries(series []*observe.Rate, history bool) []*RateSample {
	limit := defaultRatePoints
	if history {
		limit = maxRatePoints
	}
	start := 0
	if len(series) > limit {
		start = len(series) - limit
	}
	out := make([]*RateSample, 0, len(series)-start)
	for _, rate := range series[start:] {
		if rate == nil {
			out = append(out, nil)
			continue
		}
		out = append(out, &RateSample{
			At: rate.At * 1000,
			// observe.Rate is Mbps; the original UI stores bytes per second.
			Up:   rate.Up * 125000,
			Down: rate.Down * 125000,
		})
	}
	return out
}

func proxyRateSeries(series []*observe.Rate, history bool) []*RateSample {
	limit := defaultRatePoints
	if history {
		limit = maxRatePoints
	}
	start := 0
	if len(series) > limit {
		start = len(series) - limit
	}
	out := make([]*RateSample, 0, len(series)-start)
	for _, rate := range series[start:] {
		if rate == nil {
			out = append(out, nil)
			continue
		}
		out = append(out, &RateSample{
			At:   rate.At * 1000,
			Up:   rate.Up,
			Down: rate.Down,
		})
	}
	return out
}

func system(state observe.State, cfg observe.Config) System {
	out := System{
		Host:      "",
		OSVersion: "",
		LANIP:     cfg.Gateway.Address,
	}
	if state.Gateway != nil {
		out.CPUPercent = state.Gateway.CPU
		out.Load1 = state.Gateway.Load
		out.TemperatureC = state.Gateway.Temperature
		if state.Gateway.MemUsedBytes != nil {
			v := roundOne(float64(*state.Gateway.MemUsedBytes) / bytesPerGiB)
			out.MemUsedGB = &v
		}
		if state.Gateway.MemTotalBytes != nil {
			v := roundOne(float64(*state.Gateway.MemTotalBytes) / bytesPerGiB)
			out.MemTotalGB = &v
		}
	}
	out.WANLatency = state.InternetMS
	out.GatewayMS = state.GatewayMS
	out.LineMonitoring = cfg.LineMonitoring
	out.InternetOnline = state.InternetOnline
	if w := state.WANStatus; w != nil {
		out.WANOnline = &w.Up
		out.WANProtocol = w.Protocol
		if w.Up {
			out.WANIP = w.IPv4
			if w.Prefix != "" || w.Redials != nil {
				out.WANAddress = &WANAddress{IPv6Prefix: w.Prefix, Redials: w.Redials}
			}
		}
	} else if !state.WANProbed && state.InternetOnline != nil {
		online := *state.InternetOnline
		out.WANOnline = &online
	} else if !state.WANProbed && state.InternetMS != nil {
		online := true
		out.WANOnline = &online
	}
	return out
}

func ports(state observe.State, cfg observe.Config) []Port {
	out := make([]Port, 0, 2)
	seen := map[string]bool{}
	add := func(id, role, label, zone string, rate *observe.Rate) {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			return
		}
		seen[strings.ToLower(id)] = true
		p := Port{
			ID:         id,
			Role:       role,
			Label:      label,
			Zone:       zone,
			VLANLabel:  label,
			Status:     "unknown",
			RatesValid: rate != nil,
		}
		if rate != nil {
			down, up := rate.Down, rate.Up
			p.RXMbps = &down
			p.TXMbps = &up
		}
		out = append(out, p)
	}
	wanID := cfg.Interfaces.Physical
	wanRate := state.Physical
	if wanID == "" {
		wanID = cfg.Interfaces.WAN
		wanRate = state.WAN
	}
	add(wanID, "WAN1", "WAN", "external", wanRate)
	add(cfg.Interfaces.LAN, "LAN", "LAN", "internal", state.LAN)
	return out
}

type radioMap map[string]observe.Radio

func normalizeBand(raw string, radio observe.Radio) string {
	text := strings.ToLower(strings.TrimSpace(raw))
	if text == "" {
		text = strings.ToLower(strings.TrimSpace(radio.Band))
	}
	switch {
	case strings.Contains(text, "5"):
		return "5g"
	case strings.Contains(text, "2.4") || strings.Contains(text, "2g"):
		if strings.Contains(strings.ToLower(radio.SSID), "iot") {
			return "iot"
		}
		return "2.4g"
	default:
		return ""
	}
}

func mapClient(
	state observe.State,
	cfg observe.Config,
	client observe.Client,
	radios radioMap,
	apID string,
	apClientMAC string,
) *Client {
	if client.MAC == "" {
		return nil
	}
	radio := radios[client.Interface]
	band := ""
	if client.Wireless {
		band = normalizeBand(client.Band, radio)
	} else if state.WirelessOK || strings.EqualFold(client.MAC, apClientMAC) {
		band = "wired"
	}
	uplink := ""
	if client.Wireless && apID != "" {
		uplink = apID
	} else if band == "wired" {
		uplink = "router"
	}
	item := &Client{
		Rates:      ClientRates{Recent: client.RecentRate, OpenClash: client.VisibleRate},
		MAC:        client.MAC,
		IP:         client.IP,
		Hostname:   client.Hostname,
		Interface:  client.Interface,
		Band:       band,
		UplinkNode: uplink,
		UptimeSec:  client.ConnectedSec,
	}
	if client.Online != nil {
		online := *client.Online
		item.Online = &online
	}
	if item.Hostname == "" {
		item.Hostname = client.IP
	}
	if client.Identified {
		item.Alias = client.Hostname
	}
	if client.Wireless && radio.SSID != "" {
		item.SSID = radio.SSID
	}
	if !client.Wireless && band == "wired" {
		item.Interface = cfg.Interfaces.LAN
	}
	if client.Signal != nil && validSignal(*client.Signal) {
		signal := *client.Signal
		item.SignalDbm = &signal
	}
	if client.SNR != nil && *client.SNR >= 0 && *client.SNR <= 100 {
		snr := *client.SNR
		item.SNR = &snr
	}
	if speed := stationLinkSpeed(client); speed != nil {
		item.LinkSpeedMbps = speed
	}
	if apID != "" && strings.EqualFold(client.MAC, apClientMAC) {
		item.APNodeID = apID
	}
	return item
}

func validSignal(v int) bool { return v <= -1 && v >= -127 }

func stationLinkSpeed(client observe.Client) *float64 {
	var best float64
	for _, value := range []*float64{client.Rx, client.Tx} {
		if value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value > best {
			best = *value
		}
	}
	if best <= 0 {
		return nil
	}
	return &best
}

func accessPointIdentity(state observe.State, cfg observe.Config) (id, name, mac, clientMAC string) {
	ap := state.AccessPoint
	var topologyNodes []observe.Node
	for _, node := range cfg.Topology {
		if node.Kind == "ap" {
			topologyNodes = append(topologyNodes, node)
		}
	}
	// The gateway's neighbour list identifies the configured AP reliably by
	// its management address. Match that MAC back to the site topology.
	clientConflict := false
	if ap != nil && strings.TrimSpace(ap.Address) != "" {
		seen := map[string]bool{}
		for _, client := range state.Clients {
			clientIP := strings.TrimSpace(client.IP)
			observedMAC := strings.TrimSpace(client.MAC)
			if clientIP != strings.TrimSpace(ap.Address) || observedMAC == "" {
				continue
			}
			key := strings.ToLower(observedMAC)
			if seen[key] {
				continue
			}
			seen[key] = true
			if len(seen) == 1 {
				clientMAC = observedMAC
			} else {
				clientConflict = true
				clientMAC = ""
			}
		}
	}
	var matched *observe.Node
	if clientMAC != "" {
		matches := 0
		for i := range topologyNodes {
			if strings.EqualFold(topologyNodes[i].MAC, clientMAC) {
				matched = &topologyNodes[i]
				matches++
			}
		}
		if matches != 1 {
			matched = nil
		}
	}
	// A sole configured AP is safe to associate only when there is no
	// contradictory observed neighbour MAC.
	if ap != nil && matched == nil && !clientConflict && clientMAC == "" && len(topologyNodes) == 1 {
		matched = &topologyNodes[0]
	}
	if matched != nil {
		id = matched.ID
		name = matched.Name
		mac = matched.MAC
	}
	if mac == "" {
		mac = clientMAC
	}
	if id == "" {
		if mac != "" {
			id = "ap:" + strings.ToLower(mac)
		} else {
			id = "ap"
		}
	}
	if name == "" && ap != nil {
		switch {
		case ap.Model != "":
			name = ap.Model
		case ap.Hostname != "":
			name = ap.Hostname
		default:
			name = "AP"
		}
	}
	return id, name, mac, clientMAC
}

func accessPointNode(state observe.State, id, name, mac string) APNode {
	ap := state.AccessPoint
	node := APNode{
		ID:     id,
		Name:   name,
		IP:     ap.Address,
		MAC:    mac,
		Online: true,
	}
	if ap.Model != "" {
		node.Model = ap.Model
	}
	if channel := firstChannel(ap.Radios, "5"); channel > 0 {
		node.Channel5G = fmt.Sprintf("CH %d", channel)
	}
	if channel := firstChannel(ap.Radios, "2.4"); channel > 0 {
		node.Channel24G = fmt.Sprintf("CH %d", channel)
	}
	measured := map[string]bool{}
	counts := map[string]int{}
	for _, radio := range ap.Radios {
		if radio.Clients == nil || *radio.Clients < 0 {
			continue
		}
		band := normalizeBand(radio.Band, radio)
		if band == "" {
			continue
		}
		measured[band] = true
		counts[band] += *radio.Clients
	}
	if measured["5g"] {
		value := counts["5g"]
		node.Clients5G = &value
	}
	if measured["2.4g"] {
		value := counts["2.4g"]
		node.Clients24G = &value
	}
	if measured["iot"] {
		value := counts["iot"]
		node.ClientsIoT = &value
	}
	return node
}

func firstChannel(radios []observe.Radio, band string) int {
	for _, radio := range radios {
		if strings.Contains(radio.Band, band) && radio.Channel > 0 {
			return radio.Channel
		}
	}
	return 0
}

func docker(containers []observe.Container) []Docker {
	out := make([]Docker, 0, len(containers))
	for _, container := range containers {
		if container.Name == "" {
			continue
		}
		item := Docker{
			ID:     strings.TrimSpace(container.ID),
			Name:   container.Name,
			Image:  container.Image,
			Status: containerStatus(container.State),
			Uptime: container.Uptime, Ports: container.Ports, Network: container.Network, CPU: container.CPU, Up: container.Up, Down: container.Down, Link: container.Link,
		}
		if container.Limit != nil {
			v := float64(*container.Limit) / (1024 * 1024)
			item.Limit = &v
		}
		if container.Memory != nil {
			mem := float64(*container.Memory) / (1024 * 1024)
			item.MemMB = &mem
		}
		out = append(out, item)
	}
	return out
}

func containerStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "restarting", "paused", "exited", "dead", "created", "stopped":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "unknown"
	}
}

func mihomo(proxy *observe.Proxy, compact, history bool) *Mihomo {
	out := &Mihomo{
		Online:         true,
		Version:        proxy.Version,
		Mode:           normalizeProxyMode(proxy.Mode),
		Group:          proxy.Group,
		Node:           proxy.Node,
		Connections:    proxy.Connections,
		Proxies:        proxy.Proxies,
		Flows:          proxy.Flows,
		ProxyRates:     proxyRateSeries(proxy.Rates, history),
		FlowsTruncated: proxy.FlowsTruncated,
	}
	selections := map[string]string{}
	for name, entry := range proxy.Proxies {
		if name != "" && entry.Now != "" {
			selections[name] = entry.Now
		}
	}
	for i := 0; i+1 < len(proxy.Selection); i++ {
		if proxy.Selection[i] != "" && proxy.Selection[i+1] != "" {
			selections[proxy.Selection[i]] = proxy.Selection[i+1]
		}
	}
	if len(selections) > 0 {
		out.Selections = selections
	}
	if compact {
		out.Proxies = nil
		out.Flows = nil
	}
	return out
}

func normalizeProxyMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "global":
		return "global"
	case "direct":
		return "direct"
	case "rule":
		return "rule"
	default:
		return ""
	}
}

// Radios renders the AP radio list with unknown fields omitted.
func Radios(ap *observe.AccessPoint) map[string]any {
	if ap == nil {
		return map[string]any{
			"ok":        false,
			"source":    "AP / iwinfo",
			"updatedAt": "",
			"radios":    []any{},
		}
	}
	radios := make([]map[string]any, 0, len(ap.Radios))
	for _, radio := range ap.Radios {
		item := map[string]any{
			"iface": radio.Interface,
			"ssid":  radio.SSID,
			"band":  radio.Band,
		}
		if radio.Channel > 0 {
			item["channel"] = radio.Channel
		}
		if radio.FrequencyMHz > 0 {
			item["freqGhz"] = formatGHz(radio.FrequencyMHz)
		}
		if radio.TxPowerDbm != nil {
			item["txPowerDbm"] = *radio.TxPowerDbm
		}
		if radio.NoiseFloorDbm != nil {
			item["noiseFloorDbm"] = *radio.NoiseFloorDbm
		}
		if radio.MaxRateMbps != nil {
			item["maxRateMbps"] = *radio.MaxRateMbps
		}
		if radio.Clients != nil {
			item["clientsCount"] = *radio.Clients
		}
		radios = append(radios, item)
	}
	updated := ""
	if ap.At > 0 {
		updated = time.Unix(ap.At, 0).Format(time.RFC3339)
	}
	source := "AP / iwinfo"
	if ap.Model != "" {
		source = ap.Model + " / iwinfo"
	}
	return map[string]any{
		"ok":        len(radios) > 0,
		"source":    source,
		"updatedAt": updated,
		"radios":    radios,
	}
}

func formatGHz(mhz int) string {
	value := strconv.FormatFloat(float64(mhz)/1000, 'f', 3, 64)
	return strings.TrimRight(strings.TrimRight(value, "0"), ".") + " GHz"
}

// OverviewPings returns only probes that were actually attempted. A missing
// observation remains blank instead of being reported as reachable or lost.
func OverviewPings(state observe.State, cfg observe.Config) map[string]any {
	if len(state.LinePings) > 0 {
		return map[string]any{"ok": true, "pings": state.LinePings, "pingIntervalSec": 30}
	}
	pings := make([]map[string]any, 0, 2)
	if cfg.Gateway.Address != "" {
		item := map[string]any{
			"id":    "gateway",
			"label": "网关",
			"host":  cfg.Gateway.Address,
		}
		if state.GatewayMS != nil {
			item["latencyMs"] = *state.GatewayMS
		}
		pings = append(pings, item)
	}
	if cfg.PingTarget != "" {
		item := map[string]any{
			"id":    "internet",
			"label": "外网",
			"host":  cfg.PingTarget,
		}
		if state.InternetMS != nil {
			item["latencyMs"] = *state.InternetMS
		}
		pings = append(pings, item)
	}
	return map[string]any{
		"ok":              true,
		"pings":           pings,
		"pingIntervalSec": 30,
	}
}

func roundOne(value float64) float64 {
	return math.Round(value*10) / 10
}
