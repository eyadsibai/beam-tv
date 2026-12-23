//go:build linux || darwin

package dlna

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

const rendererName = "TV & <Theatre>"
const goldenPath = "testdata/renderer.txt"

// TestRendererGolden holds the Go renderer to the transcript recorded from its
// Python predecessor. Addresses and clocks are named; the actual SOAP replies,
// status, content type, complete state and SSDP fields are compared.
func TestRendererGolden(t *testing.T) {
	simtest.Turn(t)
	sim, err := Start(Options{Name: rendererName})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	got := scenario(t, sim.Host(), sim.Port())
	compareGolden(t, got)
}

func compareGolden(t *testing.T, got string) {
	t.Helper()
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	g, w := strings.Split(got, "\n"), strings.Split(string(want), "\n")
	for i := range max(len(g), len(w)) {
		a, b := "(end)", "(end)"
		if i < len(g) {
			a = g[i]
		}
		if i < len(w) {
			b = w[i]
		}
		if a != b {
			t.Fatalf("renderer differs at transcript line %d:\n got %s\nwant %s", i+1, a, b)
		}
	}
}

type requestRecord struct{ path, source, byteRange string }

type transcript struct {
	t                    *testing.T
	host, address, media string
	closedMedia          string
	client               *http.Client
	out                  strings.Builder
	mediaMu              sync.Mutex
	mediaRequests        []requestRecord
}

