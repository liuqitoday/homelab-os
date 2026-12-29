package observe

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"homelab-os/collector/internal/traffic"
)

type Client struct {
	RecentRate   *traffic.ClientRate `json:"-"`
	VisibleRate  *traffic.ClientRate `json:"-"`
	Wireless     bool                `json:"wireless"`
	Identified   bool                `json:"identified"`
	Interface    string              `json:"interface"`
	MAC          string              `json:"mac"`
	IP           string              `json:"ip"`
	Hostname     string              `json:"hostname"`
	Band         string              `json:"band"`
	Online       *bool               `json:"online"`
	Signal       *int                `json:"signal"`
	Noise        *int                `json:"noise"`
	SNR          *int                `json:"snr"`
	Rx           *float64            `json:"rx"`
	Tx           *float64            `json:"tx"`
	ConnectedSec *int64              `json:"connectedSec"`
}

// Radio describes one iwinfo interface. Some vendor images expose several
// virtual interfaces (main, guest and IoT SSIDs) on the same physical radio.
type Radio struct {
	Interface     string   `json:"interface"`
	SSID          string   `json:"ssid"`
	BSSID         string   `json:"bssid"`
	Mode          string   `json:"mode"`
	Band          string   `json:"band"`
	Channel       int      `json:"channel"`
	FrequencyMHz  int      `json:"frequencyMHz"`
	HardwareModes string   `json:"hardwareModes"`
	TxPowerDbm    *int     `json:"txPowerDbm"`
	NoiseFloorDbm *int     `json:"noiseFloorDbm"`
	MaxRateMbps   *float64 `json:"maxRateMbps"`
	Clients       *int     `json:"clients"`
}

type AccessPoint struct {
	At           int64   `json:"at"`
	Address      string  `json:"address"`
	Hostname     string  `json:"hostname"`
	Model        string  `json:"model"`
	BoardName    string  `json:"boardName"`
	System       string  `json:"system"`
	Kernel       string  `json:"kernel"`
	Distribution string  `json:"distribution"`
	Version      string  `json:"version"`
	Revision     string  `json:"revision"`
	UptimeSec    *int64  `json:"uptimeSec"`
	Health       *Health `json:"health"`
	Radios       []Radio `json:"radios"`
}

type boardPayload struct {
	Hostname  string `json:"hostname"`
	Model     string `json:"model"`
	BoardName string `json:"board_name"`
	System    string `json:"system"`
	Kernel    string `json:"kernel"`
	Release   struct {
		Distribution string `json:"distribution"`
		Version      string `json:"version"`
		Revision     string `json:"revision"`
	} `json:"release"`
}

