package cli

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// A TV that takes the connection and then says nothing: the wireless screen waits for it only
// as long as it meant to, not the LG driver's 14 seconds.
func TestTheScreenStopsWaitingForAnLGTV(t *testing.T) {
	const host = "127.250.250.77"
	sandbox(t, "BEAM_TV_living=\"lg "+host+"\"\n")
	l, err := net.Listen("tcp", net.JoinHostPort(host, "3001"))
	if err != nil {
		t.Skip(err) // (macOS has one loopback address)
	}
	defer l.Close()
	tv := lgScreen{drivenTV{cfg: device.Config{Kind: "lg", Name: "living", Host: host}}}
	for name, ask := range map[string]func(ctx context.Context){
		"on":         func(ctx context.Context) { tv.On(ctx) },
		"foreground": func(ctx context.Context) { tv.Foreground(ctx) },
		"close":      tv.Close,
		"launch":     func(ctx context.Context) { tv.Launch(ctx, "netflix") },
	} {
		ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
		began := time.Now()
		if ask(ctx); ctx.Err() == nil || time.Since(began) > 3*time.Second {
			t.Errorf("%s: %v, after %v", name, ctx.Err(), time.Since(began))
		}
		stop()
	}
}
