package dlna

import (
	"context"
	"net"
	"testing"
)

// Searches for several TVs at once each have the port the firewall lets replies in to.
func TestSearchesTakeTurnsOnThePort(t *testing.T) {
	free, err := net.ListenUDP("udp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	hosts := []string{"127.0.0.2", "127.0.0.3", "127.0.0.4"}
	from := make(chan int, len(hosts))
	for _, host := range hosts {
		tv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(host), Port: 1900})
		if err != nil {
			t.Skip("can't stand in for a TV here: ", err)
		}
		defer tv.Close()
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
	// One that's given up doesn't wait for its turn
	searching <- struct{}{}
	defer func() { <-searching }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := search(ctx, hosts[0], "x", port, nil); err != context.Canceled {
		t.Error(err)
	}
}