var (
	iwBSSIDRE = regexp.MustCompile(`Access Point:\s*([0-9A-Fa-f:]{17})`)
	iwModeRE  = regexp.MustCompile(`Mode:\s*(\S+)`)
	iwChanRE  = regexp.MustCompile(`Channel:\s*(\d+)\s*\(([0-9.]+)\s*GHz\)`)
	iwPowerRE = regexp.MustCompile(`Tx-Power:\s*(-?\d+)\s*dBm`)
	iwNoiseRE = regexp.MustCompile(`Noise:\s*(-?\d+)(?:\s*dBm)?`)
	iwRateRE  = regexp.MustCompile(`Bit Rate:\s*([0-9.]+)(?:\s*MBit/s)?`)
	iwHwRE    = regexp.MustCompile(`HW Mode\(s\):\s*(\S+)`)

	dbmRE       = regexp.MustCompile(`(-?\d+)\s*dBm`)
	snrLabelRE  = regexp.MustCompile(`(?i)SNR\s*[:=]?\s*(-?\d+)`)
	labeledRate = regexp.MustCompile(`(?i)(RX|TX)\s*[:=]?\s*([0-9]+(?:\.[0-9]+)?)\s*(?:MBit/s|Mbps|M)`)
	genericRate = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(?:MBit/s|Mbps|M\b)`)
)

func between(text, start, end string) (string, bool) {
	_, rest, ok := strings.Cut(text, start)
	if !ok {
		return "", false
	}
	if end == "" {
		return rest, true
	}
	body, _, ok := strings.Cut(rest, end)
	return body, ok
}

func intPointer(v int) *int { return &v }

func validRSSI(v int) bool { return v <= -1 && v >= -127 }
func validSNR(v int) bool  { return v >= 0 && v <= 100 }

func parseRate(v string) (*float64, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 100000 {
		return nil, false
	}
	return &n, true
}

func bandName(ghz string) string {
	n, err := strconv.ParseFloat(ghz, 64)
	if err != nil {
		return ""
	}
	switch {
	case n >= 2 && n < 3:
		return "2.4 GHz"
	case n >= 6 && n < 8:
		return "6 GHz"
	case n >= 5 && n < 7:
		return "5 GHz"
	default:
		return ""
	}
}

func parseRadioBlock(iface, first string, body []string) (Radio, bool) {
	r := Radio{Interface: iface}
	lines := append([]string{first}, body...)
	foundESSID := false
	for _, line := range lines {
		if _, tail, ok := strings.Cut(line, "ESSID:"); ok {
			value := strings.TrimSpace(tail)
			if strings.HasPrefix(value, `"`) {
				if end := strings.Index(value[1:], `"`); end >= 0 {
					value = value[1 : end+1]
				}
			}
			if !strings.EqualFold(value, "unknown") {
				r.SSID = value
				foundESSID = true
			}
		}
		if m := iwBSSIDRE.FindStringSubmatch(line); m != nil {
			r.BSSID = macID(m[1])
		}
		if m := iwModeRE.FindStringSubmatch(line); m != nil {
			r.Mode = m[1]
		}
		if m := iwChanRE.FindStringSubmatch(line); m != nil {
			r.Channel, _ = strconv.Atoi(m[1])
			r.Band = bandName(m[2])
			if ghz, err := strconv.ParseFloat(m[2], 64); err == nil {
				r.FrequencyMHz = int(math.Round(ghz * 1000))
			}
		}
		if m := iwPowerRE.FindStringSubmatch(line); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v >= -20 && v <= 40 {
				r.TxPowerDbm = intPointer(v)
			}
		}
		if m := iwNoiseRE.FindStringSubmatch(line); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && validRSSI(v) {
				r.NoiseFloorDbm = intPointer(v)
			}
		}
		if m := iwRateRE.FindStringSubmatch(line); m != nil {
			r.MaxRateMbps, _ = parseRate(m[1])
		}
		if m := iwHwRE.FindStringSubmatch(line); m != nil {
			r.HardwareModes = m[1]
		}
	}
	if r.SSID == "unknown" || strings.HasPrefix(iface, "apcli") || r.Mode != "Master" || r.BSSID == "" || !foundESSID {
		return Radio{}, false
	}
	return r, true
}

func parseRadios(text string) []Radio {
	var radios []Radio
	iface := ""
	first := ""
	var body []string
	flush := func() {
		if iface == "" {
			return
		}
		if radio, ok := parseRadioBlock(iface, first, body); ok {
			radios = append(radios, radio)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if len(line) == len(strings.TrimLeft(line, " \t")) && strings.Contains(line, "ESSID:") {
			flush()
			fields := strings.Fields(line)
			if len(fields) == 0 {
				iface, first, body = "", "", nil
				continue
			}
			iface = fields[0]
			first, body = line, nil
			continue
		}
		if iface != "" {
			body = append(body, line)
		}
	}
	flush()
	return radios
}

func parseXiaomiStation(fields []string) (Client, bool) {
	if len(fields) < 20 {
		return Client{}, false
	}
	rx, rxOK := parseRate(fields[6])
	tx, txOK := parseRate(fields[11])
	connected, connErr := strconv.ParseInt(fields[18], 10, 64)
	_, maxErr := strconv.ParseFloat(fields[19], 64)
	if !rxOK || !txOK || connErr != nil || connected < 0 || maxErr != nil {
		return Client{}, false
	}
	c := Client{Rx: rx, Tx: tx, ConnectedSec: &connected}
	if v, err := strconv.Atoi(fields[3]); err == nil && validRSSI(v) {
		c.Signal = intPointer(v)
	}
	if v, err := strconv.Atoi(fields[4]); err == nil && validRSSI(v) {
		c.Noise = intPointer(v)
	}
	if v, err := strconv.Atoi(fields[5]); err == nil && validSNR(v) {
		c.SNR = intPointer(v)
	}
	return c, true
}

func parseStandardStation(line, rest string) Client {
	var c Client
	dbms := dbmRE.FindAllStringSubmatch(rest, -1)
	if len(dbms) > 0 {
		if v, err := strconv.Atoi(dbms[0][1]); err == nil && validRSSI(v) {
			c.Signal = intPointer(v)
		}
	}
	if len(dbms) > 1 {
		if v, err := strconv.Atoi(dbms[1][1]); err == nil && validRSSI(v) {
			c.Noise = intPointer(v)
		}
	}
	if m := snrLabelRE.FindStringSubmatch(rest); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil && validSNR(v) {
			c.SNR = intPointer(v)
		}
	}
	for _, m := range labeledRate.FindAllStringSubmatch(rest, -1) {
		if v, ok := parseRate(m[2]); ok {
			if strings.EqualFold(m[1], "RX") {
				c.Rx = v
			} else {
				c.Tx = v
			}
		}
	}
	if c.Rx == nil && c.Tx == nil {
		rates := genericRate.FindAllStringSubmatch(rest, -1)
		if len(rates) > 0 {
			c.Rx, _ = parseRate(rates[0][1])
		}
		if len(rates) > 1 {
			c.Tx, _ = parseRate(rates[len(rates)-1][1])
		} else if len(rates) == 1 {
			c.Tx = c.Rx
		}
	}
	// The legacy iwinfo table places SNR after the two dBm columns and before
	// the first rate. Only accept that unlabelled token when the line has it.
	if c.SNR == nil && len(dbms) > 1 && c.Rx != nil {
		tail := rest[strings.LastIndex(rest, dbms[1][0])+len(dbms[1][0]):]
		firstRate := strings.Index(tail, "M")
		if firstRate > 0 {
			tail = tail[:firstRate]
		}
		for _, token := range strings.Fields(tail) {
			token = strings.Trim(token, ",()/")
			if v, err := strconv.Atoi(token); err == nil && validSNR(v) {
				c.SNR = intPointer(v)
				break
			}
		}
	}
	_ = line
	return c
}

