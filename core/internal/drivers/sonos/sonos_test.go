package sonos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// fake is a Sonos on 127.0.0.1: each action's reply, by action ("" for the usual one), and
// what it was sent.
type fake struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	got     []request
	replies map[string]func(w http.ResponseWriter)
	volume  int
	muted   bool
	state   string
}

type request struct {
	path, action, soapAction, contentType, body string
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, replies: map[string]func(http.ResponseWriter){}, volume: 25, state: "PLAYING"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(f.srv.Listener.Addr().(*net.TCPAddr).Port))
	return f
}

var actionRe = regexp.MustCompile(`#(\w+)"$`)

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m := actionRe.FindStringSubmatch(r.Header.Get("Soapaction"))
	action := ""
	if m != nil {
		action = m[1]
	}
	f.mu.Lock()
	f.got = append(f.got, request{r.URL.Path, action, r.Header.Get("Soapaction"), r.Header.Get("Content-Type"),
		string(body)})
	reply := f.replies[action]
	f.mu.Unlock()
	if reply != nil {
		reply(w)
		return
	}
	arg := func(name string) string {
		m := regexp.MustCompile("<" + name + ">([^<]*)</" + name + ">").FindStringSubmatch(string(body))
		if m == nil {
			return ""
		}
		return m[1]
	}
	out := ""
	f.mu.Lock()
	switch action {
	case "GetVolume":
		out = fmt.Sprintf("<CurrentVolume>%d</CurrentVolume>", f.volume)
	case "SetVolume":
		f.volume, _ = strconv.Atoi(arg("DesiredVolume"))
	case "SetRelativeVolume":
		n, _ := strconv.Atoi(arg("Adjustment"))
		f.volume = max(0, min(100, f.volume+n))
		out = fmt.Sprintf("<NewVolume>%d</NewVolume>", f.volume)
	case "GetMute":
		out = map[bool]string{true: "<CurrentMute>1</CurrentMute>", false: "<CurrentMute>0</CurrentMute>"}[f.muted]
	case "SetMute":
		f.muted = arg("DesiredMute") == "1"
	case "GetTransportInfo":
		out = "<CurrentTransportState>" + f.state + "</CurrentTransportState>"
	}
	f.mu.Unlock()
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope><s:Body><u:%sResponse>%s</u:%sResponse></s:Body></s:Envelope>`,
		action, out, action)
}

func (f *fake) on(action string, reply func(w http.ResponseWriter)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[action] = reply
}

func (f *fake) actions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var a []string
	for _, r := range f.got {
		a = append(a, r.action)
	}
	return a
}

func (f *fake) last() request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got[len(f.got)-1]
}

func open(t *testing.T, host string) *Speaker {
	t.Helper()
	sp, err := device.OpenSpeaker(device.SpeakerConfig{Name: "arc", Kind: "sonos", Host: host})
	if err != nil {
		t.Fatal(err)
	}
	return sp.(*Speaker)
}

var ctx = context.Background()

// The request is sonos.py's, byte for byte: the envelope, the path and the SOAPACTION.
func TestTheRequest(t *testing.T) {
	f := newFake(t)
	sp := open(t, "127.0.0.1")
	if err := sp.SetVolume(ctx, device.VolumeChange{To: 30}); err != nil {
		t.Fatal(err)
	}
	r := f.last()
	want := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
		`<u:SetVolume xmlns:u="urn:schemas-upnp-org:service:RenderingControl:1"><InstanceID>0</InstanceID>` +
		`<Channel>Master</Channel><DesiredVolume>30</DesiredVolume></u:SetVolume></s:Body></s:Envelope>`
	if r.body != want {
		t.Errorf("body\n%s\nwant\n%s", r.body, want)
	}
	if r.path != "/MediaRenderer/RenderingControl/Control" || r.contentType != `text/xml; charset="utf-8"` ||
		r.soapAction != `"urn:schemas-upnp-org:service:RenderingControl:1#SetVolume"` {
		t.Errorf("request %+v", r)
	}
	if _, err := sp.Playback(ctx); err != nil {
		t.Fatal(err)
	}
	r = f.last()
	if r.path != "/MediaRenderer/AVTransport/Control" ||
		!strings.Contains(r.body, `<u:GetTransportInfo xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><InstanceID>0</InstanceID></u:GetTransportInfo>`) {
		t.Errorf("request %+v", r)
	}
	// an argument is escaped as saxutils.escape does it: &, < and > only
	if got := string(envelope(avTransport, "X", []arg{{"A", `<&>"'`}})); !strings.Contains(got, `<A>&lt;&amp;&gt;"'</A>`) {
		t.Errorf("escaped: %s", got)
	}
}