func scenario(t *testing.T, host string, port int) string {
	t.Helper()
	tr := &http.Transport{DisableCompression: true, Proxy: nil}
	defer tr.CloseIdleConnections()
	p := &transcript{t: t, host: host, address: net.JoinHostPort(host, strconv.Itoa(port)), client: &http.Client{Transport: tr, Timeout: 3 * time.Second}}
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source, _, _ := net.SplitHostPort(r.RemoteAddr)
		p.mediaMu.Lock()
		p.mediaRequests = append(p.mediaRequests, requestRecord{r.URL.RequestURI(), source, r.Header.Get("Range")})
		p.mediaMu.Unlock()
		if r.URL.Path == "/film.mp4" {
			w.WriteHeader(http.StatusPartialContent)
			w.Write([]byte(strings.Repeat("movie-content", 300)))
		} else {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte("missing"))
		}
	}))
	defer media.Close()
	p.media = media.URL
	p.closedMedia = simtest.CloseOnAccept(t)
	avt := simkit.AVTransport
	rc := simkit.RenderingControl

	p.get("/dmr.xml")
	p.get("/dmr.xml?other")
	p.get("/missing")
	p.post("/missing", "", "")
	for _, target := range []string{avt, rc, "urn:schemas-upnp-org:device:MediaRenderer:1", "ssdp:all", "upnp:rootdevice"} {
		p.search("M-SEARCH * HTTP/1.1\r\nst: "+target+"\r\n\r\n", true)
	}
	p.search("M-SEARCH * HTTP/1.1\r\nST: unknown\r\n\r\n", false)
	p.search("NOTIFY * HTTP/1.1\r\nST: "+avt+"\r\n\r\n", false)
	p.search("M-SEARCH * HTTP/1.1\r\n\r\n", false)

	p.state()
	for _, item := range []struct{ action, args string }{
		{"GetVolume", ""}, {"SetVolume", "<DesiredVolume>41</DesiredVolume>"}, {"GetVolume", ""},
		{"SetVolume", "<DesiredVolume>٣٦</DesiredVolume>"}, {"GetVolume", ""},
		{"SetVolume", "<DesiredVolume>99999999999999999999999</DesiredVolume>"}, {"GetVolume", ""},
		{"SetVolume", "<DesiredVolume>0</DesiredVolume>"}, {"GetVolume", ""},
		{"SetVolume", "<DesiredVolume>-1</DesiredVolume>"}, {"SetVolume", "<DesiredVolume>loud</DesiredVolume>"}, {"SetVolume", ""},
		{"GetMute", ""}, {"SetMute", "<DesiredMute>true</DesiredMute>"}, {"GetMute", ""},
		{"SetMute", "<DesiredMute>0</DesiredMute>"}, {"GetMute", ""},
		{"SetMute", "<DesiredMute>1</DesiredMute>"}, {"GetMute", ""},
		{"SetMute", "<DesiredMute>false</DesiredMute>"}, {"GetMute", ""},
		{"SetMute", "<DesiredMute>2</DesiredMute>"}, {"SetMute", ""}, {"Nonsense", ""},
	} {
		p.soap(rc, "RenderingControl", item.action, item.args)
	}

	p.set(`{"power":"off"}`)
	p.search("M-SEARCH * HTTP/1.1\r\nST: ssdp:all\r\n\r\n", false)
	p.get("/dmr.xml")
	p.get("/missing")
	p.soap(avt, "AVTransport", "GetMediaInfo", "")
	p.soap(rc, "RenderingControl", "GetMute", "")
	p.post("/missing", "", "")
	p.state()
	p.set(`{"power":"unknown","name":"not renamed","volume":19}`)
	p.set(`{"power":"on"}`)
	p.set(`null`)
	p.set(`[]`)
	p.set(`{"broken"`)
	p.search("M-SEARCH * HTTP/1.1\r\nST: ssdp:all\r\n\r\n", true)

	do := func(action, args string) { p.soap(avt, "AVTransport", action, args) }
	for _, action := range []string{"GetMediaInfo", "GetTransportInfo", "GetPositionInfo", "Play", "Pause", "Stop", "Invalid"} {
		do(action, "")
	}
	do("Seek", "<Unit>TRACK_NR</Unit><Target>1</Target>")
	do("Seek", "<Unit>REL_TIME</Unit><Target>0:00:05</Target>")
	setURI := func(uri, metadata string) {
		do("SetAVTransportURI", "<CurrentURI>"+simkit.EscapeXML(uri)+"</CurrentURI><CurrentURIMetaData>"+simkit.EscapeXML(metadata)+"</CurrentURIMetaData>")
	}
	p.set(`{"refuse":true}`)
	setURI(media.URL+"/film.mp4", "")
	p.set(`{"clear":true}`)
	setURI(media.URL+"/film.mp4", "")
	p.set(`{"refuse":false}`)
	setURI(media.URL+"/film.mp4?x=1&y=2", `<res duration="0:00:12">movie</res>`)
	do("GetMediaInfo", "")
	do("GetTransportInfo", "")
	do("GetPositionInfo", "")
	do("Play", "<Speed>1</Speed>")
	p.waitFetched(1)
	do("Pause", "")
	do("Seek", "<Unit>REL_TIME</Unit><Target>0:00:05</Target>")
	do("GetPositionInfo", "")
	p.state()
	do("Seek", "<Unit>REL_TIME</Unit><Target>later</Target>")
	do("Seek", "<Unit>REL_TIME</Unit><Target>0:00:55</Target>")
	do("GetPositionInfo", "")
	do("Play", "")
	do("GetTransportInfo", "")
	p.state()
	do("Stop", "")
	do("Play", "")
	p.waitFetched(2)
	do("Stop", "")
	do("GetPositionInfo", "")
	setURI(media.URL+"/absent", "")
	do("Play", "")
	p.waitFetched(3)
	do("Stop", "")
	setURI("http://"+p.closedMedia+"/closed", "")
	do("Play", "")
	p.waitFetched(4)
	do("Stop", "")
	setURI("https"+strings.TrimPrefix(media.URL, "http")+"/film.mp4", "")
	do("Play", "")
	p.waitFetched(5)
	do("Stop", "")
	p.state()
	p.set(`{"refuse":true,"clear":true}`)
	p.state()

	p.mediaMu.Lock()
	defer p.mediaMu.Unlock()
	for _, r := range p.mediaRequests {
		if r.source != host || r.byteRange != "bytes=0-" {
			t.Fatalf("fetch didn't originate with a TV range request: %+v", r)
		}
		p.say("fetch %s from HOST %s", r.path, r.byteRange)
	}
	if len(p.mediaRequests) != 4 {
		t.Fatalf("got %d fetches on media server; want 4", len(p.mediaRequests))
	}
	return p.out.String()
}

func (p *transcript) say(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	s = strings.NewReplacer(p.address, "HOST:PORT", p.media, "MEDIA", strings.TrimPrefix(p.media, "http://"), "MEDIAHOST",
		p.closedMedia, "CLOSED:1", "uuid:"+simkit.UUID("dlna-sim-"+p.host), "UUID", p.host, "HOST").Replace(s)
	p.out.WriteString(s + "\n")
}

