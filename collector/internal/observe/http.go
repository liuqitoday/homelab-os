package observe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Proxy struct {
	Version     string `json:"version"`
	Node        string `json:"node"`
	Connections *int   `json:"connections"`
}
type Container struct {
	Name   string  `json:"name"`
	Image  string  `json:"image"`
	State  string  `json:"state"`
	Memory *uint64 `json:"memory"`
}

func privateURL(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	ip, e := netip.ParseAddr(u.Hostname())
	return e == nil && (ip.IsPrivate() || ip.IsLoopback())
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

var reader = &http.Client{Timeout: 3 * time.Second, CheckRedirect: noRedirect, Transport: &http.Transport{MaxIdleConns: 3, IdleConnTimeout: 30 * time.Second}}

func get(ctx context.Context, client *http.Client, endpoint, key string, dst any) bool {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if e != nil {
		return false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, e := client.Do(req)
	if e != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(dst) == nil
}
func (c Config) proxy(ctx context.Context) *Proxy {
	p := c.OpenClash
	base := strings.TrimRight(p.URL, "/")
	if !privateURL(base) {
		return nil
	}
	key := ""
	if p.SecretFile != "" {
		info, err := os.Lstat(p.SecretFile)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return nil
		}
		data, e := os.ReadFile(p.SecretFile)
		if e != nil {
			return nil
		}
		key = strings.TrimSpace(string(data))
		if key == "" {
			return nil
		}
	}
	var version struct{ Version string }
	if !get(ctx, reader, base+"/version", key, &version) || version.Version == "" {
		return nil
	}
	out := &Proxy{Version: version.Version}
	var active struct{ Connections []struct{} }
	if get(ctx, reader, base+"/connections", key, &active) && active.Connections != nil {
		n := len(active.Connections)
		out.Connections = &n
	}
	if p.Group != "" {
		var groups struct {
			Proxies map[string]struct{ Now, Type string }
		}
		if get(ctx, reader, base+"/proxies", key, &groups) {
			name := p.Group
			selected := false
			for range 12 {
				v, ok := groups.Proxies[name]
				if !ok {
					if selected && providerNode(ctx, base, key, name) {
						out.Node = name
					}
					break
				}
				if v.Now == "" {
					if v.Type != "" && name != p.Group && v.Type != "LoadBalance" {
						out.Node = name
					}
					break
				}
				selected = true
				name = v.Now
			}
		}
	}
	return out
}

func providerNode(ctx context.Context, base, key, name string) bool {
	var providers struct {
		Providers map[string]struct {
			Proxies []struct{ Name, Type string }
		}
	}
	if !get(ctx, reader, base+"/providers/proxies", key, &providers) {
		return false
	}
	for _, provider := range providers.Providers {
		for _, node := range provider.Proxies {
			if node.Name == name && node.Type != "" {
				return true
			}
		}
	}
	return false
}

func playlist(ctx context.Context, endpoint string) *bool {
	if !privateURL(endpoint) {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	res, err := reader.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
	if err != nil {
		return nil
	}
	ok := res.StatusCode == 200 && strings.Contains(string(body), "#EXTM3U")
	return &ok
}

var dockerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func containers(ctx context.Context, socket string) []Container {
	if socket == "" {
		return nil
	}
	dial := net.Dialer{Timeout: time.Second}
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial.DialContext(ctx, "unix", socket) }}, Timeout: 2 * time.Second, CheckRedirect: noRedirect}
	defer client.CloseIdleConnections()
	var list []struct {
		ID           string
		Names        []string
		Image, State string
	}
	if !get(ctx, client, "http://docker/containers/json?all=1", "", &list) || list == nil {
		return nil
	}
	out := []Container{}
	for i, v := range list {
		if len(v.Names) == 0 || !dockerID.MatchString(v.ID) {
			continue
		}
		d := Container{Name: strings.TrimPrefix(v.Names[0], "/"), Image: v.Image, State: v.State}
		if v.State == "running" && i < 32 {
			var stats struct {
				Memory struct{ Usage *uint64 } `json:"memory_stats"`
			}
			if get(ctx, client, "http://docker/containers/"+v.ID+"/stats?stream=false&one-shot=true", "", &stats) {
				d.Memory = stats.Memory.Usage
			}
		}
		out = append(out, d)
	}
	return out
}
func (c Config) Validate() error {
	for _, path := range []string{c.DockerSocket, c.OpenClash.SecretFile} {
		if path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
			return errors.New("absolute local paths required")
		}
	}
	parents := map[string]string{}
	for _, node := range c.Topology {
		_, exists := parents[node.ID]
		if exists || node.Name == "" || node.ID == "" || node.MAC != "" && macID(node.MAC) == "" {
			return errors.New("invalid topology node")
		}
		parents[node.ID] = node.Parent
	}
	for id := range parents {
		for depth := 0; id != ""; depth++ {
			parent, ok := parents[id]
			if !ok || depth >= 12 {
				return errors.New("invalid topology path")
			}
			id = parent
		}
	}
	for _, t := range []Target{c.Gateway, c.AccessPoint} {
		if err := t.Validate(); err != nil {
			return err
		}
	}
	if c.Gateway.Address != "" && (c.Interfaces.WAN == "" || c.AccessPoint.Address != "" && (c.Gateway.Address == c.AccessPoint.Address || c.Gateway.IdentityFile == c.AccessPoint.IdentityFile)) {
		return errors.New("specify WAN and separate SSH identities")
	}
	for _, v := range []string{c.PlaylistURL, c.OpenClash.URL} {
		if v != "" && !privateURL(v) {
			return errors.New("private endpoints required")
		}
	}
	if c.PingTarget != "" {
		if _, err := netip.ParseAddr(c.PingTarget); err != nil {
			return errors.New("ping requires a fixed IP")
		}
	}
	return nil
}
