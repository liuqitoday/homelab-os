// Socket-activated echo helper. Only this service gets CAP_NET_RAW; it has
// no HTTP server, site config, database access or access to SSH credentials.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"

	"homelab-os/collector/internal/probe"
)

func permitted(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" || addr.Is4In6() {
		return false
	}
	switch addr.String() {
	case probe.AliDNS, probe.Apple, probe.Cloudflare, probe.Google:
		return true
	}
	return addr.IsPrivate()
}

func serve(conn net.Conn) {
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	line, err := bufio.NewReader(io.LimitReader(conn, 64)).ReadString('\n')
	if err != nil {
		return
	}
	addr, err := netip.ParseAddr(line[:len(line)-1])
	if err != nil || !permitted(addr) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	// A closed client has canceled the request. No more input is expected.
	conn.SetReadDeadline(time.Time{})
	go func() { var b [1]byte; conn.Read(b[:]); cancel() }()
	r := probe.RunLocal(ctx, addr)
	conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	_ = json.NewEncoder(conn).Encode(r)
}

func main() {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		log.Fatal("expected a single systemd socket")
	}
	f := os.NewFile(3, "homelab-ping.socket")
	l, err := net.FileListener(f)
	f.Close()
	if err != nil || l.Addr().Network() != "unix" {
		log.Fatal("private Unix listener required")
	}
	defer l.Close()
	slots := make(chan struct{}, 8)
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal("listener closed")
		}
		select {
		case slots <- struct{}{}:
			go func() { defer func() { <-slots }(); serve(c) }()
		default:
			c.Close()
		}
	}
}
