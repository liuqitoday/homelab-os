package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Container struct {
	ID                           string   `json:"-"`
	Name                         string   `json:"name"`
	Image                        string   `json:"image"`
	State                        string   `json:"state"`
	Memory                       *uint64  `json:"memory"`
	Limit                        *uint64  `json:"-"`
	CPU, Up, Down                *float64 `json:"-"`
	Network, Ports, Uptime, Link string   `json:"-"`
}

// DockerSample is the entire one-way protocol. Never forward Docker response
// bodies (they can include commands, labels, mounts and environment data).
type DockerSample struct {
	ID, Name, Image, State, Network, Ports, Status string
	Memory, Limit, CPU, RX, TX                     *uint64
	Read                                           time.Time
}

var dockerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func DockerSamples(ctx context.Context, socket string) []DockerSample {
	dial := net.Dialer{Timeout: time.Second}
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial.DialContext(ctx, "unix", socket) }}, Timeout: 2 * time.Second, CheckRedirect: noRedirect}
	defer client.CloseIdleConnections()
	var list []struct {
		ID, Image, State, Status string
		Names                    []string
		HostConfig               struct{ NetworkMode string }
		Ports                    []struct {
			PublicPort, PrivatePort uint16
			Type                    string
		}
	}
	if !get(ctx, client, "http://docker/containers/json?all=1", "", &list) || list == nil {
		return nil
	}
	out := []DockerSample{}
	for i, v := range list {
		if len(v.Names) == 0 || !dockerID.MatchString(v.ID) {
			continue
		}
		d := DockerSample{ID: v.ID, Name: strings.TrimPrefix(v.Names[0], "/"), Image: v.Image, State: v.State, Status: v.Status, Network: v.HostConfig.NetworkMode}
		ports := map[string]bool{}
		for _, p := range v.Ports {
			if p.PublicPort > 0 && p.PrivatePort > 0 && (p.Type == "tcp" || p.Type == "udp") {
				ports[fmt.Sprintf("%d → %d/%s", p.PublicPort, p.PrivatePort, p.Type)] = true
			}
		}
		var mappings []string
		for p := range ports {
			mappings = append(mappings, p)
		}
		sort.Strings(mappings)
		d.Ports = strings.Join(mappings, ", ")
		if v.State == "running" && i < 32 {
			var stats struct {
				Read   time.Time
				Memory struct {
					Usage, Limit *uint64
					Stats        struct {
						Inactive      *uint64 `json:"inactive_file"`
						TotalInactive *uint64 `json:"total_inactive_file"`
					}
				} `json:"memory_stats"`
				CPU struct {
					Usage struct {
						Total *uint64 `json:"total_usage"`
					} `json:"cpu_usage"`
				} `json:"cpu_stats"`
				Networks map[string]struct {
					RX *uint64 `json:"rx_bytes"`
					TX *uint64 `json:"tx_bytes"`
				}
			}
			if get(ctx, client, "http://docker/containers/"+v.ID+"/stats?stream=false&one-shot=true", "", &stats) {
				d.Read, d.Memory, d.Limit, d.CPU = stats.Read, stats.Memory.Usage, stats.Memory.Limit, stats.CPU.Usage.Total
				// Match docker stats on both cgroup v1 and v2.
				cache := stats.Memory.Stats.TotalInactive
				if cache == nil {
					cache = stats.Memory.Stats.Inactive
				}
				if d.Memory != nil && cache != nil && *cache < *d.Memory {
					*d.Memory -= *cache
				}
				if len(stats.Networks) > 0 && d.Network != "host" && d.Network != "none" && !strings.HasPrefix(d.Network, "container:") {
					var rx, tx uint64
					ok := true
					for _, n := range stats.Networks {
						if n.RX == nil || n.TX == nil {
							ok = false
							break
						}
						rx += *n.RX
						tx += *n.TX
					}
					if ok {
						d.RX, d.TX = &rx, &tx
					}
				}
			}
		}
		out = append(out, d)
	}
	return out
}

func readDocker(ctx context.Context, c Config) []DockerSample {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if c.DockerFeed == "" {
		if c.DockerSocket == "" {
			return nil
		}
		return DockerSamples(ctx, c.DockerSocket)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.DockerFeed)
	if err != nil {
		return nil
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var samples []DockerSample
	if json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&samples) != nil {
		return nil
	}
	return samples
}

func containerRates(samples []DockerSample, previous map[string]DockerSample, links map[string]string) ([]Container, map[string]DockerSample) {
	if samples == nil {
		return nil, nil
	}
	out := make([]Container, 0, len(samples))
	next := map[string]DockerSample{}
	for _, s := range samples {
		d := Container{ID: s.ID, Name: s.Name, Image: s.Image, State: s.State, Network: s.Network, Ports: s.Ports, Uptime: s.Status, Memory: s.Memory, Limit: s.Limit}
		if s.State == "running" {
			d.Link = links[s.Name]
			next[s.ID] = s
			old := previous[s.ID]
			elapsed := s.Read.Sub(old.Read)
			if elapsed > 0 && elapsed <= 45*time.Second && old.Network == s.Network {
				delta := func(a, b *uint64, scale float64) *float64 {
					if a == nil || b == nil || *b < *a {
						return nil
					}
					v := float64(*b-*a) * scale / elapsed.Seconds()
					return &v
				}
				d.CPU = delta(old.CPU, s.CPU, 100/1e9)
				d.Up = delta(old.TX, s.TX, 1)
				d.Down = delta(old.RX, s.RX, 1)
			}
		}
		out = append(out, d)
	}
	return out, next
}

type HostStatus struct {
	CPU         *float64 `json:"cpu"`
	Load        *float64 `json:"load"`
	Temperature *float64 `json:"temperature"`
	MemUsed     *uint64  `json:"memUsed"`
	MemTotal    *uint64  `json:"memTotal"`
	DiskTotal   *uint64  `json:"diskTotal"`
	DiskFree    *uint64  `json:"diskFree"`
	DiskUsed    *uint64  `json:"diskUsed"`
}

func hostStatus(h *Health) *HostStatus {
	out := &HostStatus{}
	if h != nil {
		out.CPU = h.CPU
		out.Load = h.Load
		out.Temperature = h.Temperature
		out.MemUsed = h.MemUsedBytes
		out.MemTotal = h.MemTotalBytes
	}
	var fs unix.Statfs_t
	if unix.Statfs("/", &fs) == nil && fs.Blocks > 0 && fs.Bsize > 0 && fs.Blocks >= fs.Bfree && fs.Bfree >= fs.Bavail {
		b := uint64(fs.Bsize)
		total, free, used := fs.Blocks*b, fs.Bavail*b, (fs.Blocks-fs.Bfree)*b
		out.DiskTotal = &total
		out.DiskFree = &free
		out.DiskUsed = &used
	}
	return out
}
