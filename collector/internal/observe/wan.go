package observe

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Only the derived current state is exposed by the compatibility adapter.
// Session keys and device names stay local to the collector.
type WANStatus struct {
	Up                         bool
	Protocol, IPv4, Prefix     string
	Redials                    *int
	logical, physical, session string
}

type netifStatus struct {
	Up        *bool
	Proto     string
	Logical   string `json:"l3_device"`
	Device    string
	Addresses []struct{ Address string } `json:"ipv4-address"`
	Prefixes  []struct {
		Address          string
		Mask             int
		Valid, Preferred *int64
	} `json:"ipv6-prefix"`
}

func parseWAN(raw string) *WANStatus {
	raw, after, _ := strings.Cut(raw, "__LINKS__")
	links, rest, ok := strings.Cut(raw, "__WAN4__")
	v4, rest, _ := strings.Cut(rest, "__WAN6__")
	var wan netifStatus
	if !ok || json.Unmarshal([]byte(v4), &wan) != nil || wan.Up == nil {
		return nil
	}
	status := &WANStatus{Up: *wan.Up, logical: wan.Logical, physical: wan.Device}
	switch wan.Proto {
	case "pppoe", "dhcp", "static", "dhcpv6":
		status.Protocol = wan.Proto
	}
	if !status.Up || wan.Logical == "" {
		return status
	}
	for _, addr := range wan.Addresses {
		if ip, err := netip.ParseAddr(addr.Address); err == nil && ip.Is4() && ip.IsGlobalUnicast() {
			status.IPv4 = ip.String()
			break
		}
	}
	// A PPP device index survives a collector restart. A gateway reboot may
	// reuse the index, so include the gateway boot ID in the comparison key.
	if status.Protocol == "pppoe" {
		boot, rows, _ := strings.Cut(strings.TrimSpace(links), "\n")
		idx := linkIndex(rows, wan.Logical)
		if len(boot) == 36 && idx != "" && idx == linkIndex(after, wan.Logical) {
			status.session = wanKey(boot + "/" + idx)
		}
	}
	for _, part := range append([]string{v4}, strings.Split(rest, "__WAN6__")...) {
		var nic netifStatus
		if json.Unmarshal([]byte(part), &nic) != nil || nic.Up == nil || !*nic.Up || nic.Logical != wan.Logical {
			continue
		}
		for _, pd := range nic.Prefixes {
			if pd.Mask < 1 || pd.Mask > 128 || (pd.Valid != nil && *pd.Valid == 0) || (pd.Preferred != nil && *pd.Preferred == 0) {
				continue
			}
			ip, err := netip.ParseAddr(pd.Address)
			if err != nil || !ip.Is6() || ip.Is4In6() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
				continue
			}
			prefix := netip.PrefixFrom(ip, pd.Mask).Masked().String()
			if status.Prefix == "" || prefix < status.Prefix {
				status.Prefix = prefix
			}
		}
	}
	return status
}

func wanKey(v string) string {
	if v == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(v)))
}

func linkIndex(rows, name string) string {
	for _, line := range strings.Split(rows, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[1] == name {
			if idx, err := strconv.Atoi(f[0]); err == nil && idx > 0 {
				return f[0]
			}
		}
	}
	return ""
}

func changedLink(old, cur *WANStatus) bool {
	if old == nil || cur == nil {
		return old != cur
	}
	return old.Up != cur.Up || old.logical != cur.logical || old.physical != cur.physical || old.Protocol != cur.Protocol || old.session != cur.session
}
