package dlna

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestTVURLAcceptsOnlyHTTPOnTheTV(t *testing.T) {
	addrs := map[string]bool{"127.0.0.71": true, "TV.lan": true}
	for raw, want := range map[string]string{
		"http://127.0.0.71:1234/desc.xml": "http://127.0.0.71:1234/desc.xml",
		"https://tv.lan/desc.xml":         "https://tv.lan/desc.xml",
		"file:///not-a-description":       "",
		"http://127.0.0.72/desc.xml":      "",
		"ftp://127.0.0.71/desc.xml":       "",
	} {
		if got := tvURL(raw, addrs); got != want {
			t.Errorf("tvURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestDiscoveryIgnoresRepliesFromAnotherHost(t *testing.T) {
	tv := discoveryTestSocket(t, 71, 1900)
	other := discoveryTestSocket(t, 72, 0)
	host := tv.LocalAddr().(*net.UDPAddr).IP.String()
	respond := func(client *net.UDPAddr) error {
		_, err := other.WriteToUDP([]byte("reply from another sender"), client)
		return err
	}
	t.Run("only another host replies", func(t *testing.T) {
		done := answerDiscovery(t, tv, respond)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		got, err := search(ctx, host, AVT, 0, map[string]bool{host: true})
		if !errors.Is(err, context.DeadlineExceeded) || len(got) != 0 {
			t.Errorf("search got %q, %v; want its deadline and no reply", got, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the TV replies too", func(t *testing.T) {
		const want = "reply from the chosen TV"
		done := answerDiscovery(t, tv, func(client *net.UDPAddr) error {
			if err := respond(client); err != nil {
				return err
			}
			_, err := tv.WriteToUDP([]byte(want), client)
			return err
		})
		got, err := search(context.Background(), host, AVT, 0, map[string]bool{host: true})
		if err != nil || string(got) != want {
			t.Errorf("search got %q, %v; want %q", got, err, want)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestFindServiceRejectsADescriptionOutsideTheTV(t *testing.T) {
	tv := discoveryTestSocket(t, 71, 1900)
	host := tv.LocalAddr().(*net.UDPAddr).IP.String()
	var requests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprintln(w, "<root/>")
	}))
	t.Cleanup(other.Close)
	for name, location := range map[string]string{
		"file":       "file:///not-a-description",
		"other host": other.URL + "/desc.xml",
	} {
		t.Run(name, func(t *testing.T) {
			done := answerDiscovery(t, tv, func(client *net.UDPAddr) error {
				_, err := tv.WriteToUDP([]byte("HTTP/1.1 200 OK\r\nLOCATION: "+location+"\r\n\r\n"), client)
				return err
			})
			got, err := findService(context.Background(), host, AVT, 0)
			want := "the TV's description URL isn't on " + host + ": " + location
			if got != "" || err == nil || err.Error() != want {
				t.Errorf("findService got %q, %v; want %q", got, err, want)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
	if got := requests.Load(); got != 0 {
		t.Errorf("got %d requests to another host, want none", got)
	}
}

func discoveryTestSocket(t *testing.T, last byte, port int) *net.UDPConn {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("multiple loopback addresses need Linux")
	}
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, last), Port: port})
	if errors.Is(err, syscall.EADDRINUSE) {
		t.Skipf("cannot stand in for a TV on UDP port %d: %v", port, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	return socket
}

func answerDiscovery(t *testing.T, tv *net.UDPConn, send func(*net.UDPAddr) error) <-chan error {
	t.Helper()
	if err := tv.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, client, err := tv.ReadFromUDP(make([]byte, 4096))
		if err == nil {
			err = send(client)
		}
		done <- err
	}()
	return done
}
