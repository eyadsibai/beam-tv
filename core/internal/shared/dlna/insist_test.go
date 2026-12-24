package dlna

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// A player that comes up after the first request hears a later one of a search that insists. Any
// other search asks once, as ever.
func TestInsist(t *testing.T) {
	const host = "127.0.0.8"
	tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(host), Port: 1900})
	if err != nil {
		t.Skip("can't stand in for a TV here: ", err)
	}
	defer tv.Close()
	heard := make(chan time.Time, 100)
	answersFrom := make(chan int, 1)
	go func() {
		b, n, from := make([]byte, 2000), 0, 0
		for {
			_, src, err := tv.ReadFromUDP(b)
			if err != nil {
				return
			}
			select {
			case from = <-answersFrom:
				n = 0
			default:
			}
			heard <- time.Now()
			if n++; n >= from {
				tv.WriteToUDP([]byte("ST: x\r\n"), src)
			}
		}
	}()
	drain := func() (n int) {
		time.Sleep(20 * time.Millisecond)
		for len(heard) > 0 {
			<-heard
			n++
		}
		return n
	}
	addrs := map[string]bool{host: true}

	answersFrom <- 2
	ctx, asked := Insist(t.Context())
	start := time.Now()
	raw, err := search(ctx, host, "x", 0, addrs)
	if took := time.Since(start); err != nil || string(raw) != "ST: x\r\n" || took < 900*time.Millisecond || took > 2*time.Second {
		t.Errorf("%q, %v after %v", raw, err, took)
	}
	if n := drain(); n != 2 || asked.Load() != 2 {
		t.Errorf("%d requests came, %d counted", n, asked.Load())
	}

	answersFrom <- 99
	ctx, asked = Insist(t.Context())
	start = time.Now()
	_, err = search(ctx, host, "x", 0, addrs)
	if took := time.Since(start); !errors.Is(err, ErrDiscoveryTimeout) || took < 2900*time.Millisecond || took > 4*time.Second {
		t.Errorf("a silent one: %v after %v", err, took)
	}
	if n := drain(); n != int(asked.Load()) || n < 3 || n > 4 {
		t.Errorf("a silent one was asked %d times, %d counted", n, asked.Load())
	}

	answersFrom <- 99
	if _, err := search(context.Background(), host, "x", 0, addrs); !errors.Is(err, ErrDiscoveryTimeout) {
		t.Error(err)
	}
	if n := drain(); n != 1 {
		t.Errorf("a search that doesn't insist asked %d times", n)
	}
}

// A search that repeats its requests runs beside the read of the address the player had last
// (#854). Whichever finds it ends the other at once, and so does a stop.
func TestInsistBesideTheDirectRead(t *testing.T) {
	const soon = 700 * time.Millisecond // before a second request, or the end of the direct read's own second
	stopped := func(t *testing.T, r *rendererFixture) {
		t.Helper()
		select {
		case <-r.stopped:
		case <-time.After(soon):
			t.Error("the direct read goes on")
		}
	}
	// silent is no further request, past when the next was due
	silent := func(t *testing.T, asked interface{ Load() int32 }) {
		t.Helper()
		n := asked.Load()
		time.Sleep(1300 * time.Millisecond)
		if now := asked.Load(); now != n {
			t.Errorf("the search goes on: %d requests, then %d", n, now)
		}
	}
	known := func(t *testing.T) *rendererFixture {
		r := rendererWithFirewall(t)
		r.open(t, r.first)
		return r
	}
	t.Run("the direct read finds it", func(t *testing.T) {
		r := known(t)
		r.ssdp.Enable(false)
		ctx, asked := Insist(t.Context())
		start := time.Now()
		p, err := FindPlayer(ctx, r.host, 0)
		if took := time.Since(start); err != nil || p.ctrl != r.first+"/control" || took > soon {
			t.Fatalf("%v, %v after %v", p, err, took)
		}
		silent(t, asked)
	})
	t.Run("the search finds it", func(t *testing.T) {
		r := known(t)
		r.moved.Store(true)
		r.hang.Store(true)
		ctx, asked := Insist(t.Context())
		start := time.Now()
		p, err := FindPlayer(ctx, r.host, 0)
		if took := time.Since(start); err != nil || p.ctrl != r.second+"/control" || took > soon {
			t.Fatalf("%v, %v after %v", p, err, took)
		}
		stopped(t, r)
		silent(t, asked)
	})
	t.Run("a later request finds it, somewhere else", func(t *testing.T) {
		r := known(t)
		r.moved.Store(true)
		r.changed.Store(true) // so the direct read, which answers, doesn't count
		r.ssdp.Enable(false)
		time.AfterFunc(500*time.Millisecond, func() { r.ssdp.Enable(true) })
		ctx, asked := Insist(t.Context())
		start := time.Now()
		p, err := FindPlayer(ctx, r.host, 0)
		if took := time.Since(start); err != nil || p.ctrl != r.second+"/control" || took < 900*time.Millisecond || took > 2*time.Second || asked.Load() != 2 {
			t.Fatalf("%v, %v after %v and %d requests", p, err, took, asked.Load())
		}
		silent(t, asked)
	})
	t.Run("a stop", func(t *testing.T) {
		r := known(t)
		r.ssdp.Enable(false)
		r.hang.Store(true)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx, asked := Insist(ctx)
		done := make(chan error, 1)
		go func() { _, err := FindPlayer(ctx, r.host, 0); done <- err }()
		<-r.started
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(soon):
			t.Fatal("it goes on")
		}
		stopped(t, r)
		silent(t, asked)
	})
}