func TestVolumeMuteAndPlayback(t *testing.T) {
	f := newFake(t)
	sp := open(t, "127.0.0.1")
	if v, err := sp.Volume(ctx); err != nil || v != (device.Volume{Level: 25, Known: true}) {
		t.Errorf("Volume = %+v, %v", v, err)
	}
	for _, c := range []struct {
		change device.VolumeChange
		want   int
	}{{device.VolumeChange{To: 150}, 100}, {device.VolumeChange{To: -5}, 0}, {device.VolumeChange{To: 40}, 40},
		{device.VolumeChange{Step: 5}, 45}, {device.VolumeChange{Step: -50}, 0}} {
		if err := sp.SetVolume(ctx, c.change); err != nil || f.volume != c.want {
			t.Errorf("SetVolume(%+v): volume %d, %v; want %d", c.change, f.volume, err, c.want)
		}
	}
	if got := f.actions(); strings.Join(got, " ") != "GetVolume SetVolume SetVolume SetVolume SetRelativeVolume SetRelativeVolume" {
		t.Errorf("actions %q", got)
	}
	if err := sp.Mute(ctx, true); err != nil || !f.muted {
		t.Errorf("Mute: %v", err)
	}
	if m, err := sp.Muted(ctx); err != nil || !m {
		t.Errorf("Muted = %v, %v", m, err)
	}
	if err := sp.Mute(ctx, false); err != nil || f.muted {
		t.Errorf("unmute: %v", err)
	}
	if !strings.Contains(f.last().body, "<DesiredMute>0</DesiredMute>") {
		t.Errorf("unmute sent %s", f.last().body)
	}
	f.state = "PAUSED_PLAYBACK"
	if p, err := sp.Playback(ctx); err != nil || p != "PAUSED_PLAYBACK" {
		t.Errorf("Playback = %q, %v", p, err)
	}
}

func TestStatusLeavesOutWhatFails(t *testing.T) {
	f := newFake(t)
	f.muted = true
	sp := open(t, "127.0.0.1")
	st, err := sp.Status(ctx)
	want := device.SpeakerStatus{Volume: device.Volume{Level: 25, Known: true, Muted: true}, Playback: "PLAYING",
		Answered: device.SpeakerAnswered{Volume: true, Mute: true, Playback: true}}
	if err != nil || st != want {
		t.Errorf("Status = %+v, %v", st, err)
	}
	fault := func(w http.ResponseWriter) { w.WriteHeader(500) }
	f.on("GetVolume", fault)
	f.on("GetTransportInfo", fault)
	st, err = sp.Status(ctx)
	want = device.SpeakerStatus{Volume: device.Volume{Muted: true}, Answered: device.SpeakerAnswered{Mute: true}}
	if err != nil || st != want {
		t.Errorf("Status = %+v, %v", st, err)
	}
	f.on("GetMute", fault)
	if st, err = sp.Status(ctx); !errors.Is(err, device.ErrRefused) || st != (device.SpeakerStatus{}) {
		t.Errorf("nothing answered: %+v, %v", st, err)
	}
}

func fault(code int) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(500)
		fmt.Fprintf(w, `<s:Envelope><s:Body><s:Fault><detail><UPnPError><errorCode>%d</errorCode></UPnPError>`+
			`</detail></s:Fault></s:Body></s:Envelope>`, code)
	}
}

func TestRefusals(t *testing.T) {
	f := newFake(t)
	sp := open(t, "127.0.0.1")
	f.on("GetVolume", fault(501))
	f.on("SetMute", func(w http.ResponseWriter) { http.Error(w, "Service Unavailable", 503) })
	f.on("SetVolume", func(w http.ResponseWriter) { // any script's digits, as Python's \d
		w.WriteHeader(500)
		io.WriteString(w, "<errorCode>٤٠٢</errorCode>")
	})
	moved := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { moved = true }))
	defer elsewhere.Close()
	f.on("GetTransportInfo", func(w http.ResponseWriter) {
		w.Header().Set("Location", elsewhere.URL)
		w.WriteHeader(307)
	})
	for _, c := range []struct {
		call func() error
		want string
	}{
		{func() error { _, err := sp.Volume(ctx); return err }, "the speaker refused GetVolume (UPnP error 501)"},
		{func() error { return sp.Mute(ctx, true) }, "the speaker refused SetMute (HTTP 503)"},
		{func() error { return sp.SetVolume(ctx, device.VolumeChange{To: 3}) }, "the speaker refused SetVolume (UPnP error ٤٠٢)"},
		// a redirect isn't followed: it's a refusal like any status that isn't 2xx
		{func() error { _, err := sp.Playback(ctx); return err }, "the speaker refused GetTransportInfo (HTTP 307)"},
	} {
		err := c.call()
		if !errors.Is(err, device.ErrRefused) || err.Error() != c.want {
			t.Errorf("%v, want %q", err, c.want)
		}
	}
	if moved {
		t.Error("the redirect was followed")
	}
}

