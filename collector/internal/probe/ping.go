// Package probe runs a single, bounded ICMP echo. A local execution failure
// is not packet loss; only ping's own transmission summary establishes loss.
package probe

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	AliDNS     = "223.5.5.5"
	Apple      = "17.253.144.10"
	Cloudflare = "1.1.1.1"
	Google     = "8.8.8.8"
)

type Result struct {
	MS   *float64 `json:"latencyMs,omitempty"`
	Lost bool     `json:"lost,omitempty"`
}

func Reply(ms float64) Result { return Result{MS: &ms} }

func classify(out string) Result {
	for _, line := range strings.Split(out, "\n") {
		if _, tail, ok := strings.Cut(line, "time="); ok {
			fields := strings.Fields(tail)
			if len(fields) == 0 {
				return Result{}
			}
			value, err := strconv.ParseFloat(strings.TrimSuffix(fields[0], "ms"), 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return Result{}
			}
			return Reply(value)
		}
		if strings.HasPrefix(line, "1 packets transmitted, 0 received,") && strings.Contains(line, "100% packet loss") && !strings.Contains(line, "errors") {
			return Result{Lost: true}
		}
	}
	return Result{}
}

// RunLocal accepts numeric addresses only. No shell, DNS, or caller-selected flags.
func RunLocal(ctx context.Context, addr netip.Addr) Result {
	if !addr.IsValid() || addr.Zone() != "" {
		return Result{}
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/ping", "-n", "-c", "1", "-W", "1", addr.String())
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if ctx.Err() != nil || err != nil && cmd.ProcessState == nil {
		return Result{}
	}
	return classify(string(out))
}

// Echo can delegate to a private Unix socket on hosts where the collector
// cannot send ICMP. A failed delegation must not retry via another path.
func Echo(ctx context.Context, socket, ip string) Result {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Zone() != "" {
		return Result{}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if socket == "" {
		return RunLocal(ctx, addr)
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", socket)
	if err != nil {
		return Result{}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err = io.WriteString(conn, addr.String()+"\n"); err != nil {
		return Result{}
	}
	var result Result
	if json.NewDecoder(io.LimitReader(conn, 128)).Decode(&result) != nil || ctx.Err() != nil || result.MS != nil && (result.Lost || *result.MS < 0) {
		return Result{}
	}
	return result
}
