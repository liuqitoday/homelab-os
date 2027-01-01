package probe

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
)

func TestClassifyRequiresEvidence(t *testing.T) {
	for _, s := range []string{"", "ping: Operation not permitted", "time=NaN ms", "time=-1 ms", "time=+Inf ms", "time<1 ms", "1 packets transmitted, 0 received, +1 errors, 100% packet loss", "timeout"} {
		if got := classify(s); got.Lost || got.MS != nil {
			t.Fatalf("unmeasured: %q -> %+v", s, got)
		}
	}
	if got := classify("1 packets transmitted, 0 received, 100% packet loss, time 0ms"); !got.Lost || got.MS != nil {
		t.Fatal(got)
	}
	if got := classify("64 bytes: icmp_seq=1 ttl=64 time=0.028 ms"); got.Lost || got.MS == nil || *got.MS != 0.028 {
		t.Fatal(got)
	}
}

func TestEchoUnixAndCancellation(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "p")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for i := range 2 {
			c, e := l.Accept()
			if e != nil {
				return
			}
			var b [64]byte
			n, _ := c.Read(b[:])
			if string(b[:n]) == "192.0.2.1\n" {
				if i == 0 {
					json.NewEncoder(c).Encode(Reply(0))
				} else {
					cancel()
				}
			}
			c.Close()
		}
	}()
	if r := Echo(ctx, socket, "192.0.2.1"); r.MS == nil || *r.MS != 0 || r.Lost {
		t.Fatal(r)
	}
	if r := Echo(ctx, socket, "192.0.2.1"); r.MS != nil || r.Lost || ctx.Err() == nil {
		t.Fatal(r)
	}
}
