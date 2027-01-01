package main

import (
	"net/netip"
	"testing"

	"homelab-os/collector/internal/probe"
)

func TestPermittedEchoTargets(t *testing.T) {
	for _, ip := range []string{probe.AliDNS, probe.Apple, probe.Cloudflare, probe.Google, "10.0.0.9", "fd00::1"} {
		if !permitted(netip.MustParseAddr(ip)) {
			t.Error("expected fixed or private target")
		}
	}
	for _, ip := range []string{"203.0.113.1", "127.0.0.1", "169.254.1.1", "::1", "::ffff:10.0.0.9", "fd00::1%eth0", "224.0.0.1", "255.255.255.255"} {
		if permitted(netip.MustParseAddr(ip)) {
			t.Error("unexpected target accepted")
		}
	}
}