func TestRepliesWithoutTheAnswer(t *testing.T) {
	f := newFake(t)
	sp := open(t, "127.0.0.1")
	f.on("GetVolume", func(w http.ResponseWriter) { io.WriteString(w, "<html>\x1b[2Jnot a Sonos</html>") })
	f.on("SetRelativeVolume", func(w http.ResponseWriter) { io.WriteString(w, "<NewVolume>²</NewVolume>") })
	f.on("GetMute", func(w http.ResponseWriter) { io.WriteString(w, "<CurrentMute>") })
	if _, err := sp.Volume(ctx); !errors.Is(err, device.ErrBadReply) || err.Error() != "the speaker's reply had no CurrentVolume" {
		t.Errorf("junk: %v", err)
	}
	if err := sp.SetVolume(ctx, device.VolumeChange{Step: 5}); err == nil || err.Error() != "the speaker's reply had no NewVolume" {
		t.Errorf("not a number: %v", err)
	}
	if _, err := sp.Muted(ctx); err == nil || err.Error() != "the speaker's reply had no CurrentMute" {
		t.Errorf("no mute: %v", err)
	}
	// the answer past 64 KiB isn't read
	f.on("GetVolume", func(w http.ResponseWriter) {
		io.WriteString(w, "<Padding>"+strings.Repeat(" ", 128*1024)+"</Padding><CurrentVolume>25</CurrentVolume>")
	})
	if _, err := sp.Volume(ctx); err == nil || err.Error() != "the speaker's reply had no CurrentVolume" {
		t.Errorf("huge: %v", err)
	}
	// as Python's int(): whitespace around it, any script's digits
	f.on("GetVolume", func(w http.ResponseWriter) { io.WriteString(w, "<CurrentVolume> ٢٥\n</CurrentVolume>") })
	if v, err := sp.Volume(ctx); err != nil || v.Level != 25 {
		t.Errorf("Volume = %+v, %v", v, err)
	}
	// what it says is made printable
	f.on("GetTransportInfo", func(w http.ResponseWriter) {
		io.WriteString(w, "<CurrentTransportState>PLAY\x1b]0;owned\x07ING\t </CurrentTransportState>")
	})
	if p, err := sp.Playback(ctx); err != nil || p != "PLAY]0;ownedING" {
		t.Errorf("Playback = %q, %v", p, err)
	}
}

var noAnswer = regexp.MustCompile(`^no answer from the Sonos at 127\.0\.0\.1 \(.+\)$`)

func TestNoAnswer(t *testing.T) {
	// nothing at the address
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(port))
	// Python's words: [Errno 111] on Linux, 61 on macOS
	refused := fmt.Sprintf("[Errno %d] Connection refused", int(syscall.ECONNREFUSED))
	_, err = open(t, "127.0.0.1").Volume(ctx)
	if !errors.Is(err, device.ErrNoAnswer) || !noAnswer.MatchString(err.Error()) ||
		!strings.Contains(err.Error(), "(<urlopen error "+refused+">)") {
		t.Errorf("refused: %v", err)
	}

	// silence: no more than the call's time. The request was sent, so it's http.client's
	// own words, bare, as urllib leaves them (not "<urlopen error timed out>")
	f := newFake(t)
	sp := open(t, "127.0.0.1")
	callTimeout = 300 * time.Millisecond
	defer func() { callTimeout = 5 * time.Second }()
	done := make(chan struct{})
	defer close(done)
	f.on("GetVolume", func(http.ResponseWriter) { <-done })
	start := time.Now()
	_, err = sp.Volume(ctx)
	if !errors.Is(err, device.ErrNoAnswer) || err.Error() != "no answer from the Sonos at 127.0.0.1 (timed out)" ||
		time.Since(start) > 3*time.Second {
		t.Errorf("silence: %v after %v", err, time.Since(start))
	}

	// a speaker that reads the request and hangs up, or sends a malformed status line
	for reply, want := range map[string]string{
		"":                        "(Remote end closed connection without response)",
		"HTTP/1.1 abc OK\r\n\r\n": "(HTTP/1.1 abc OK)", /* the line, made printable */
	} {
		t.Run(want, func(t *testing.T) {
			port := rawServer(t, reply)
			t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(port))
			_, err := open(t, "127.0.0.1").Volume(ctx)
			if !errors.Is(err, device.ErrNoAnswer) || err.Error() != "no answer from the Sonos at 127.0.0.1 "+want {
				t.Errorf("%q", err)
			}
		})
	}

	// a reply that isn't HTTP: what it said, made printable
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	go func() {
		for {
			c, err := raw.Accept()
			if err != nil {
				return
			}
			c.Read(make([]byte, 4096)) // the request (a few hundred bytes, in one write)
			io.WriteString(c, "\x1b[2J\x1b]0;owned\x07 device nonsense\r\n\r\n")
			c.Close()
		}
	}()
	t.Setenv("BEAM_SONOS_PORT", strconv.Itoa(raw.Addr().(*net.TCPAddr).Port))
	err = open(t, "127.0.0.1").Mute(ctx, true)
	if !errors.Is(err, device.ErrNoAnswer) || !noAnswer.MatchString(err.Error()) ||
		!strings.Contains(err.Error(), "device nonsense") || strings.ContainsAny(err.Error(), "\x1b\x07") {
		t.Errorf("not HTTP: %q", err)
	}
}

