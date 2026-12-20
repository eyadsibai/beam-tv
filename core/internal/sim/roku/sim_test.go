//go:build linux || darwin

package roku

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

func rokuOn(t *testing.T, opts Options) *Sim {
	t.Helper()
	s, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// ask is one request: its status, content type and body.
func ask(t *testing.T, s *Sim, method, path, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(method, fmt.Sprintf("http://%s:%d%s", s.Host(), s.Port(), path), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

// ask models a single HTTP request. An idle connection from a retired
// simulator must not be used for its replacement's non-idempotent POST.
func TestAskUsesFreshConnection(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	type connKey struct{}
	var mu sync.Mutex
	var seen []net.Conn
	const response = `{"error": "owned test"}`
	server := &http.Server{
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, conn)
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn := r.Context().Value(connKey{}).(net.Conn)
			mu.Lock()
			reused := len(seen) > 0 && conn == seen[len(seen)-1]
			seen = append(seen, conn)
			mu.Unlock()
			io.Copy(io.Discard, r.Body)
			if reused {
				// The prior simulator may close its idle connection just as
				// the client's next POST arrives. End that connection here
				// so the old helper reproduces a real transport failure.
				stale, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				if tcp, ok := stale.(*net.TCPConn); ok {
					tcp.SetLinger(0)
				}
				stale.Close()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, response)
		}),
	}
	done := make(chan struct{})
	go func() { server.Serve(listener); close(done) }()
	t.Cleanup(func() {
		server.Close()
		listener.Close()
		<-done
	})
	s := &Sim{opts: Options{Host: "127.0.0.1"}, port: listener.Addr().(*net.TCPAddr).Port}
	for range 2 {
		if status, ctype, body := ask(t, s, "POST", "/_sim/set", "{bad json"); status != http.StatusBadRequest || ctype != "application/json" || body != response {
			t.Fatalf("response: %d %s %s", status, ctype, body)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] == seen[1] {
		t.Errorf("two POST requests should use exactly two TCP connections, got %v", seen)
	}
}

func info(t *testing.T, s *Sim) map[string]string {
	t.Helper()
	status, ctype, body := ask(t, s, "GET", "/query/device-info", "")
	if status != 200 || !strings.HasPrefix(ctype, "text/xml") {
		t.Fatalf("%d %s", status, ctype)
	}
	var doc struct {
		Fields []struct {
			XMLName xml.Name
			Text    string `xml:",chardata"`
		} `xml:",any"`
	}
	if err := xml.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range doc.Fields {
		out[f.XMLName.Local] = f.Text
	}
	return out
}

// A test of Beam would use it like this: from the test's own process, through its methods.
func TestFromGo(t *testing.T) {
	simtest.Turn(t)
	s := rokuOn(t, Options{})
	if err := s.Set(map[string]any{"name": "Den", "volume": 3}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/keypress/VolumeUp", "/keydown/Right", "/launch/837?contentId=dQw4w9WgXcQ&mediaType=live", "/input?q=a"} {
		if status, _, _ := ask(t, s, "POST", p, ""); status != 200 {
			t.Errorf("%s: %d", p, status)
		}
	}
	st := s.State()
	want := []Launch{{"837", Params{{"contentId", "dQw4w9WgXcQ"}, {"mediaType", "live"}}}}
	if st.Name != "Den" || st.Volume != 4 || st.App != "837" || !reflect.DeepEqual(st.Keys, []string{"VolumeUp", "down:Right"}) ||
		!reflect.DeepEqual(st.Launches, want) || !reflect.DeepEqual(st.Inputs, []Params{{{"q", "a"}}}) ||
		*st.Playing != (Playing{"837", "dQw4w9WgXcQ", "live", "play"}) || st.Launches[0].Params.Get("mediaType") != "live" {
		t.Errorf("%+v", st)
	}
	st.Keys[0], st.Launches[0].Params[0].Value, st.Playing.State = "changed", "changed", "changed" // a copy
	st.Inputs[0][0].Value = "changed"
	if st := s.State(); st.Keys[0] != "VolumeUp" || st.Launches[0].Params[0].Value != "dQw4w9WgXcQ" || st.Playing.State != "play" ||
		st.Inputs[0][0].Value != "a" {
		t.Errorf("not a copy: %+v", st)
	}
	for _, bad := range []map[string]any{{"kind": "box"}, {"volume": 101}, {"apps": []any{map[string]any{"id": "x", "name": "y", "version": 2}}}} {
		if err := s.Set(bad); err == nil {
			t.Errorf("%v: taken", bad)
		}
	}
	if st := s.State(); st.Kind != "tv" || st.Volume != 4 || len(st.Apps) != 14 {
		t.Errorf("changed: %+v", st)
	}
}

// What the retired Python simulator's own tests looked at, through ECP.
func TestECP(t *testing.T) {
	simtest.Turn(t)
	s := rokuOn(t, Options{})
	d := info(t, s)
	if d["model-name"] != "Roku TV" || d["is-tv"] != "true" || d["power-mode"] != "PowerOn" || d["tuner-type"] != "ATSC" ||
		d["user-device-name"] != "Living Room Roku TV" || d["keyed-developer-id"] != "" {
		t.Errorf("%v", d)
	}
	if status, ctype, body := ask(t, s, "GET", "/query/icon/12", ""); status != 200 || ctype != "image/png" || !strings.HasPrefix(body, "\x89PNG\r\n\x1a\n") {
		t.Errorf("icon: %d %s", status, ctype)
	}
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"POST", "/launch/424242", 404}, {"GET", "/launch/12", 405}, {"POST", "/keypress/NoSuchKey", 400},
		{"GET", "/keypress/Home", 405}, {"GET", "/query/icon/99999", 404}, {"POST", "/query/apps", 404},
	} {
		if status, _, _ := ask(t, s, c.method, c.path, ""); status != c.status {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, status, c.status)
		}
	}
	for _, k := range []string{"Lit_h", "Lit_%C3%A9", "Lit_%20", "Lit_x", "Backspace", "PowerOff", "Up", "Power", "InputHDMI2"} {
		ask(t, s, "POST", "/keypress/"+k, "")
	}
	if st := s.State(); st.Text != "hé " || st.Power != "PowerOn" || st.Input != "hdmi2" || st.App != "tvinput.hdmi2" {
		t.Errorf("%+v", st)
	}
	s.Set(map[string]any{"kind": "stick", "name": "Den"})
	if d := info(t, s); d["model-name"] != "Roku Streaming Stick 4K" || d["is-stick"] != "true" || d["user-device-name"] != "Den" || d["tuner-type"] != "" {
		t.Errorf("stick: %v", d)
	}
	if st := s.State(); st.Power != "PowerOn" || st.App != "" {
		t.Errorf("a stick has no power or inputs: %+v", st)
	}
	s.Set(map[string]any{"control": "limited"})
	if status, _, body := ask(t, s, "POST", "/keypress/Home", ""); status != 403 || body != limited {
		t.Errorf("limited: %d %q", status, body)
	}
	if status, _, _ := ask(t, s, "GET", "/query/device-info", ""); status != 200 {
		t.Errorf("limited device-info: %d", status)
	}
	s.Set(map[string]any{"control": "disabled"})
	if status, _, body := ask(t, s, "GET", "/", ""); status != 403 || body != "" {
		t.Errorf("disabled: %d %q", status, body)
	}
	if st := s.State(); st.Forbidden != 2 || st.Requests[len(st.Requests)-1] != "GET /" {
		t.Errorf("%+v", st)
	}
}

