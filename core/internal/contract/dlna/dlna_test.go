//go:build linux || darwin

// Package dlna is beam's contract on a TV set up for casting only (kind dlna): what each
// command prints, its exit code, and what the TV was sent. This covers the standalone dlna
// tool as well as beam status, vol, mute, unmute, host, and what such a TV can't do.
// The caster service is covered by core/internal/contract/caster.
//
// The TV is a stand-in renderer (renderer, below) on a loopback address of its own: it
// answers DLNA's discovery on its port 1900, and AVTransport's and RenderingControl's actions.
package dlna

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	avt = "urn:schemas-upnp-org:service:AVTransport:1"
	rc  = "urn:schemas-upnp-org:service:RenderingControl:1"
)

// renderer is a stand-in DLNA TV: unicast SSDP on its port 1900, its description, and the
// SOAP actions dlna sends, each noted as "<action> <arg>=<value> ...".
type renderer struct {
	host string
	base string
	mu   sync.Mutex
	sent []string
	// what it answers: its player's state and its volume ("" leaves CurrentVolume out)
	state, volume string
	// the actions it refuses, with a 500 and a SOAP fault
	refuse map[string]bool
	// Detailed wire observations and replies for the standalone dlna command.
	searches        []discoverySearch
	ssdpReply       *string // nil: standard reply; empty: stay silent
	description     string
	descReply       response
	descGets        int
	otherGets       []string
	replies         map[string]response
	calls           []soapCall
	afterSOAP       func(context.Context, string) // after the action is recorded, before its reply
	script          []playbackFrame
	repeat, playing bool
	fetchPort       string
	fetches         []int
	fetchWG         sync.WaitGroup
}

type discoverySearch struct {
	Data, Host string
	Port       int
}
type soapCall struct{ Action, Path, SOAPAction, ContentType, Body string }
type playbackFrame struct{ State, Position, Duration string }
type response struct {
	Status  int
	Body    string
	Headers http.Header
}

func description(services ...string) string {
	var desc strings.Builder
	desc.WriteString(`<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType><friendlyName>Stub</friendlyName><serviceList>`)
	for i := 0; i < len(services); i += 2 {
		parts := strings.Split(services[i], ":")
		fmt.Fprintf(&desc, `<service><serviceType>%s</serviceType><serviceId>urn:upnp-org:serviceId:%s</serviceId><controlURL>%s</controlURL></service>`, services[i], parts[len(parts)-2], services[i+1])
	}
	desc.WriteString(`</serviceList></device></root>`)
	return desc.String()
}

func respond(w http.ResponseWriter, r response) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	for k, values := range r.Headers {
		for _, value := range values {
			w.Header().Add(k, value)
		}
	}
	if r.Status != 0 {
		w.WriteHeader(r.Status)
	}
	io.WriteString(w, r.Body)
}

func newRenderer(t *testing.T) *renderer {
	t.Helper()
	host := contract.Loopback(t, 1900)
	r := &renderer{host: host, state: "STOPPED", volume: "21"}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(host), Port: 1900})
	must(t, err)
	ln, err := net.Listen("tcp4", net.JoinHostPort(host, "0"))
	if err != nil {
		udp.Close()
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	r.base = base
	srv := &http.Server{Handler: http.HandlerFunc(r.serve)}
	go srv.Serve(ln)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, src, err := udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			st := ""
			if m := regexp.MustCompile(`(?im)^ST:\s*(\S+)`).FindSubmatch(buf[:n]); m != nil {
				st = string(m[1])
			}
			reply := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\nLOCATION: " + base + "/desc.xml\r\nSERVER: Stub/1.0 UPnP/1.0\r\nST: " + st + "\r\nUSN: uuid:stub::" + st + "\r\n\r\n"
			r.mu.Lock()
			r.searches = append(r.searches, discoverySearch{string(buf[:n]), src.IP.String(), src.Port})
			if r.ssdpReply != nil {
				reply = *r.ssdpReply
			}
			r.mu.Unlock()
			if reply != "" {
				udp.WriteToUDP([]byte(reply), src)
			}
		}
	}()
	t.Cleanup(func() {
		udp.Close()
		srv.Shutdown(context.Background())
		r.fetchWG.Wait()
	})
	return r
}

var tag = regexp.MustCompile(`<(\w+)>([^<]*)</(\w+)>`)

