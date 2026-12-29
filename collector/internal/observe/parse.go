package observe

import (
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type counters struct {
	tx, rx uint64
	at     time.Time
}
type Rate struct {
	Up   float64 `json:"up"`
	Down float64 `json:"down"`
	At   int64   `json:"at"`
}

func netdev(data, iface string, at time.Time) *counters {
	for _, line := range strings.Split(data, "\n") {
		name, body, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != iface {
			continue
		}
		f := strings.Fields(body)
		if len(f) < 16 {
			return nil
		}
		rx, e := strconv.ParseUint(f[0], 10, 64)
		tx, e2 := strconv.ParseUint(f[8], 10, 64)
		if e == nil && e2 == nil {
			return &counters{tx, rx, at}
		}
	}
	return nil
}
func rate(old, now *counters) *Rate {
	if old == nil || now == nil || old.tx > now.tx || old.rx > now.rx {
		return nil
	}
	seconds := now.at.Sub(old.at).Seconds()
	if seconds <= 0 || seconds > 12 {
		return nil
	}
	return &Rate{float64(now.tx-old.tx) * 8e-6 / seconds, float64(now.rx-old.rx) * 8e-6 / seconds, now.at.Unix()}
}

func macID(s string) string {
	m, e := net.ParseMAC(s)
	if e != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" {
		return ""
	}
	return m.String()
}
func leases(text string, at time.Time) (map[string]Client, map[string]string) {
	// Keep the display address independent of all verified traffic sources.
	owners := map[string]string{}
	claimed := map[string]string{}
	claim := func(ip, mac string) {
		if other, seen := claimed[ip]; seen && other != mac {
			claimed[ip] = ""
			delete(owners, ip)
		} else {
			claimed[ip] = mac
		}
	}
	result := map[string]Client{}
	a, b, ok := strings.Cut(text, "__NEIGH__")
	if !ok {
		return nil, nil
	}
	for _, line := range strings.Split(a, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		expires, e := strconv.ParseInt(f[0], 10, 64)
		mac := macID(f[1])
		if mac == "" || e != nil || expires != 0 && expires < at.Unix() || net.ParseIP(f[2]) == nil {
			continue
		}
		claim(net.ParseIP(f[2]).String(), mac)
		c := Client{MAC: mac, IP: f[2]}
		if f[3] != "*" {
			c.Hostname = f[3]
		}
		result[mac] = c
	}
	for _, line := range strings.Split(b, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || f[3] != "lladdr" || net.ParseIP(f[0]) == nil {
			continue
		}
		mac := macID(f[4])
		if mac == "" {
			continue
		}
		ip := net.ParseIP(f[0]).String()
		claim(ip, mac)
		c := result[mac]
		c.MAC = mac
		state := f[len(f)-1]
		if state == "REACHABLE" || state == "DELAY" || state == "PROBE" {
			if claimed[ip] == mac {
				owners[ip] = mac
			}
			online := true
			c.Online = &online
			if c.IP == "" || !strings.Contains(f[0], ":") {
				c.IP = f[0]
			}
		} else if c.IP == "" {
			c.IP = f[0]
		}
		result[mac] = c
	}
	return result, owners
}

type Rule struct {
	MAC     string `json:"mac"`
	Port    string `json:"port"`
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

var dropRE = regexp.MustCompile(`(?i)\bether saddr ([0-9a-f:]{17})\b`)
var portRE = regexp.MustCompile(`\budp sport (\d+(?:-\d+)?)\b`)
var countRE = regexp.MustCompile(`\bcounter packets (\d+) bytes (\d+)\s+drop\b`)

func rules(text string) []Rule {
	out := []Rule{}
	for _, line := range strings.Split(text, "\n") {
		mac := dropRE.FindStringSubmatch(line)
		port := portRE.FindStringSubmatch(line)
		count := countRE.FindStringSubmatch(line)
		if mac == nil || port == nil || count == nil || macID(mac[1]) == "" {
			continue
		}
		packets, e := strconv.ParseUint(count[1], 10, 64)
		size, e2 := strconv.ParseUint(count[2], 10, 64)
		if e == nil && e2 == nil {
			out = append(out, Rule{macID(mac[1]), port[1], packets, size})
		}
	}
	return out
}

type Health struct {
	Load          *float64 `json:"load"`
	Memory        *float64 `json:"memory"`
	Temperature   *float64 `json:"temperature"`
	CPU           *float64 `json:"cpu"`
	MemUsedBytes  *uint64  `json:"-"`
	MemTotalBytes *uint64  `json:"-"`
	total, idle   uint64
}

func health(text string, old *Health) *Health {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	h := &Health{}
	var total, avail float64
	for i, line := range strings.Split(strings.TrimSpace(text), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if i == 0 && len(f) >= 5 {
			if v, e := strconv.ParseFloat(f[0], 64); e == nil && v >= 0 && !math.IsInf(v, 0) {
				h.Load = &v
			}
		}
		if len(f) == 1 {
			if v, e := strconv.ParseFloat(f[0], 64); e == nil && v > 0 && v < 150000 {
				v /= 1000
				h.Temperature = &v
			}
		}
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total, _ = strconv.ParseFloat(f[1], 64)
		case "MemAvailable:":
			v, e := strconv.ParseFloat(f[1], 64)
			if e == nil && v >= 0 && v <= total && total > 0 {
				avail = v
				m := (total - avail) * 100 / total
				h.Memory = &m
				used := uint64((total - avail) * 1024)
				all := uint64(total * 1024)
				h.MemUsedBytes = &used
				h.MemTotalBytes = &all
			}
		case "cpu":
			if len(f) < 9 {
				continue
			}
			for i, v := range f[1:9] {
				n, e := strconv.ParseUint(v, 10, 64)
				if e != nil {
					return nil
				}
				h.total += n
				if i == 3 || i == 4 {
					h.idle += n
				}
			}
		}
	}
	if old != nil && old.total > 0 && h.total > old.total && h.idle >= old.idle && h.idle-old.idle <= h.total-old.total {
		v := 100 * (1 - float64(h.idle-old.idle)/float64(h.total-old.total))
		h.CPU = &v
	}
	return h
}
