package mqtt

import (
	"context"
	"errors"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
)

// A connection that waits for an answer ends with its service, and leaves nothing running.
func TestSilentBrokerLeavesNothingBehind(t *testing.T) {
	for _, quiet := range []string{"login", "publish", "subscribe"} {
		t.Run(quiet, func(t *testing.T) {
			p, gone := hostile(t, func(c net.Conn, pkt packets.ControlPacket) {
				switch pkt.(type) {
				case *packets.ConnectPacket:
					if quiet == "login" {
						return
					}
				case *packets.PublishPacket:
					if quiet == "publish" {
						return
					}
				case *packets.SubscribePacket:
					if quiet == "subscribe" {
						return
					}
				}
				polite(c, pkt)
			})
			before := runtime.NumGoroutine()
			e := Export{Kind: "tv", Name: "den"}
			p.Export = []Export{e}
			targets := []Target{{Export: e, Device: &counted{}, Fields: []Field{{Key: "power", Component: "switch", Writable: true}}}}
			dir := t.TempDir()
			if err := Run(t.Context(), Paho{}, dir, p, targets, "review", nil); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer stop()
			start := time.Now()
			if err := Run(ctx, Paho{}, dir, p, targets, "serve", nil); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(start); took > 6*time.Second {
				t.Errorf("took %v to stop", took)
			}
			select {
			case <-gone:
			case <-time.After(10 * time.Second):
				t.Fatal("the connection stays open")
			}
			for wait := time.Now().Add(10 * time.Second); runtime.NumGoroutine() > before; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(wait) {
					buf := make([]byte, 1<<16)
					t.Fatalf("%d goroutines, %d before:\n%s", runtime.NumGoroutine(), before, buf[:runtime.Stack(buf, true)])
				}
			}
		})
	}
}

// The broker says that the bridge is gone when a connection ends without a goodbye. So one that
// didn't confirm "offline" gets no goodbye, or Home Assistant goes on showing the bridge as there.
func TestNoGoodbyeWhenOfflineWasNotConfirmed(t *testing.T) {
	for _, confirms := range []bool{true, false} {
		var goodbye atomic.Bool
		online := make(chan struct{})
		var once sync.Once
		p, gone := hostile(t, func(c net.Conn, pkt packets.ControlPacket) {
			switch pub := pkt.(type) {
			case *packets.DisconnectPacket:
				goodbye.Store(true)
			case *packets.PublishPacket:
				if string(pub.Payload) == "online" && strings.Count(pub.TopicName, "/") == 2 {
					once.Do(func() { close(online) })
				}
				select {
				case <-online:
					if !confirms && string(pub.Payload) == "offline" {
						return
					}
				default:
				}
			}
			polite(c, pkt)
		})
		e := Export{Kind: "tv", Name: "den"}
		p.Export = []Export{e}
		targets := []Target{{Export: e, Device: &counted{}, Fields: []Field{{Key: "power", Component: "switch", Writable: true}}}}
		dir := t.TempDir()
		if err := Run(t.Context(), Paho{}, dir, p, targets, "review", nil); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		done := make(chan error, 1)
		go func() { done <- Run(ctx, Paho{}, dir, p, targets, "serve", nil) }()
		<-online
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		<-gone
		if goodbye.Load() != confirms {
			t.Errorf("confirmed offline: %t, said goodbye: %t", confirms, goodbye.Load())
		}
	}
}

// stuck is a device whose command lasts until it's told to stop.
type stuck struct {
	counted
	started chan struct{}
	ended   atomic.Bool
}

func (d *stuck) Set(ctx context.Context, _, _ string) error {
	close(d.started)
	<-ctx.Done()
	d.ended.Store(true)
	return ctx.Err()
}

func TestStopDuringACommandEndsItAndSaysOffline(t *testing.T) {
	d := &stuck{started: make(chan struct{})}
	b, stop, done := served(t, d, nil)
	b.messages <- Message{Topic: b.command(t), Payload: "ON", At: time.Now()}
	<-d.started
	start := time.Now()
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !d.ended.Load() || time.Since(start) > time.Second {
		t.Error("the command went on")
	}
	b.Lock()
	defer b.Unlock()
	for topic, value := range b.retained {
		if strings.Count(topic, "/") == 2 && value != "offline" {
			t.Error("left online")
		}
	}
}
