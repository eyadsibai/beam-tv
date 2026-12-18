//go:build linux || darwin

package musiccast

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

func mcOn(t *testing.T, opts Options) *Sim {
	t.Helper()
	s, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// call is one YXC call's answer.
func call(t *testing.T, s *Sim, path string) map[string]any {
	t.Helper()
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(fmt.Sprintf("http://%s:%d/YamahaExtendedControl/v1/%s", s.Host(), s.Port(), path))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return out
}

// A test of Beam would use it like this: from the test's own process, through its methods.
func TestFromGo(t *testing.T) {
	simtest.Turn(t)
	s := mcOn(t, Options{})
	if err := s.Set(map[string]any{"zones": map[string]any{"zone2": map[string]any{"volume": 10, "mute": true}}}); err != nil {
		t.Fatal(err)
	}
	if out := call(t, s, "zone2/setVolume?volume=60"); out["response_code"] != 0.0 {
		t.Errorf("%v", out)
	}
	if out := call(t, s, "zone2/setVolume?volume=61"); out["response_code"] != 4.0 {
		t.Errorf("%v", out)
	}
	if out := call(t, s, "zone3/getStatus"); out["response_code"] != 3.0 {
		t.Errorf("%v", out)
	}
	st := s.State()
	if !reflect.DeepEqual(st.Zones, map[string]Zone{"main": {0, 161, 1, 80, false}, "zone2": {0, 60, 2, 60, true}}) ||
		st.Mode != "ok" || st.Code != 0 || st.NoRange || len(st.Requests) != 3 ||
		st.Requests[0] != (Request{"/YamahaExtendedControl/v1/zone2/setVolume?volume=60", "Go-http-client/1.1"}) {
		t.Errorf("%+v", st)
	}
	st.Requests[0].Path = "x"
	if again := s.State(); again.Requests[0].Path == "x" {
		t.Error("the state was shared")
	}
	if err := s.Set(map[string]any{"code": 5, "no_range": true, "clear": true}); err != nil {
		t.Fatal(err)
	}
	if out := call(t, s, "main/getStatus"); !reflect.DeepEqual(out, map[string]any{"response_code": 5.0}) {
		t.Errorf("%v", out)
	}
	if st := s.State(); st.Code != 5 || !st.NoRange || len(st.Requests) != 1 {
		t.Errorf("%+v", st)
	}
	for _, bad := range []map[string]any{{"code": true}, {"mode": "loud"}, {"zones": map[string]any{"main": map[string]any{"volume": 1.5}}},
		{"x": math.NaN()}} {
		if err := s.Set(bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	// A number past an int's range is the nearest
	if err := s.Set(map[string]any{"reset": true, "zones": map[string]any{"main": map[string]any{"max": json.Number("1" + strings.Repeat("0", 40))}}}); err != nil {
		t.Fatal(err)
	}
	if z := s.State().Zones["main"]; z.Max != math.MaxInt || z.Volume != 80 {
		t.Errorf("%+v", z)
	}
}

// Its port, and the addresses it refuses.
func TestOptions(t *testing.T) {
	simtest.Turn(t)
	s := mcOn(t, Options{Host: "127.0.0.1"})
	if s.Port() == 0 || s.Host() != "127.0.0.1" {
		t.Errorf("%s:%d", s.Host(), s.Port())
	}
	if out := call(t, s, "main/getStatus"); out["volume"] != 80.0 {
		t.Errorf("%v", out)
	}
	for _, opts := range []Options{{Host: "192.0.2.1"}, {Host: "0.0.0.0"}, {Host: "localhost"}, {Port: 65536}, {Port: -1}} {
		if s, err := Start(opts); err == nil {
			s.Close()
			t.Errorf("%+v was taken", opts)
		}
	}
}

// A silent answer and a dripping one end when the simulator closes, which doesn't wait for
// them.
func TestClose(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	for _, mode := range []string{"silent", "drip"} {
		if err := s.Set(map[string]any{"mode": mode}); err != nil {
			t.Fatal(err)
		}
		c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.Port())))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprintf(c, "GET /YamahaExtendedControl/v1/main/getStatus HTTP/1.1\r\nHost: s\r\n\r\n")
		conns = append(conns, c)
		for deadline := time.Now().Add(10 * time.Second); len(s.State().Requests) < len(conns); { // taken in this mode
			if time.Now().After(deadline) {
				t.Fatal("the request never came")
			}
			time.Sleep(time.Millisecond)
		}
	}
	// The drip has begun
	conns[1].SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conns[1]), nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v %v", resp, err)
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close waited for the answers")
	}
	if b, err := io.ReadAll(resp.Body); err == nil || len(b) >= int(resp.ContentLength) {
		t.Errorf("the drip ended whole: %q %v", b, err)
	}
	conns[0].SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := conns[0].Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("the silent one after Close: %d %v", n, err)
	}
}

// A method http.server had no handler for gets its 501, and the connection ends; HEAD's has no
// body.
func TestUnsupportedMethod(t *testing.T) {
	simtest.Turn(t)
	s := mcOn(t, Options{})
	for _, method := range []string{"PUT", "DELETE", "OPTIONS", "HEAD"} {
		c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.Port())))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "%s /YamahaExtendedControl/v1/main/getStatus HTTP/1.1\r\nHost: s\r\n\r\n", method)
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, &http.Request{Method: method})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		rest, _ := io.ReadAll(br)
		message := "Unsupported method ('" + method + "')"
		if resp.Status != "501 "+message || !resp.Close || len(rest) != 0 {
			t.Errorf("%s: %s %v %q", method, resp.Status, resp.Header, rest)
		}
		if method != "HEAD" && !strings.Contains(string(body), "<p>Message: "+message+".</p>") {
			t.Errorf("%s: %s", method, body)
		}
		c.Close()
	}
	if st := s.State(); len(st.Requests) != 0 {
		t.Errorf("it was taken: %+v", st.Requests)
	}
}
