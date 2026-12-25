//go:build linux || darwin

package lg

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

func demoTV(t *testing.T, allow func(*url.URL) bool) *Sim {
	t.Helper()
	s, err := Start(Options{Host: "127.0.0.1", DLNA: true, PromptTime: time.Millisecond, Demo: &DemoOptions{AllowMedia: allow}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDemoListenersAndRoutes(t *testing.T) {
	deny := func(*url.URL) bool { return false }
	first, second := demoTV(t, deny), demoTV(t, deny)
	used := map[int]bool{}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	for _, s := range []*Sim{first, second} {
		e := s.Endpoints()
		for _, port := range []int{e.SSAP, e.TLS, e.DIAL, e.Control} {
			if port == 0 || used[port] {
				t.Fatalf("endpoint not uniquely bound: %d", port)
			}
			used[port] = true
		}
		if s.ssdp != nil || s.wol != nil {
			t.Fatal("demo opened a discovery listener")
		}
		control := "http://" + at(s, e.Control)
		for _, tc := range []struct {
			method, route string
			want          int
		}{
			{"GET", "/dmr.xml", 200}, {"GET", "/description.xml", 200},
			{"GET", "/_sim/state", 404}, {"POST", "/_sim/set", 404},
			{"GET", "/secure/CheckDevModeSession.dev", 404},
		} {
			req, _ := http.NewRequest(tc.method, control+tc.route, strings.NewReader(`{"volume":99}`))
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("%s %s: %d want %d", tc.method, tc.route, resp.StatusCode, tc.want)
			}
		}
		if s.State().Volume != 12 {
			t.Fatal("demo state mutation endpoint did not stay closed")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		c, err := ws.Dial(ctx, "wss://"+at(s, e.TLS)+"/")
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		t.Cleanup(c.Abort)
		abort := time.AfterFunc(4*time.Second, c.Abort)
		t.Cleanup(func() { abort.Stop() })
		c.Send(pair)
		hear(t, c, "PROMPT")
		hear(t, c, "client-key")
		c.Send(request("com.webos.service.networkinput/getPointerInputSocket", "{}"))
		hear(t, c, "wss://"+at(s, e.TLS)+"/resources/")
		c.Abort()
		abort.Stop()
		cancel()
		resp, err := client.Post("http://"+at(s, e.DIAL)+"/apps/YouTube", "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 201 || resp.Header.Get("Location") != "http://"+at(s, e.DIAL)+"/apps/YouTube/run" {
			t.Fatalf("DIAL returned status %d or wrong endpoint", resp.StatusCode)
		}
	}
	// Even a protocol-level power-off must keep the session's endpoint identity.
	first.mu.Lock()
	first.turnOff()
	first.mu.Unlock()
	if first.State().Power != activeStandby {
		t.Fatal("demo lost its bound endpoints on power-off")
	}
	if c, err := net.DialTimeout("tcp4", at(first, first.Endpoints().TLS), time.Second); err != nil {
		t.Fatal("demo TLS endpoint no longer owned while in standby")
	} else {
		c.Close()
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{first.Endpoints().SSAP, first.Endpoints().TLS, first.Endpoints().DIAL, first.Endpoints().Control} {
		l, err := net.Listen("tcp4", at(first, port))
		if err != nil {
			t.Fatalf("closed endpoint not free: %v", err)
		}
		l.Close()
	}
	if second.State().Volume != 12 {
		t.Fatal("closing one session changed the other")
	}
}

func TestDemoRejectsDiscoveryAndMediaWithoutPolicy(t *testing.T) {
	deny := func(*url.URL) bool { return false }
	for _, opts := range []Options{
		{Host: "127.0.0.1", Demo: &DemoOptions{AllowMedia: deny}, Join: "127.0.0.1"},
		{Host: "127.0.0.1", Demo: &DemoOptions{AllowMedia: deny}, WOL: true},
		{Host: "192.0.2.1", Demo: &DemoOptions{AllowMedia: deny}},
		{Host: "::ffff:127.0.0.1", Demo: &DemoOptions{AllowMedia: deny}},
		{Host: "127.0.0.1", DLNA: true, Demo: &DemoOptions{}},
	} {
		s, err := Start(opts)
		if err == nil {
			s.Close()
			t.Fatal("unsafe demo options accepted")
		}
	}
}

func TestDemoMediaRequestsStayAtAllowedLoopback(t *testing.T) {
	var trap, served atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { trap.Add(1); w.Write([]byte("trap")) }))
	defer other.Close()
	valid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, http.StatusFound)
			return
		}
		w.Write([]byte("demo clip"))
	}))
	defer valid.Close()
	s := demoTV(t, func(u *url.URL) bool { return "http://"+u.Host == valid.URL })
	if got := s.fetchVideo(t.Context(), valid.URL+"/clip"); got != 200 {
		t.Fatalf("allowed media: %d", got)
	}
	for _, link := range []string{other.URL, valid.URL + "/redirect", "http://192.0.2.1/clip", "http://localhost:" + strconv.Itoa(s.Endpoints().Control) + "/clip", "https://" + strings.TrimPrefix(valid.URL, "http://") + "/clip"} {
		if got := s.fetchVideo(t.Context(), link); got == 200 {
			t.Fatalf("unexpected fetch %s", link)
		}
	}
	if trap.Load() != 0 || served.Load() != 2 {
		t.Fatalf("fetched outside policy: trap=%d allowed=%d", trap.Load(), served.Load())
	}
	// Even a permissive callback cannot authorize a non-loopback address.
	permissive := &Sim{opts: Options{Demo: &DemoOptions{AllowMedia: func(*url.URL) bool { return true }}}}
	if permissive.demoMediaAllowed(mustDemoURL(t, "http://192.0.2.1:80/clip")) {
		t.Fatal("non-loopback media permitted")
	}
}

func mustDemoURL(t *testing.T, link string) *url.URL {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
