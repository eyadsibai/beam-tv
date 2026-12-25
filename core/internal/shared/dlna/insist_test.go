package dlna

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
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
// (#854). Whichever finds it ends the other at once, and so does a stop. Neither ends by itself here,
// so nothing depends on how fast this computer is.
func TestInsistBesideTheDirectRead(t *testing.T) {
	const never = 20 * time.Second // for what doesn't happen at all
	stopped := func(t *testing.T, r *rendererFixture) {
		t.Helper()
		select {
		case <-r.stopped:
		case <-time.After(4 * time.Second): // any read ends after 5
			t.Error("the direct read goes on")
		}
	}
	// silent is no more requests, but for one that was due as the search ended
	silent := func(t *testing.T, asked interface{ Load() int32 }) {
		t.Helper()
		n := asked.Load()
		time.Sleep(2300 * time.Millisecond)
		if now := asked.Load(); now > n+1 {
			t.Errorf("the search goes on: %d requests, then %d", n, now)
		}
	}
	known := func(t *testing.T) (r *rendererFixture, ctx context.Context, cancel func(), asked *atomic.Int32) {
		r = rendererWithFirewall(t)
		r.open(t, r.first)
		patient(t)
		ctx, cancel = context.WithTimeout(t.Context(), never)
		t.Cleanup(cancel)
		ctx, asked = Insist(ctx)
		return r, ctx, cancel, asked
	}
	t.Run("the direct read finds it", func(t *testing.T) {
		r, ctx, _, asked := known(t)
		r.ssdp.Enable(false)
		p, err := FindPlayer(ctx, r.host, 0)
		if err != nil || ctx.Err() != nil || p.ctrl != r.first+"/control" {
			t.Fatalf("%v, %v, %v", p, err, ctx.Err())
		}
		silent(t, asked)
	})
	t.Run("the search finds it", func(t *testing.T) {
		r, ctx, _, asked := known(t)
		r.moved.Store(true)
		r.hang.Store(true)
		p, err := FindPlayer(ctx, r.host, 0)
		if err != nil || ctx.Err() != nil || p.ctrl != r.second+"/control" {
			t.Fatalf("%v, %v, %v", p, err, ctx.Err())
		}
		stopped(t, r)
		silent(t, asked)
	})
	t.Run("a later request finds it, somewhere else", func(t *testing.T) {
		r, ctx, _, asked := known(t)
		r.moved.Store(true)
		r.changed.Store(true) // so the direct read, which answers, doesn't count
		r.asked.Store(asked)
		p, err := FindPlayer(ctx, r.host, 0)
		if err != nil || ctx.Err() != nil || p.ctrl != r.second+"/control" || asked.Load() < 2 {
			t.Fatalf("%v, %v after %d requests", p, err, asked.Load())
		}
		silent(t, asked)
	})
	t.Run("a stop", func(t *testing.T) {
		r, ctx, cancel, asked := known(t)
		r.ssdp.Enable(false)
		r.hang.Store(true)
		done := make(chan error, 1)
		go func() { _, err := FindPlayer(ctx, r.host, 0); done <- err }()
		<-r.started
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(never):
			t.Fatal("it goes on")
		}
		stopped(t, r)
		silent(t, asked)
	})
}

// Behind a firewall that drops the replies, a player that comes up after the first read of its
// address is found by a later one, not at the next search.
func TestInsistRepeatsTheDirectRead(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	r.ssdp.Enable(false)
	r.down.Store(true)
	go func() { <-r.started; r.down.Store(false) }()
	ctx, asked := Insist(t.Context())
	p, err := FindPlayer(ctx, r.host, 0)
	if err != nil || ctx.Err() != nil || p.ctrl != r.first+"/control" {
		t.Fatalf("%v, %v, %v", p, err, ctx.Err())
	}
	if asked.Load() < 2 {
		t.Error("it doesn't count as one that came up late")
	}

	// A TV that stays off isn't read for longer than the search takes: its wake waits for that
	patient(t)
	r.down.Store(true)
	reads := r.downs.Load()
	short, cancel := context.WithTimeout(t.Context(), 4500*time.Millisecond)
	defer cancel()
	ctx, _ = Insist(short)
	if _, err := FindPlayer(ctx, r.host, 0); err == nil {
		t.Fatal("found")
	}
	if n := r.downs.Load() - reads; n < 1 || n > 3 {
		t.Errorf("read %d times", n)
	}
}

// patient has neither the search nor the direct read end by its own time in this test.
func patient(t *testing.T) {
	oldSearch, oldDirect := searchWait, directWait
	t.Cleanup(func() { searchWait, directWait = oldSearch, oldDirect })
	searchWait, directWait = time.Hour, time.Hour
}
