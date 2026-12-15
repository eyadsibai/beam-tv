//go:build linux || darwin

// Package dlna is beam's contract on a TV set up for casting only (kind dlna): what each
// command prints, its exit code, and what the TV was sent. beam cast itself is the caster's
// (tests/contract/test_caster*.py); here is the rest: status, vol, mute, unmute, host, and
// what such a TV can't do.
//
// The TV is a stand-in renderer (renderer, below) on a loopback address of its own: it
// answers DLNA's discovery on its port 1900, and AVTransport's and RenderingControl's actions.
//
// They pass on the bash beam as it is (BEAM_IMPL=python), whose dlna_tv runs the dlna tool,
// and on the Go beam, which must say and do the same; with BEAM_IMPL=go, each test checks too
// that beam-core did the command and ran no dlna tool (goDid).
package dlna

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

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
	mu   sync.Mutex
	sent []string
	// what it answers: its player's state and its volume ("" leaves CurrentVolume out)
	state, volume string
	// the actions it refuses, with a 500 and a SOAP fault
	refuse map[string]bool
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
			udp.WriteToUDP([]byte("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\nLOCATION: "+base+
				"/desc.xml\r\nSERVER: Stub/1.0 UPnP/1.0\r\nST: "+st+"\r\nUSN: uuid:stub::"+st+"\r\n\r\n"), src)
		}
	}()
	t.Cleanup(func() {
		udp.Close()
		srv.Shutdown(context.Background())
	})
	return r
}

var tag = regexp.MustCompile(`<(\w+)>([^<]*)</(\w+)>`)

func (r *renderer) serve(w http.ResponseWriter, req *http.Request) {
	if req.Method == "GET" && req.URL.Path == "/desc.xml" {
		io.WriteString(w, `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>`+
			`<deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType><friendlyName>Stub</friendlyName>`+
			`<serviceList><service><serviceType>`+avt+`</serviceType><controlURL>/ctl/avt</controlURL></service>`+
			`<service><serviceType>`+rc+`</serviceType><controlURL>/ctl/rc</controlURL></service>`+
			`</serviceList></device></root>`)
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
	defer r.mu.Unlock()
	r.sent = append(r.sent, note)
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
	case "GetTransportInfo":
		out = "<CurrentTransportState>" + r.state + "</CurrentTransportState><CurrentTransportStatus>OK" +
			"</CurrentTransportStatus><CurrentSpeed>1</CurrentSpeed>"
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

// newHome is a home whose TV, box, is a dlna one at host. Its dlna is the launcher beam
// installs (.local/bin/dlna), beside the beam-core that notes its runs.
func newHome(t *testing.T, host string) *contract.Home {
	t.Helper()
	h := contract.New(t)
	b, err := os.ReadFile(contract.Repo(".local/bin/dlna"))
	must(t, err)
	h.File("install/bin/dlna", string(b), 0o755)
	must(t, os.Symlink(h.Path("install/bin/dlna"), h.Path("bin/dlna")))
	line := "dlna"
	if host != "" {
		line += " " + host
	}
	h.Config("BEAM_TV=box", `BEAM_TV_box="`+line+`"`)
	return h
}

// goDid fails the test, with BEAM_IMPL=go, unless beam handed each of these to beam-core
// (beam-core beam <args>) as its last runs, and ran no dlna tool.
func goDid(t *testing.T, h *contract.Home, runs ...string) {
	t.Helper()
	if !contract.InGo() {
		return
	}
	got := h.CoreRuns()
	for _, r := range got {
		if strings.HasPrefix(r, "dlna ") {
			t.Errorf("beam ran the dlna tool: %q", got)
			break
		}
	}
	if len(got) < len(runs) || !slices.Equal(got[len(got)-len(runs):], runs) {
		t.Errorf("beam-core ran as %q, want %q last", got, runs)
	}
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
