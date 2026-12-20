//go:build linux || darwin

package dlna

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// toolHome makes a direct dlna command fixture. The media server's port is independent of
// the renderer's, as the actual client and TV use two different sockets.
type toolHome struct {
	*contract.Home
	r    *renderer
	port int
	t    *testing.T
}

func newTool(t *testing.T) *toolHome {
	t.Helper()
	h := contract.New(t)
	r := newRenderer(t)
	port := freePort(t)
	return &toolHome{h.With("DLNA_PORT=" + strconv.Itoa(port)), r, port, t}
}

func (h *toolHome) dlna(verb string, args ...string) *contract.Result {
	h.t.Helper()
	return h.Run("dlna", append([]string{verb, h.r.host}, args...)...)
}

func (h *toolHome) reply(action string, status int, body string, headers http.Header) {
	h.r.change(func() {
		if h.r.replies == nil {
			h.r.replies = map[string]response{}
		}
		h.r.replies[action] = response{status, body, headers}
	})
}

func (h *toolHome) describe(services ...string) {
	h.r.change(func() { h.r.description = description(services...) })
}

func (h *toolHome) ssdp(reply string) { h.r.change(func() { h.r.ssdpReply = &reply }) }

func (h *toolHome) sent(action, svc string, index int, args ...string) {
	h.t.Helper()
	_, calls, _, _, _ := h.r.recorded()
	calls = slices.DeleteFunc(calls, func(c soapCall) bool { return c.Action != action })
	if index < 0 {
		index = len(calls) - 1
	}
	if index < 0 || index >= len(calls) {
		h.t.Fatalf("%s not sent at %d: %+v", action, index, calls)
	}
	path := "/ctl/rc"
	if svc == avt {
		path = "/ctl/avt"
	}
	body := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:` + action + ` xmlns:u="` + svc + `">`
	for i := 0; i < len(args); i += 2 {
		body += "<" + args[i] + ">" + args[i+1] + "</" + args[i] + ">"
	}
	body += `</u:` + action + `></s:Body></s:Envelope>`
	want := soapCall{action, path, `"` + svc + "#" + action + `"`, `text/xml; charset="utf-8"`, body}
	if got := calls[index]; got != want {
		h.t.Errorf("%s request:\n got %+v\nwant %+v", action, got, want)
	}
}

func (h *toolHome) noSearches() {
	h.t.Helper()
	searches, _, _, _, _ := h.r.recorded()
	if len(searches) != 0 {
		h.t.Errorf("unexpected SSDP searches: %+v", searches)
	}
}

func TestToolHelpAndUsage(t *testing.T) {
	h := newTool(t)
	usage := contract.Golden(t, "dlna-usage.txt")
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--help", "x"}} {
		h.Run("dlna", args...).Want(0, usage, "")
	}
	host := h.r.host
	for _, args := range [][]string{{}, {"nope"}, {"state"}, {"state", host, "x"}, {"cast", host}, {"seek", host}, {"volume", host, "-5"}, {"volume", host, "x"}, {"volume", host, "1", "2"}, {"mute", host, "maybe"}, {"mute", host}} {
		h.Run("dlna", args...).Want(2, usage, "")
	}
	h.noSearches()
}

func TestToolUnicastDiscovery(t *testing.T) {
	h := newTool(t)
	h.r.set("NO_MEDIA_PRESENT", "21")
	h.dlna("state").Want(0, "NO_MEDIA_PRESENT\n", "")
	searches, _, gets, _, _ := h.r.recorded()
	want := []discoverySearch{{`M-SEARCH * HTTP/1.1` + "\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: " + avt + "\r\n\r\n", "127.0.0.1", h.port}}
	if !slices.Equal(searches, want) || gets != 1 {
		t.Errorf("searches %+v, desc gets %d, want %+v and 1", searches, gets, want)
	}
	h.sent("GetTransportInfo", avt, -1, "InstanceID", "0")
}

func TestToolPortConfigAndEnvironment(t *testing.T) {
	h := newTool(t)
	other := freePort(t)
	for other == h.port {
		other = freePort(t)
	}
	// The standalone tool reads settings through config.Setting. The Go parser expands
	// this port from the environment without running a shell.
	h.Config("# casting", `export DLNA_PORT="${PORT_FROM_ENV}"  # comment`)
	h.With("DLNA_PORT=", "PORT_FROM_ENV="+strconv.Itoa(other)).Run("dlna", "state", h.r.host).Want(0, "STOPPED\n", "")
	h.With("PORT_FROM_ENV="+strconv.Itoa(other)).Run("dlna", "state", h.r.host).Want(0, "STOPPED\n", "")
	searches, _, _, _, _ := h.r.recorded()
	if len(searches) != 2 || searches[0].Port != other || searches[1].Port != h.port {
		t.Errorf("ports in %+v, want %d then %d", searches, other, h.port)
	}
}