func parseStations(text string, radios []Radio) (map[string]Client, bool) {
	bands := make(map[string]string, len(radios))
	for _, r := range radios {
		bands[r.Interface] = r.Band
	}
	measured := stationInterfaces(text)
	result := map[string]Client{}
	current := ""
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "__IF__" && len(fields) == 2 {
			current = fields[1]
			continue
		}
		if current == "" {
			continue
		}
		key := macID(fields[0])
		if key == "" {
			continue
		}
		c := parseStandardStation(line, strings.TrimSpace(strings.TrimPrefix(line, fields[0])))
		if xiaomi, ok := parseXiaomiStation(fields); ok {
			c.Rx, c.Tx, c.Signal, c.Noise, c.SNR, c.ConnectedSec =
				xiaomi.Rx, xiaomi.Tx, xiaomi.Signal, xiaomi.Noise, xiaomi.SNR, xiaomi.ConnectedSec
		}
		online := true
		c.MAC = key
		c.Wireless = true
		c.Online = &online
		c.Interface = current
		c.Band = bands[current]
		result[key] = c
	}
	ok := len(measured) > 0 && (len(radios) > 0 || len(result) > 0)
	for _, radio := range radios {
		if !measured[radio.Interface] {
			ok = false
			break
		}
	}
	return result, ok
}

func stationInterfaces(text string) map[string]bool {
	measured := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "__IF__" {
			measured[fields[1]] = true
		}
	}
	return measured
}

func parseBoard(text string) (boardPayload, bool) {
	var b boardPayload
	if strings.TrimSpace(text) == "" || json.Unmarshal([]byte(strings.TrimSpace(text)), &b) != nil {
		return b, false
	}
	return b, b.Model != "" || b.Hostname != "" || b.Kernel != ""
}

func parseUptime(text string) *int64 {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	n, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > math.MaxInt64 {
		return nil
	}
	v := int64(n)
	return &v
}

func parseAccessPointProbe(data string, old *Health, address string, at time.Time) (*AccessPoint, map[string]Client, bool) {
	info, hasInfo := between(data, "__IWINFO__", "__STATIONS__")
	stations, hasStations := between(data, "__STATIONS__", "__UPTIME__")
	radios := parseRadios(info)
	clients, stationsOK := parseStations(stations, radios)
	measured := stationInterfaces(stations)
	if len(measured) > 0 {
		for i := range radios {
			if !measured[radios[i].Interface] {
				continue
			}
			count := 0
			for _, c := range clients {
				if c.Interface == radios[i].Interface {
					count++
				}
			}
			radios[i].Clients = intPointer(count)
		}
	}
	boardText, hasBoard := between(data, "__BOARD__", "__IWINFO__")
	board, boardOK := parseBoard(boardText)
	uptimeText, _ := between(data, "__UPTIME__", "")
	var ap *AccessPoint
	if hasInfo || hasStations || hasBoard || old != nil {
		ap = &AccessPoint{
			At:           at.Unix(),
			Address:      address,
			Hostname:     board.Hostname,
			Model:        board.Model,
			BoardName:    board.BoardName,
			System:       board.System,
			Kernel:       board.Kernel,
			Distribution: board.Release.Distribution,
			Version:      board.Release.Version,
			Revision:     board.Release.Revision,
			UptimeSec:    parseUptime(uptimeText),
			Health:       old,
			Radios:       radios,
		}
		if ap.Radios == nil {
			ap.Radios = []Radio{}
		}
		if !boardOK && !hasInfo && !hasStations {
			return nil, clients, false
		}
	}
	return ap, clients, stationsOK
}
