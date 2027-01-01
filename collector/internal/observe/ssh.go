// Package observe reads a fixed set of telemetry sources. HTTP requests never
// specify hosts, command text, interface names, credentials or proxy URLs.
package observe

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Target struct {
	Address        string `json:"address"`
	IdentityFile   string `json:"identityFile"`
	KnownHostsFile string `json:"knownHostsFile"`
	LegacySSH      bool   `json:"legacySSH,omitempty"`
}
type Config struct {
	Gateway     Target `json:"gateway"`
	AccessPoint Target `json:"accessPoint"`
	Interfaces  struct {
		WAN      string `json:"wan"`
		Physical string `json:"physical"`
		LAN      string `json:"lan"`
		IPTV     string `json:"iptv"`
	} `json:"interfaces"`
	Topology  []Node `json:"topology"`
	OpenClash struct {
		URL          string `json:"url"`
		SecretFile   string `json:"secretFile"`
		CountryDB    string `json:"countryDB,omitempty"`
		Group        string `json:"group"`
		IdleSampling bool   `json:"idleSampling,omitempty"`
	} `json:"openClash"`
	PlaylistURL    string            `json:"playlistURL"`
	DockerFeed     string            `json:"dockerFeed,omitempty"`
	ContainerLinks map[string]string `json:"containerLinks,omitempty"`
	DockerSocket   string            `json:"dockerSocket"`
	PingTarget     string            `json:"pingTarget"`
	LineMonitoring bool              `json:"lineMonitoring,omitempty"`
	PingSocket     string            `json:"pingSocket,omitempty"`
}
type Node struct {
	ID     string `json:"id"`
	Parent string `json:"parent"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	MAC    string `json:"mac,omitempty"`
}
type probe int

const (
	archive probe = iota
	interfaces
	clients
	firewall
	wireless
	dailyExport
	rawDatabases
	closedMonth
)

var commands = map[probe]string{
	archive:     "nlbw -c csv",
	dailyExport: dailyCommand,
	rawDatabases: `set -e
dbdir=$(uci -q get 'nlbwmon.@nlbwmon[0].database_directory' || echo /var/lib/nlbwmon)
case "$dbdir" in /usr/lib/nlbwmon|/var/lib/nlbwmon) cd "$dbdir" ;; *) exit 1 ;; esac
tar -cf - [0-9]*.db.gz`,
	closedMonth: closedCommand,
	interfaces:  "cat /proc/net/dev",
	clients: `set -e
cat /tmp/dhcp.leases 2>/dev/null || echo __LEASE_ERROR__
echo __NEIGH__
ip neigh || echo __LEASE_ERROR__
echo __HEALTH__
cat /proc/loadavg /proc/meminfo /proc/stat
cat /sys/class/thermal/thermal_zone0/temp 2>/dev/null || :
links() { ip -o link show | awk -F': ' '{sub(/@.*/,"",$2); print $1,$2}'; }
echo __WAN__
cat /proc/sys/kernel/random/boot_id 2>/dev/null || :
links
echo __WAN4__
ubus call network.interface.wan status 2>/dev/null || :
echo __WAN6__
ubus call network.interface.wan_6 status 2>/dev/null || :
echo __WAN6__
ubus call network.interface.wan6 status 2>/dev/null || :
echo __LINKS__
links`,
	firewall: `nft list chain inet fw4 forward_lan && echo __IPTV__ && if pidof rtp2httpd >/dev/null; then echo running; else echo stopped; fi`,
	wireless: `echo __BOARD__; ubus call system board 2>/dev/null || :; echo __IWINFO__; iwinfo 2>/dev/null || :; echo __STATIONS__; for radio in wl0 wl1 wl5 wl9 wl13 wl14 wl15 wl16 wl17 wl18 wl19; do echo "__IF__ $radio"; iwinfo "$radio" assoclist 2>/dev/null || :; done; echo __UPTIME__; cat /proc/uptime 2>/dev/null || :; echo __HEALTH__; cat /proc/loadavg /proc/meminfo /proc/stat; cat /sys/class/thermal/thermal_zone0/temp 2>/dev/null || :`,
}

var probeSlots = map[probe]string{
	archive:      "archive",
	dailyExport:  "snapshot",
	rawDatabases: "databases",
	closedMonth:  "closed",
	interfaces:   "interfaces",
	clients:      "clients",
	firewall:     "firewall",
	wireless:     "wireless",
}

func (t Target) Validate() error {
	if t.Address == "" {
		return nil
	}
	addr, err := netip.ParseAddr(t.Address)
	if err != nil || !addr.IsPrivate() {
		return errors.New("SSH target must be a private address")
	}
	for _, path := range []string{t.IdentityFile, t.KnownHostsFile} {
		info, err := os.Lstat(path)
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "% \r\n\t") || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
			return errors.New("invalid SSH file")
		}
		if path == t.IdentityFile && info.Mode().Perm() != 0600 {
			return errors.New("SSH identity requires mode 0600")
		}
	}
	return nil
}

type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > b.limit {
		return 0, errors.New("probe output too large")
	}
	return b.buffer.Write(p)
}

func (t Target) sshArgs(p probe) ([]string, error) {
	cmd, ok := commands[p]
	slot, slotOK := probeSlots[p]
	if !ok || !slotOK || t.Address == "" {
		return nil, errors.New("unconfigured probe")
	}
	args := []string{"-F", "/dev/null", "-nT", "-oBatchMode=yes", "-oPasswordAuthentication=no", "-oIdentitiesOnly=yes", "-oIdentityAgent=none", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oGlobalKnownHostsFile=/dev/null", "-oUserKnownHostsFile=" + t.KnownHostsFile, "-oConnectTimeout=4", "-oClearAllForwardings=yes", "-oForwardAgent=no"}
	if p == dailyExport || p == rawDatabases || p == closedMonth {
		args = append(args, "-oControlMaster=no", "-oControlPath=none")
	} else {
		args = append(args, "-oControlMaster=auto", "-oControlPersist=15s", "-oControlPath=/run/homelab/%C-"+slot)
	}
	if t.LegacySSH {
		// Some older Dropbear builds expose only legacy SSH algorithms.
		// Host verification and key-only authentication remain mandatory.
		args = append(args,
			"-oHostKeyAlgorithms=+ssh-rsa",
			"-oPubkeyAcceptedAlgorithms=+ssh-rsa",
			"-oKexAlgorithms=+diffie-hellman-group14-sha1",
			"-oCiphers=+aes128-ctr",
		)
	}
	args = append(args, "-i", t.IdentityFile, "root@"+t.Address, cmd)
	return args, nil
}

func (t Target) read(ctx context.Context, p probe) ([]byte, error) {
	args, err := t.sshArgs(p)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	output := limitedBuffer{limit: 5 << 20}
	if p == rawDatabases {
		output.limit = 16 << 20
	}
	child := exec.CommandContext(ctx, "ssh", args...)
	child.Stdout = &output
	child.WaitDelay = time.Second
	if err := child.Run(); err != nil {
		return nil, errors.New("read-only probe unavailable")
	}
	return output.buffer.Bytes(), nil
}