// What this one refuses where the Python one took it, and failed later (parity_test.go).
func TestSet_WhatTheOtherTook(t *testing.T) {
	simtest.Turn(t)
	s := rokuOn(t, Options{})
	for body, want := range map[string]string{
		"{bad json":            `{"error": "send a JSON object"}`,
		`{"volume": NaN}`:      `{"error": "send a JSON object"}`,
		"\xef\xbb\xbf{}":       `{"error": "send a JSON object"}`,
		"{\"text\": \"\xff\"}": `{"error": "send a JSON object"}`,
		`{"apps": [{"id": "x", "name": "y", "version": 2}]}`:    `{"error": "an app's version is a string"}`,
		`{"apps": [{"id": "x", "name": "y", "version": null}]}`: `{"error": "an app's version is a string"}`,
	} {
		if status, ctype, got := ask(t, s, "POST", "/_sim/set", body); status != 400 || ctype != "application/json" || got != want {
			t.Errorf("%q: %d %s %s", body, status, ctype, got)
		}
	}
	if st := s.State(); st.Text != "" || len(st.Apps) != 14 {
		t.Errorf("changed: %+v", st)
	}
}

// A method http.server had no handler for gets its 501, and the connection ends.
func TestUnsupportedMethod(t *testing.T) {
	simtest.Turn(t)
	s := rokuOn(t, Options{})
	c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	io.WriteString(c, "PATCH /keypress/Home HTTP/1.1\r\nHost: tv\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.Status != "501 Unsupported method ('PATCH')" || !resp.Close || resp.Header.Get("Content-Type") != "text/html;charset=utf-8" ||
		!strings.Contains(string(body), "<p>Message: Unsupported method ('PATCH').</p>") ||
		!strings.Contains(string(body), "<p>Error code explanation: 501 - Server does not support this operation.</p>") {
		t.Errorf("%s %v %s", resp.Status, resp.Header, body)
	}
	if st := s.State(); len(st.Requests) != 0 || len(st.Keys) != 0 {
		t.Errorf("it was taken: %+v", st)
	}
}

// With free ports it runs on 127.0.0.1 beside anything, as the Python suites run it, and says
// where.
func TestFreePorts(t *testing.T) {
	s := rokuOn(t, Options{Host: "127.0.0.1", Port: FreePort, SSDPPort: FreePort, Kind: "stick", Control: "limited"})
	if s.Port() == 0 || s.Port() == DefaultPort || s.SSDPPort() == 0 || s.SSDPPort() == DefaultSSDPPort {
		t.Fatalf("ports %d and %d", s.Port(), s.SSDPPort())
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	search := func(st string, wait time.Duration) (string, *net.UDPAddr, error) {
		t.Helper()
		if _, err := c.WriteToUDP([]byte("M-SEARCH * HTTP/1.1\r\nST: "+st+"\r\n\r\n"),
			&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: s.SSDPPort()}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetReadDeadline(time.Now().Add(wait)); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 2048)
		n, from, err := c.ReadFromUDP(buf)
		return string(buf[:n]), from, err
	}
	for _, service := range []string{"roku:ecp", "ssdp:all"} {
		body, from, err := search(service, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if !from.IP.Equal(net.IPv4(127, 0, 0, 1)) || from.Port != s.SSDPPort() {
			t.Errorf("SSDP answer came from %s; want 127.0.0.1:%d", from, s.SSDPPort())
		}
		if !strings.HasPrefix(body, "HTTP/1.1 200 OK\r\n") {
			t.Errorf("%s: invalid SSDP response status: %q", service, body)
		}
		for _, want := range []string{
			fmt.Sprintf("LOCATION: http://127.0.0.1:%d/\r\n", s.Port()),
			"USN: uuid:roku:ecp:X00000SIM001\r\n",
			"ST: roku:ecp\r\n",
			"SERVER: Roku/",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q in %q", service, want, body)
			}
		}
	}
	noAnswer := func(service string) {
		t.Helper()
		if body, _, err := search(service, time.Second); err == nil || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("%s: reply %q, error %v; want no answer", service, body, err)
		}
	}
	noAnswer("urn:schemas-upnp-org:device:MediaRenderer:1")
	if err := s.Set(map[string]any{"ssdp": false}); err != nil {
		t.Fatal(err)
	}
	noAnswer("roku:ecp")
	if st := s.State(); st.Kind != "stick" || st.Control != "limited" {
		t.Errorf("%+v", st)
	}
}