// A proxy in the environment isn't used: a speaker is on the LAN (sonos.py's urllib took
// HTTP_PROXY; the Go driver differs from it here). With a proxy listening on loopback, the
// one dial is still to the speaker's address (a documentation one, which the dial stops).
// Connecting, or looking the speaker's name up, goes no further than the action it was for.
func TestNoDialOutlivesItsCall(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	ended := make(chan struct{})
	dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		close(ended)
		return nil, ctx.Err()
	}
	sp, err := New(device.SpeakerConfig{Kind: "sonos", Host: "den.local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel) // long before callTimeout
	if _, err := sp.Volume(ctx); err == nil {
		t.Error("a volume")
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Error("still connecting")
	}
}

// What dials knows how long the call has, though net/http doesn't tell it.
func TestDialKnowsItsTime(t *testing.T) {
	was := dial
	defer func() { dial = was }()
	var left time.Duration
	dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		end, _ := ctx.Deadline()
		left = time.Until(end)
		return nil, errors.New("not now")
	}
	sp, err := New(device.SpeakerConfig{Kind: "sonos", Host: "den.local"})
	if err != nil {
		t.Fatal(err)
	}
	sp.Volume(context.Background())
	if left <= callTimeout/2 || left > callTimeout {
		t.Errorf("%v left of %v", left, callTimeout)
	}
}

func TestNoProxy(t *testing.T) {
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", "http://"+proxy.Addr().String())
	t.Setenv("http_proxy", "http://"+proxy.Addr().String())
	t.Setenv("BEAM_SONOS_PORT", "")
	var dialed []string
	was := dial
	defer func() { dial = was }()
	dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return nil, errors.New("not dialing")
	}
	open(t, "192.0.2.1").Volume(ctx)
	for _, host := range []string{"fe80::1%eth0", "[fe80::1%eth0]", "fe80::1%99", "fe80::1"} { // a link-local one's interface too
		open(t, host).Volume(ctx)
	}
	if got := strings.Join(dialed, " "); got != "192.0.2.1:1400 [fe80::1%eth0]:1400 [fe80::1%eth0]:1400 [fe80::1%99]:1400 [fe80::1]:1400" {
		t.Errorf("dialed %q", got)
	}
}

func TestSetup(t *testing.T) {
	t.Setenv("BEAM_SONOS_PORT", "")
	sp := open(t, "::1")
	if sp.addr != "[::1]" || sp.port != 1400 || sp.Info() != (device.Info{Kind: "sonos", Name: "arc", Host: "::1"}) {
		t.Errorf("%+v", sp)
	}
	if sp := open(t, "[fe80::1]"); sp.addr != "[fe80::1]" {
		t.Errorf("bracketed: %q", sp.addr)
	}
	if sp := open(t, "den.local"); sp.addr != "den.local" {
		t.Errorf("a name: %q", sp.addr)
	}
	t.Setenv("BEAM_SONOS_PORT", " 1401 ")
	if sp := open(t, "127.0.0.1"); sp.port != 1401 {
		t.Errorf("port %d", sp.port)
	}
	for _, bad := range []string{"x", "-1", "70000"} {
		t.Setenv("BEAM_SONOS_PORT", bad)
		if _, err := device.OpenSpeaker(device.SpeakerConfig{Kind: "sonos", Host: "127.0.0.1"}); err == nil {
			t.Errorf("BEAM_SONOS_PORT=%q taken", bad)
		}
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{"PLAYING": "PLAYING", "a\x1b[2Jb": "a[2Jb", "tab\there": "tabhere",
		"x y z": "xyz", "é ü 日本": "é ü 日本", "\x7f​": ""} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]int{"0": 0, "25": 25, "007": 7, "٢٥": 25, "2147483648": 1 << 31, "9223372036854775807": math.MaxInt} {
		if got, ok := digits(in); !ok || got != want {
			t.Errorf("digits(%q) = %d %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "²", "-1", "1.5", "9223372036854775808", "9999999999999999999999"} {
		if _, ok := digits(in); ok {
			t.Errorf("digits(%q) is a number", in)
		}
	}
}

// rawServer answers every connection with reply, once it has read the request, and hangs up.
func rawServer(t *testing.T, reply string) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Read(make([]byte, 4096))
			io.WriteString(c, reply)
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}
