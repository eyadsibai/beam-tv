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