func (p *transcript) request(method, path, action, body string) (int, string, string) {
	p.t.Helper()
	r, err := http.NewRequest(method, "http://"+p.address+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	if action != "" {
		r.Header.Set("SOAPAction", action)
	}
	resp, err := p.client.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(data)
}

func (p *transcript) record(method, path, action, body string) {
	p.t.Helper()
	p.say("> %s %s %s %s", method, path, action, body)
	status, ctype, data := p.request(method, path, action, body)
	if status == 200 && strings.HasPrefix(path, "/_sim/") {
		data = p.normalizeState(data)
	}
	p.say("%d %s %s", status, ctype, data)
}
func (p *transcript) get(path string)                { p.record("GET", path, "", "") }
func (p *transcript) post(path, action, body string) { p.record("POST", path, action, body) }
func (p *transcript) set(body string)                { p.post("/_sim/set", "", body) }
func (p *transcript) state()                         { p.get("/_sim/state") }
func (p *transcript) soap(urn, service, action, args string) {
	p.post("/dmr/control/"+service, `"`+urn+`#`+action+`"`, `<u:`+action+` xmlns:u="`+urn+`">`+args+`</u:`+action+`>`)
}

func (p *transcript) normalizeState(body string) string {
	p.t.Helper()
	value, err := py.Load([]byte(body))
	if err != nil {
		p.t.Fatal(err)
	}
	obj := py.AsObject(value)
	if obj == nil {
		p.t.Fatalf("state isn't object: %s", body)
	}
	// Time values differ between runs. Compare their shape, order, and corresponding actions.
	actions, ok := obj.Get("actions").([]any)
	if !ok {
		p.t.Fatal("missing actions")
	}
	times, ok := obj.Get("action_times").([]any)
	if !ok || len(times) != len(actions) {
		p.t.Fatal("action time count differs")
	}
	last := float64(0)
	for i, x := range times {
		pair, ok := x.([]any)
		if !ok || len(pair) != 2 || pair[0] != actions[i] {
			p.t.Fatalf("bad action time %v", x)
		}
		n, ok := pair[1].(py.Number)
		if !ok || n.Float() < last {
			p.t.Fatalf("action time went backwards: %v", x)
		}
		last = n.Float()
		pair[1] = "TIME"
	}
	fetches, ok := obj.Get("fetches").([]any)
	if !ok {
		p.t.Fatal("missing fetches")
	}
	last = 0
	for _, x := range fetches {
		fetch := py.AsObject(x)
		n, ok := fetch.Get("at").(py.Number)
		if !ok || n.Float() < last {
			p.t.Fatalf("fetch time went backwards: %v", x)
		}
		last = n.Float()
		fetch.Set("at", "TIME")
	}
	// A just-started playing clock may tick on a loaded machine. Paused and
	// stopped positions, including the explicit seek and clamp, stay exact.
	if obj.Get("state") == "PLAYING" {
		n, ok := obj.Get("position").(py.Number)
		if !ok {
			p.t.Fatal("missing playing position")
		}
		if n.Float() >= 0 && n.Float() <= 3 {
			obj.Set("position", py.Number("0"))
		}
	}
	return py.Dumps(obj, true)
}

func (p *transcript) waitFetched(count int) {
	p.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, ctype, body := p.request("GET", "/_sim/state", "", "")
		var s State
		if status != 200 || json.Unmarshal([]byte(body), &s) != nil {
			p.t.Fatalf("state: %d %s", status, body)
		}
		if len(s.Fetches) == count && s.Fetches[count-1].Done {
			p.say("> wait for %d fetches", count)
			p.say("%d %s %s", status, ctype, p.normalizeState(body))
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("fetch %d didn't finish: %s", count, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *transcript) search(message string, answer bool) {
	p.t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		p.t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.WriteTo([]byte(message), &net.UDPAddr{IP: net.ParseIP(p.host), Port: 1900}); err != nil {
		p.t.Fatal(err)
	}
	p.say("> SSDP %q", message)
	if answer {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
	} else {
		c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	}
	buf := make([]byte, 4096)
	n, from, err := c.ReadFrom(buf)
	if !answer {
		if e, ok := err.(net.Error); !ok || !e.Timeout() {
			p.t.Fatalf("unexpected SSDP result %v %q", err, buf[:n])
		}
		p.say("silence")
		return
	}
	if err != nil {
		p.t.Fatal(err)
	}
	if from.String() != net.JoinHostPort(p.host, "1900") {
		p.t.Fatalf("wrong SSDP source %s", from)
	}
	p.say("%q", string(buf[:n]))
	// The generic renderer, unlike a multi-service TV, advertises exactly one
	// service for any search, even ssdp:all.
	c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, _, err := c.ReadFrom(buf); err == nil {
		p.t.Fatalf("duplicate SSDP answer %q", buf[:n])
	} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
		p.t.Fatalf("checking for duplicate SSDP answer: %v", err)
	}
}