func TestToolPortLearned(t *testing.T) {
	h := newTool(t)
	other := freePort(t)
	must(t, os.MkdirAll(h.Path("state/beam"), 0700))
	h.File("state/beam/learned", fmt.Sprintf("DLNA_PORT=%d\n", other), 0600)
	h.With("DLNA_PORT=").Run("dlna", "state", h.r.host).Want(0, "STOPPED\n", "")
	searches, _, _, _, _ := h.r.recorded()
	if len(searches) != 1 || searches[0].Port != other {
		t.Errorf("searches %+v, want port %d", searches, other)
	}
}

func TestToolNoAnswer(t *testing.T) {
	h := newTool(t)
	h.ssdp("")
	start := time.Now()
	h.dlna("volume").Want(1, "", "dlna: "+h.r.host+" didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\nprobably dropping the reply. Fix it once with:  beam firewall\n")
	if time.Since(start) < 2900*time.Millisecond {
		t.Error("discovery gave up before the reply timeout")
	}
}

func TestToolDiscoveryLocation(t *testing.T) {
	h := newTool(t)
	h.ssdp("HTTP/1.1 200 OK\r\nST: upnp:rootdevice\r\n\r\n")
	h.dlna("state").Want(1, "", "dlna: DLNA reply had no description URL\n")
	for _, loc := range []string{"http://192.0.2.99/d.xml", "file:///etc/passwd", "ftp://" + h.r.host + "/d.xml"} {
		h.ssdp("HTTP/1.1 200 OK\r\nLOCATION: " + loc + "\r\n\r\n")
		h.dlna("state").Want(1, "", "dlna: the TV's description URL isn't on "+h.r.host+": "+loc+"\n")
	}
	_, _, gets, _, _ := h.r.recorded()
	if gets != 0 {
		t.Errorf("fetched %d invalid descriptions", gets)
	}
	h.ssdp("HTTP/1.1 200 OK\r\nExt:\r\nlocation:    " + h.r.base + "/desc.xml\r\n\r\n")
	h.dlna("state").Want(0, "STOPPED\n", "")
}

func TestToolDescriptionErrors(t *testing.T) {
	h := newTool(t)
	for _, code := range []int{404, 302} {
		h.r.change(func() {
			h.r.descReply = response{Status: code}
			if code == 302 {
				h.r.descReply.Headers = http.Header{"Location": {"http://192.0.2.99/elsewhere.xml"}}
			}
		})
		h.dlna("state").Want(1, "", fmt.Sprintf("dlna: couldn't read the TV's description at %s/desc.xml (HTTP Error %d: %s)\n", h.r.base, code, http.StatusText(code)))
	}
	_, _, gets, others, _ := h.r.recorded()
	if gets != 2 || len(others) != 0 {
		t.Errorf("desc gets %d, other GETs %v", gets, others)
	}
}

func TestToolServicesAndControlURLs(t *testing.T) {
	h := newTool(t)
	h.describe(avt, "/ctl/avt")
	h.dlna("volume").Want(1, "", "dlna: the TV doesn't offer RenderingControl\n")
	h.describe(rc, "/ctl/rc")
	h.dlna("state").Want(1, "", "dlna: the TV doesn't offer AVTransport\n")
	h.describe(avt, "http://192.0.2.99/ctl")
	h.dlna("state").Want(1, "", "dlna: the TV's control URL isn't on "+h.r.host+": http://192.0.2.99/ctl\n")
	h.describe(rc, "ctl/rc", avt, "  "+h.r.base+"/ctl/avt  ")
	h.dlna("volume").Want(0, "21\n", "")
	h.dlna("state").Want(0, "STOPPED\n", "")
	h.sent("GetVolume", rc, -1, "InstanceID", "0", "Channel", "Master")
	h.sent("GetTransportInfo", avt, -1, "InstanceID", "0")
}

func TestToolRefusedControl(t *testing.T) {
	h := newTool(t)
	// Hold the near end of a connection, where a new connection is refused without
	// allowing a concurrent test to claim that address and port.
	ln, err := net.Listen("tcp4", net.JoinHostPort(h.r.host, "0"))
	must(t, err)
	defer ln.Close()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(h.r.host)}, Timeout: 10 * time.Second}
	near, err := d.Dial("tcp4", ln.Addr().String())
	must(t, err)
	defer near.Close()
	far, err := ln.Accept()
	must(t, err)
	defer far.Close()
	addr := near.LocalAddr().String()
	h.describe(avt, "http://"+addr+"/a", rc, "http://"+addr+"/r")
	h.dlna("state").Want(0, "?\n", "")
	h.dlna("volume").Want(1, "", fmt.Sprintf("dlna: TV didn't answer GetVolume: <urlopen error [Errno %d] Connection refused>\n", syscall.ECONNREFUSED))
}

