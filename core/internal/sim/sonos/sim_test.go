//go:build linux || darwin

package sonos

import (
	"bufio"
	"encoding/xml"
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

func sonosOn(t *testing.T, opts Options) *Sim {
	t.Helper()
	s, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// ask is one request: its status, content type and body.
func ask(t *testing.T, s *Sim, method, path, action, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(method, fmt.Sprintf("http://%s:%d%s", s.Host(), s.Port(), path), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if action != "" {
		req.Header.Set("SOAPACTION", action)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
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

// soapCall is an action as SoCo sends it: the status, and the answer's arguments.
func soapCall(t *testing.T, s *Sim, svc, name, args string) (int, map[string]string) {
	t.Helper()
	urn := "urn:schemas-upnp-org:service:" + svc + ":1"
	status, _, body := ask(t, s, "POST", control[svc], `"`+urn+"#"+name+`"`, soapBody(urn, name, args))
	var env struct {
		Body struct {
			Inner struct {
				Fields []struct {
					XMLName xml.Name
					Text    string `xml:",chardata"`
				} `xml:",any"`
			} `xml:",any"`
		}
	}
	if err := xml.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("%d %q: %v", status, body, err)
	}
	out := map[string]string{}
	for _, f := range env.Body.Inner.Fields {
		out[f.XMLName.Local] = f.Text
	}
	return status, out
}

// A test of Beam would use it like this: from the test's own process, through its methods.
func TestFromGo(t *testing.T) {
	simtest.Turn(t)
	s := sonosOn(t, Options{})
	if err := s.Set(map[string]any{"name": "Kitchen", "volume": 40, "errors": map[string]any{"GetMute": 501}}); err != nil {
		t.Fatal(err)
	}
	if status, out := soapCall(t, s, "RenderingControl", "SetRelativeVolume", master+"<Adjustment>-15</Adjustment>"); status != 200 || out["NewVolume"] != "25" {
		t.Errorf("SetRelativeVolume: %d %v", status, out)
	}
	if status, out := soapCall(t, s, "RenderingControl", "GetMute", master); status != 500 || out["faultstring"] != "UPnPError" {
		t.Errorf("GetMute: %d %v", status, out)
	}
	if status, out := soapCall(t, s, "DeviceProperties", "GetZoneAttributes", ""); status != 200 || out["CurrentZoneName"] != "Kitchen" {
		t.Errorf("GetZoneAttributes: %d %v", status, out)
	}
	soapCall(t, s, "AVTransport", "Seek", "<InstanceID>0</InstanceID>")
	st := s.State()
	if st.Volume != 25 || st.Name != "Kitchen" || st.Errors["GetMute"] != "501" || !reflect.DeepEqual(st.Unknown, []string{"AVTransport#Seek"}) ||
		len(st.Actions) != 4 || st.Actions[0].Action != "SetRelativeVolume" || st.Actions[0].Args.Get("Adjustment") != "-15" ||
		st.Actions[0].Agent != "Go-http-client/1.1" {
		t.Errorf("%+v", st)
	}
	// It's a copy
	st.Actions[0].Args[0].Value = "x"
	st.Silent = append(st.Silent, "y")
	if again := s.State(); again.Actions[0].Args[0].Value != "0" || len(again.Silent) != 0 {
		t.Errorf("the state was shared: %+v", again)
	}
	if err := s.Set(map[string]any{"clear": true}); err != nil || len(s.State().Actions) != 0 {
		t.Errorf("clear: %v %+v", err, s.State())
	}
	if err := s.Set(map[string]any{"volume": true}); err == nil || err.Error() != "volume: 0-100" {
		t.Errorf("a bool volume: %v", err)
	}
	if err := s.Set(map[string]any{"errors": map[string]any{"GetVolume": false}}); err == nil {
		t.Error("a bool error code was taken")
	}
}

// Its address, its room and its volume, as the program's options give them.
func TestOptions(t *testing.T) {
	simtest.Turn(t)
	s := sonosOn(t, Options{Host: "127.0.0.1", Port: FreePort})
	st := s.State()
	if s.Port() == 0 || s.Port() == DefaultPort || st.Name != "Den" || st.Volume != 25 || st.Playback != "PLAYING" ||
		st.UID != "RINCON_0200009A4A6D0"+strconv.Itoa(s.Port()) {
		t.Errorf("%d %+v", s.Port(), st)
	}
	// The MAC and serial are the Python one's for the address
	if status, out := soapCall(t, s, "DeviceProperties", "GetZoneInfo", ""); status != 200 || out["MACAddress"] != "02:00:00:9A:4A:6D" ||
		out["SerialNumber"] != "02-00-00-9A-4A-6D:9" || out["IPAddress"] != "127.0.0.1" {
		t.Errorf("%d %v", status, out)
	}
	zero := 0
	if s := sonosOn(t, Options{Host: "127.0.0.1", Port: FreePort, Name: "Office", Volume: &zero}); s.State().Name != "Office" || s.State().Volume != 0 {
		t.Errorf("%+v", s.State())
	}
	for _, v := range []int{-1, 101} {
		if _, err := Start(Options{Host: "127.0.0.1", Port: FreePort, Volume: &v}); err == nil {
			t.Errorf("volume %d was taken", v)
		}
	}
	for _, opts := range []Options{{Host: "192.0.2.1"}, {Host: "0.0.0.0"}, {Host: "localhost"}, {Port: 65536}, {Port: -2}} {
		if s, err := Start(opts); err == nil {
			s.Close()
			t.Errorf("%+v was taken", opts)
		}
	}
}

// "huge" is left out of the transcripts, being 128 KiB: here is what it sends.
func TestHuge(t *testing.T) {
	simtest.Turn(t)
	s := sonosOn(t, Options{})
	if err := s.Set(map[string]any{"garbled": map[string]any{"GetVolume": "huge"}}); err != nil {
		t.Fatal(err)
	}
	urn := "urn:schemas-upnp-org:service:RenderingControl:1"
	status, ctype, body := ask(t, s, "POST", control["RenderingControl"], urn+"#GetVolume", soapBody(urn, "GetVolume", master))
	want := "<Padding>" + strings.Repeat(" ", 128*1024) + "</Padding><CurrentVolume>25</CurrentVolume>"
	if status != 200 || ctype != soap || body != want {
		t.Errorf("%d %s, %d bytes", status, ctype, len(body))
	}
}

// A silent action is answered when the simulator closes, and not before; and Close doesn't
// wait the 30 s out.
func TestSilent(t *testing.T) {
	simtest.Turn(t)
	s := sonosOn(t, Options{})
	if err := s.Set(map[string]any{"silent": []any{"*"}}); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: s\r\nSOAPACTION: %s#GetVolume\r\nContent-Length: 0\r\n\r\n", control["RenderingControl"], rc)
	c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := c.Read(make([]byte, 1)); n != 0 || !isTimeout(err) {
		t.Fatalf("it answered: %d %v", n, err)
	}
	if st := s.State(); len(st.Actions) != 1 || st.Actions[0].Action != "GetVolume" {
		t.Errorf("%+v", st)
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close waited for the silent answer")
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("after Close: %d %v", n, err)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// A method http.server had no handler for gets its 501, and the connection ends; HEAD's has no
// body.
func TestUnsupportedMethod(t *testing.T) {
	simtest.Turn(t)
	s := sonosOn(t, Options{})
	for _, method := range []string{"PUT", "DELETE", "OPTIONS", "PATCH", "HEAD"} {
		c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.Port())))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "%s /xml/device_description.xml HTTP/1.1\r\nHost: s\r\n\r\n", method)
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, &http.Request{Method: method})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		rest, _ := io.ReadAll(br)
		message := "Unsupported method ('" + method + "')"
		if resp.Status != "501 "+message || !resp.Close || resp.Header.Get("Content-Type") != "text/html;charset=utf-8" ||
			resp.Header.Get("Content-Length") == "0" || len(rest) != 0 {
			t.Errorf("%s: %s %v %q", method, resp.Status, resp.Header, rest)
		}
		if method != "HEAD" && (!strings.Contains(string(body), "<p>Message: "+message+".</p>") ||
			!strings.Contains(string(body), "<p>Error code explanation: 501 - Server does not support this operation.</p>")) {
			t.Errorf("%s: %s", method, body)
		}
		c.Close()
	}
	if st := s.State(); len(st.Actions) != 0 {
		t.Errorf("it was taken: %+v", st)
	}
}

// The bodies SOAP arguments come in, read as the Python one's regular expressions read them.
func TestArguments(t *testing.T) {
	for _, c := range []struct {
		text string
		want Args
	}{
		{"<u:A x='1'><B>1</B><C>2</C></u:A>", Args{{"B", "1"}, {"C", "2"}}},
		{"<A><B>1</B><B>2</B><C>3</C></A>", Args{{"B", "2"}, {"C", "3"}}},
		{"<A><B><D>1</D></B></A>", Args{{"D", "1"}}},
		{"<A><B>1</b></A>", Args{}},
		{"<A><x:B>1</x:B></A>", Args{}},
		{"<AB><B>1</B></AB>", Args{}},
		{"<A>\n<B>1\n2</B>\n</A>", Args{{"B", "1\n2"}}},
		{"<A/><B>1</B></A>", Args{{"B", "1"}}},
		{"<A><B>1</B></A><A><C>2</C></A>", Args{{"B", "1"}, {"C", "2"}}},
		{"<x:y:A><B>1</B></x:y:A>", Args{}},
		{"<é:A><B>1</B></é:A>", Args{{"B", "1"}}},
		{"<Aé><B>1</B></Aé>", Args{}},
		{"<A><B>1</B>", Args{}},
		{"<A><<B>1</B>></A>", Args{{"B", "1"}}},
		{"<A><B>a&amp;b</B><É>x</É></A>", Args{{"B", "a&amp;b"}, {"É", "x"}}},
		{"<A><B></B></A>", Args{{"B", ""}}},
		{"<u:A><B>1</B></A></u:A>", Args{{"B", "1"}}},
	} {
		if got := arguments(c.text, "A"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
}

func TestSOAPAction(t *testing.T) {
	for h, want := range map[string][2]string{
		`"u#A"`: {"u", "A"}, `u#A`: {"u", "A"}, ` "u#A" `: {"u", "A"}, `"u#A`: {"u", "A"}, `u#A"`: {"u", "A"},
		`""u#A"`: {}, `"u#A""`: {}, `u#`: {}, `#A`: {}, `u`: {}, `u#A#B`: {}, `u#A B`: {}, `u"x#A`: {}, `u#é`: {"u", "é"},
		"\u0085u#A ": {"u", "A"}, `u x#A`: {"u x", "A"},
	} {
		urn, name, ok := soapAction(h)
		if ok != (want[0] != "") || urn != want[0] || name != want[1] {
			t.Errorf("%q: %q %q %v", h, urn, name, ok)
		}
	}
}

// Set refuses what has no JSON form, or more nesting than /_sim/set takes, rather than panic;
// and changes nothing.
func TestSet_NoJSONForm(t *testing.T) {
	simtest.Turn(t)
	s := sonosOn(t, Options{})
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