func (r *renderer) serve(w http.ResponseWriter, req *http.Request) {
	if req.Method == "GET" {
		r.mu.Lock()
		defer r.mu.Unlock()
		if req.URL.Path != "/desc.xml" {
			r.otherGets = append(r.otherGets, req.URL.Path)
			http.NotFound(w, req)
			return
		}
		r.descGets++
		reply := r.descReply
		if r.description != "" {
			reply.Body = r.description
		} else {
			reply.Body = description(avt, "/ctl/avt", rc, "/ctl/rc")
		}
		respond(w, reply)
		return
	}
	if req.Method != "POST" {
		http.NotFound(w, req)
		return
	}
	body, _ := io.ReadAll(req.Body)
	_, action, _ := strings.Cut(strings.Trim(req.Header.Get("SOAPAction"), `"`), "#")
	note := action
	for _, m := range tag.FindAllStringSubmatch(string(body), -1) {
		if m[1] == m[3] && m[1] != "InstanceID" && m[1] != "Channel" {
			note += " " + m[1] + "=" + m[2]
		}
	}
	r.mu.Lock()
	r.sent = append(r.sent, note)
	r.calls = append(r.calls, soapCall{action, req.URL.Path, req.Header.Get("SOAPAction"), req.Header.Get("Content-Type"), string(body)})
	if after := r.afterSOAP; after != nil {
		// A coordinated blocked reply must not hold the fixture lock and prevent
		// another SOAP request from being recorded.
		r.mu.Unlock()
		after(req.Context(), action)
		r.mu.Lock()
	}
	defer r.mu.Unlock()
	if reply, ok := r.replies[action]; ok {
		respond(w, reply)
		return
	}
	if r.refuse[action] {
		w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>`+
			`<s:Fault><faultcode>s:Client</faultcode><faultstring>UPnPError</faultstring><detail><UPnPError `+
			`xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>701</errorCode></UPnPError></detail></s:Fault>`+
			`</s:Body></s:Envelope>`)
		return
	}
	out := ""
	switch action {
	case "Stop":
		r.playing, r.state = false, "STOPPED"
	case "Play":
		r.playing = true
	case "SetAVTransportURI":
		uri := ""
		for _, m := range tag.FindAllStringSubmatch(string(body), -1) {
			if m[1] == "CurrentURI" && m[1] == m[3] {
				uri = html.UnescapeString(m[2])
			}
		}
		if r.fetchPort != "" {
			r.fetchWG.Add(1)
			go r.fetch(uri, r.fetchPort)
		}
	case "GetPositionInfo":
		f := playbackFrame{Position: "0:00:00", Duration: "0:00:00"}
		if len(r.script) != 0 {
			f = r.script[0]
			if len(r.script) > 1 || !r.repeat {
				r.script = r.script[1:]
			}
		}
		out = "<Track>1</Track><TrackDuration>" + f.Duration + "</TrackDuration><RelTime>" + f.Position + "</RelTime>"
	case "GetTransportInfo":
		state := r.state
		if r.playing && len(r.script) != 0 {
			state = r.script[0].State
		}
		out = "<CurrentTransportState>" + state + "</CurrentTransportState><CurrentTransportStatus>OK" +
			"</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>"
	case "SetVolume":
		for _, m := range tag.FindAllStringSubmatch(string(body), -1) {
			if m[1] == "DesiredVolume" && m[1] == m[3] {
				r.volume = m[2]
			}
		}
	case "GetVolume":
		if r.volume != "" {
			out = "<CurrentVolume>" + r.volume + "</CurrentVolume>"
		}
	}
	service := rc
	if req.URL.Path == "/ctl/avt" {
		service = avt
	}
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	fmt.Fprintf(w, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" `+
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%sResponse xmlns:u="%s">%s`+
		`</u:%sResponse></s:Body></s:Envelope>`, action, service, out, action)
}

// set changes what it answers.
func (r *renderer) set(state, volume string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state, r.volume = state, volume
}

// refuses has it refuse these actions from now on.
func (r *renderer) refuses(actions ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refuse = map[string]bool{}
	for _, a := range actions {
		r.refuse[a] = true
	}
}

// took fails the test unless the TV was sent these actions since it was last asked, in order.
func (r *renderer) took(t *testing.T, want ...string) {
	t.Helper()
	r.mu.Lock()
	got := r.sent
	r.sent = nil
	r.mu.Unlock()
	if !slices.Equal(got, want) && !(len(got) == 0 && len(want) == 0) {
		t.Errorf("the TV was sent %q, want %q", got, want)
	}
}

// newHome is a home whose TV, box, is a dlna one at host.
func newHome(t *testing.T, host string) *contract.Home {
	t.Helper()
	h := contract.New(t)
	text := "default = 'box'\n[tv.box]\nkind = 'dlna'\n"
	if host != "" {
		text += "host = " + strconv.Quote(host) + "\n"
	}
	h.ConfigTOML(text)
	return h
}

// logLine fails the test unless beam's log has a line that matches pattern, after the time. Its
// component is beam's, or beam-core's for what Go did.
func logLine(t *testing.T, h *contract.Home, pattern string) {
	t.Helper()
	b, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	if !regexp.MustCompile(`(?m)^\S+ ` + pattern + `$`).Match(b) {
		t.Errorf("no line like %q in the log:\n%s", pattern, b)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// fetch is the TV's HTTP request to the file server. It is deliberately limited to the
// loopback port selected by the test, even if beam under test supplies a bad URL.
func (r *renderer) fetch(uri, port string) {
	defer r.fetchWG.Done()
	status := 0
	u, err := url.Parse(uri)
	if err == nil && u.Scheme == "http" && u.Host == "127.0.0.1:"+port {
		client := &http.Client{Transport: &http.Transport{}, Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		defer client.CloseIdleConnections()
		req, err := http.NewRequest("GET", uri, nil)
		if err == nil {
			req.Header.Set("Range", "bytes=0-")
			resp, err := client.Do(req)
			if err == nil {
				_, err := io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if err == nil {
					status = resp.StatusCode
				}
			}
		}
	}
	r.mu.Lock()
	r.fetches = append(r.fetches, status)
	r.mu.Unlock()
}

func (r *renderer) change(f func()) { r.mu.Lock(); defer r.mu.Unlock(); f() }

func (r *renderer) recorded() ([]discoverySearch, []soapCall, int, []string, []int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.searches), slices.Clone(r.calls), r.descGets, slices.Clone(r.otherGets), slices.Clone(r.fetches)
}
