package dlna

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// silentDNS is whether the DNS server says nothing. Go's resolver is replaced once, before
// any test: a lookup given up on may still be reading it.
var silentDNS atomic.Bool

func init() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if silentDNS.Load() {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}

// Looking the TV's name up ends with findTime, and when the cast is cancelled.
func TestLocalIPForEnds(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no getent to ask
	silentDNS.Store(true)
	was := findTime
	defer func() { findTime = was; silentDNS.Store(false) }()
	if was != 10*time.Second {
		t.Errorf("%v", was)
	}
	check := func(what string, ctx context.Context) {
		start := time.Now()
		if ip, err := localIPFor(ctx, "den.test"); err == nil {
			t.Errorf("%s: %s", what, ip)
		}
		if took := time.Since(start); took < 150*time.Millisecond || took > 2*time.Second {
			t.Errorf("%s: after %v", what, took)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	check("cancelled", ctx)
	findTime = 200 * time.Millisecond
	check("out of time", context.Background())
	silentDNS.Store(false)
	if ip, err := localIPFor(context.Background(), "127.0.0.1"); ip != "127.0.0.1" || err != nil {
		t.Errorf("%s, %v", ip, err)
	}
}