func TestToolState(t *testing.T) {
	h := newTool(t)
	h.dlna("state").Want(0, "STOPPED\n", "")
	h.reply("GetTransportInfo", 500, "<s:Fault/>", nil)
	h.dlna("state").Want(0, "?\n", "")
	h.reply("GetTransportInfo", 200, "<CurrentTransportState>NOT VALID</CurrentTransportState>", nil)
	h.dlna("state").Want(0, "?\n", "")
}

func TestToolVolume(t *testing.T) {
	h := newTool(t)
	h.dlna("volume").Want(0, "21\n", "")
	h.sent("GetVolume", rc, -1, "InstanceID", "0", "Channel", "Master")
	for _, c := range [][2]string{{"37", "37"}, {"150", "100"}, {"007", "7"}, {"0", "0"}, {"٥٠", "50"}} {
		h.dlna("volume", c[0]).Want(0, "", "")
		h.sent("SetVolume", rc, -1, "InstanceID", "0", "Channel", "Master", "DesiredVolume", c[1])
	}
	h.reply("GetVolume", 200, "<CurrentVolume>loud</CurrentVolume>", nil)
	h.dlna("volume").Want(0, "?\n", "")
	fault := "<s:Fault>" + strings.Repeat("x", 400) + "</s:Fault>"
	h.reply("GetVolume", 500, fault, nil)
	h.dlna("volume").Want(1, "", "dlna: TV rejected GetVolume: "+fault[:300]+"\n")
	h.reply("SetVolume", 401, "nope", nil)
	h.dlna("volume", "3").Want(1, "", "dlna: TV rejected SetVolume: nope\n")
}

func TestToolRedirects(t *testing.T) {
	h := newTool(t)
	for _, code := range []int{301, 302, 303, 307, 308} {
		headers := http.Header{"Location": {h.r.base + "/elsewhere"}}
		h.reply("GetVolume", code, "moved", headers)
		h.dlna("volume").Want(1, "", "dlna: TV rejected GetVolume: moved\n")
		h.reply("GetTransportInfo", code, "moved", headers)
		h.dlna("state").Want(0, "?\n", "")
	}
	for _, loc := range []string{"http://a b/x", "%zz"} {
		h.reply("GetVolume", 302, "moved", http.Header{"Location": {loc}})
		h.dlna("volume").Want(1, "", "dlna: TV rejected GetVolume: moved\n")
	}
	_, _, _, others, _ := h.r.recorded()
	if len(others) != 0 {
		t.Errorf("redirect followed: %v", others)
	}
}

func TestToolReplyLimit(t *testing.T) {
	h := newTool(t)
	tag := "<CurrentVolume>42</CurrentVolume>"
	h.reply("GetVolume", 200, strings.Repeat(" ", 256*1024-len(tag))+tag, nil)
	h.dlna("volume").Want(0, "42\n", "")
	h.reply("GetVolume", 200, strings.Repeat(" ", 256*1024-len(tag)+1)+tag, nil)
	h.dlna("volume").Want(0, "?\n", "")
}

func TestToolMuteAndSeek(t *testing.T) {
	h := newTool(t)
	for _, c := range [][2]string{{"on", "1"}, {"off", "0"}} {
		h.dlna("mute", c[0]).Want(0, "", "")
		h.sent("SetMute", rc, -1, "InstanceID", "0", "Channel", "Master", "DesiredMute", c[1])
	}
	for _, c := range [][2]string{{"90", "0:01:30"}, {"1:02:03", "1:02:03"}, {" 0:00:05 ", "0:00:05"}, {"100:00:00", "100:00:00"}, {"3725.0", "1:02:05"}} {
		h.dlna("seek", c[0]).Want(0, "", "")
		h.sent("Seek", avt, -1, "InstanceID", "0", "Unit", "REL_TIME", "Target", c[1])
	}
	// The general seal also recognizes short numeric IPv4 spellings, which include
	// 12.7. Here the destination is the literal synthetic loopback renderer and the
	// fixed value is the seek-time operand of dlna's exact argv.
	p := h.With("SEEK_TIME=12.7").Script(`exec dlna seek ` + h.r.host + ` "$SEEK_TIME"`)
	p.CloseInput()
	p.Wait().Want(0, "", "")
	h.sent("Seek", avt, -1, "InstanceID", "0", "Unit", "REL_TIME", "Target", "0:00:12")
}

func TestToolInvalidSeek(t *testing.T) {
	h := newTool(t)
	for _, c := range [][2]string{{"abc", "'abc'"}, {"it's", `"it's"`}, {"1:2:3", "'1:2:3'"}, {"", "''"}, {"-5", "'-5'"}, {"1:00", "'1:00'"}} {
		h.dlna("seek", c[0]).Want(1, "", "dlna: can't read "+c[1]+" as a time; use seconds or H:MM:SS\n")
	}
	h.noSearches()
}