// Closed, its ports are free for the next.
func TestClose(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s.Close()
	again := rokuOn(t, Options{Host: s.Host()})
	if status, _, _ := ask(t, again, "GET", "/", ""); status != 200 {
		t.Errorf("%d", status)
	}
}

func TestRefuses(t *testing.T) {
	for _, opts := range []Options{
		{Host: "192.0.2.40"}, {Host: "10.0.0.1", Join: "10.0.0.2"}, {Host: "localhost"}, {Kind: "box"}, {Control: "off"},
		{Port: -2}, {SSDPPort: 70000},
	} {
		if s, err := Start(opts); err == nil {
			s.Close()
			t.Errorf("%+v: started", opts)
		}
	}
}

// Set refuses what has no JSON form, or more nesting than /_sim/set takes, rather than panic;
// and changes nothing.
func TestSet_NoJSONForm(t *testing.T) {
	simtest.Turn(t)
	s := rokuOn(t, Options{})
	before := s.State()
	deep := any("x")
	for range 100_000 {
		deep = []any{deep}
	}
	for _, v := range []any{math.NaN(), math.Inf(-1), make(chan int), func() {}, deep} {
		if err := s.Set(map[string]any{"volume": 7, "x": v}); err == nil {
			t.Errorf("%T was taken", v)
		}
	}
	if after := s.State(); !reflect.DeepEqual(before, after) {
		t.Errorf("it changed:\n%+v\n%+v", before, after)
	}
}
