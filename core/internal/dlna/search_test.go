package dlna

import (
	"context"
	"net"
	"testing"
	"time"
)

// Searches for several TVs at once all have the port the firewall lets replies in to.
func TestSearchesShareThePort(t *testing.T) {
	free, err := net.ListenUDP("udp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	hosts := []string{"127.0.0.2", "127.0.0.3", "127.0.0.4"}
	from := make(chan int, len(hosts))
	var tvs []*net.UDPConn
	for _, host := range hosts {
		tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(host), Port: 1900})
		if err != nil {
			t.Skip("can't stand in for a TV here: ", err)
		}
		defer tv.Close()
		tvs = append(tvs, tv)
		go func() {
			b := make([]byte, 2000)
			if _, src, err := tv.ReadFromUDP(b); err == nil {
				from <- src.Port
				tv.WriteToUDP([]byte("hello from "+host), src)
			}
		}()
	}
	said := make(chan string, len(hosts))
	for _, host := range hosts {
		go func() {
			raw, err := search(context.Background(), host, "x", port, map[string]bool{host: true})
			if err != nil {
				t.Error(err)
			}
			if string(raw) != "hello from "+host {
				t.Errorf("%s said %q", host, raw)
			}
			said <- string(raw)
		}()
	}
	for range hosts {
		<-said
		if got := <-from; got != port {
			t.Errorf("a search came from port %d, not %d", got, port)
		}
	}
	// One that's given up doesn't ask
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := search(ctx, hosts[0], "x", port, map[string]bool{hosts[0]: true}); err != context.Canceled {
		t.Error(err)
	}
	// What it sent would be here already: a loopback send is delivered as it's made. The port
	// is held a moment only, as other packages' tests may want 1900 on every address.
	tvs[0].SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, _, err := tvs[0].ReadFromUDP(make([]byte, 2000)); err == nil {
		t.Error("a search that had given up asked the TV")
	}
}

// A TV that doesn't answer doesn't hold up the others: Play would reach them seconds apart.
func TestASilentTVDoesntHoldUpTheOthers(t *testing.T) {
	free, err := net.ListenUDP("udp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	silent, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.6"), Port: 1900})
	if err != nil {
		t.Skip("can't stand in for a TV here: ", err)
	}
	defer silent.Close()
	tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.7"), Port: 1900})
	if err != nil {
		t.Skip("can't stand in for a TV here: ", err)
	}
	defer tv.Close()
	got := make(chan bool, 1)
	go func() {
		b := make([]byte, 2000)
		_, src, err := tv.ReadFromUDP(b)
		if err == nil {
			got <- true
			tv.WriteToUDP([]byte("ST: x\r\n"), src)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone := make(chan error, 1)
	go func() {
		_, err := search(ctx, "127.0.0.6", "x", port, map[string]bool{"127.0.0.6": true})
		gone <- err
	}()
	b := make([]byte, 2000)
	silent.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := silent.ReadFromUDP(b); err != nil { // its search is out, and waiting
		t.Fatal("the silent TV wasn't asked: ", err)
	}
	start := time.Now()
	raw, err := search(context.Background(), "127.0.0.7", "x", port, map[string]bool{"127.0.0.7": true})
	if err != nil || string(raw) != "ST: x\r\n" {
		t.Fatalf("%q, %v", raw, err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("the TV that answers was found %v after asking: it waited for the silent one", took)
	}
	cancel()
	if err := <-gone; err != context.Canceled {
		t.Error(err)
	}
}
