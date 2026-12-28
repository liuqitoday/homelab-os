package traffic

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Names struct {
	MAC map[string]string `json:"by_mac"`
	IP  map[string]string `json:"by_ip"`
}

func LoadNames(path string) (Names, error) {
	var n Names
	data, err := os.ReadFile(path)
	if err != nil {
		return n, err
	}
	if err = json.Unmarshal(data, &n); err != nil {
		return Names{}, err
	}
	normalized := map[string]string{}
	for mac, v := range n.MAC {
		normalized[strings.ToLower(mac)] = strings.TrimSpace(v)
	}
	n.MAC = normalized
	return n, nil
}
func (n Names) Label(mac, ip string) string {
	if validMAC(mac) {
		return n.MAC[strings.ToLower(mac)]
	}
	return strings.TrimSpace(n.IP[ip])
}

type wanStatus struct {
	stamp, uptime int64
	tx, rx        uint64
}

var clock = regexp.MustCompile(`\b\d\d:\d\d:\d\d\b`)
var uptime = regexp.MustCompile(`\bup\s+(?:(\d+) days?,\s*)?(?:(\d+):(\d+)|(\d+) min)`)

func parseWAN(text, date, iface string) *wanStatus {
	lines := strings.Split(text, "\n")
	if len(lines) < 3 {
		return nil
	}
	stamp, err := time.Parse("2006-01-02 15:04:05", date+" "+clock.FindString(lines[0]))
	u := uptime.FindStringSubmatch(lines[1])
	if err != nil || u == nil {
		return nil
	}
	number := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 32); return v }
	for _, line := range lines[2:] {
		name, rest, ok := strings.Cut(line, ":")
		fields := strings.Fields(rest)
		if !ok || strings.TrimSpace(name) != iface || len(fields) < 9 {
			continue
		}
		rx, e1 := strconv.ParseUint(fields[0], 10, 63)
		tx, e2 := strconv.ParseUint(fields[8], 10, 63)
		if e1 != nil || e2 != nil {
			return nil
		}
		return &wanStatus{stamp.Unix(), (number(u[1])*1440 + number(u[2])*60 + number(u[3]) + number(u[4])) * 60, tx, rx}
	}
	return nil
}
func idle(a, b *wanStatus) bool {
	if a == nil || b == nil || b.stamp <= a.stamp || a.tx != b.tx || a.rx != b.rx {
		return false
	}
	drift := b.uptime - a.uptime - (b.stamp - a.stamp)
	return drift >= -120 && drift <= 120
}
