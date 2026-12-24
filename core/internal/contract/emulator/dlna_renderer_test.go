//go:build linux

package emulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

const (
	dlnaPort     = 49494
	dlnaAVT      = "urn:schemas-upnp-org:service:AVTransport:1"
	dlnaRC       = "urn:schemas-upnp-org:service:RenderingControl:1"
	dlnaRenderer = "urn:schemas-upnp-org:device:MediaRenderer:1"
	dlnaSSDP     = "239.255.255.250"
)

type dlnaRendererFixture struct {
	t       *testing.T
	avt, rc *url.URL
}

// These tests use the actual gmrender-resurrect software and GStreamer in the
// synthetic emulator namespace. They intentionally don't substitute the Go
// loopback simulator, whose player is a different test fixture.
func newDLNARenderer(t *testing.T) *dlnaRendererFixture {
	t.Helper()
	Need(t, DLNA, dlnaPort)
	r := &dlnaRendererFixture{t: t, avt: dlnaControl(t, dlnaAVT), rc: dlnaControl(t, dlnaRC)}
	r.av("Stop", true)
	return r
}

func dlnaUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	guard(t)
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(Computer)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func dlnaSearch(service string, mx int) []byte {
	return []byte(fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: %d\r\nST: %s\r\n\r\n", mx, service))
}

// Pin both SSDP's description URL and its relative control URL to the renderer.
// The gmrender fixture serves HTTP; refuse any other destination or credentials.
func dlnaURL(raw string, base *url.URL) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" || u.Hostname() != DLNA || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return nil, fmt.Errorf("UPnP URL isn't on the synthetic renderer")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid UPnP port")
		}
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return nil, fmt.Errorf("invalid UPnP path")
	}
	return u, nil
}

// Exercise URL validation even when the external renderer is unavailable. It
// must reject locations supplied by an unexpected device or a redirect target.
func TestDLNAControlURLPinning(t *testing.T) {
	base, err := dlnaURL("http://"+DLNA+":49494/description.xml", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"/control", "control", "http://" + DLNA, "http://" + DLNA + ":49494/control?x=1"} {
		if _, err := dlnaURL(raw, base); err != nil {
			t.Errorf("%q: %v", raw, err)
		}
	}
	for _, raw := range []string{"http://" + Computer + "/control", "http://user@" + DLNA + "/control", "//example.invalid/control", "file:///tmp/description.xml", "https://" + DLNA + "/control", "http://" + DLNA + ":65536/control", "http://" + DLNA + "//other"} {
		if u, err := dlnaURL(raw, base); err == nil {
			t.Errorf("accepted %s", u)
		}
	}
}

func dlnaRequest(t *testing.T, u *url.URL, method string, headers http.Header, body []byte, soft bool) string {
	t.Helper()
	// The URL is already pinned; TryRequestHeaders rechecks the namespace and
	// cannot follow redirects or consult host proxy settings.
	port := 80
	if u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	timeout := 5 * time.Second
	if method == http.MethodPost {
		timeout = 10 * time.Second
	}
	status, _, data, err := TryRequestHeaders(t, DLNA, port, method, u.RequestURI(), headers, body, timeout)
	if err != nil {
		if soft {
			return ""
		}
		t.Fatal(err)
	}
	if status < 200 || status >= 300 {
		if soft {
			return ""
		}
		t.Fatalf("UPnP %s %s: HTTP %d", method, u.Path, status)
	}
	if len(data) > 256<<10 {
		t.Fatal("UPnP response too large")
	}
	return py.DecodeIgnore(data)
}

var dlnaLocation = regexp.MustCompile(`(?im)^location:[ \t]*(\S+)`)
var dlnaService = regexp.MustCompile(`(?s)<service>(.*?)</service>`)
var dlnaControlURL = regexp.MustCompile(`<controlURL>(.*?)</controlURL>`)

type dlnaLocationConn interface {
	SetDeadline(time.Time) error
	WriteToUDP([]byte, *net.UDPAddr) (int, error)
	ReadFromUDP([]byte) (int, *net.UDPAddr, error)
}

func dlnaFindLocation(c dlnaLocationConn, service string) (string, error) {
	const attempts = 5 // The real renderer occasionally misses a search.
	buf := make([]byte, 4096)
	var lastTimeout error
	for range attempts {
		if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			return "", err
		}
		if _, err := c.WriteToUDP(dlnaSearch(service, 2), &net.UDPAddr{IP: net.ParseIP(DLNA), Port: 1900}); err != nil {
			return "", err
		}
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					lastTimeout = err
					break
				}
				return "", fmt.Errorf("renderer didn't answer SSDP for %s: %w", service, err)
			}
			if from.IP.String() != DLNA {
				continue
			}
			m := dlnaLocation.FindStringSubmatch(py.DecodeIgnore(buf[:n]))
			if m == nil {
				return "", fmt.Errorf("renderer sent no UPnP description URL")
			}
			return m[1], nil
		}
	}
	return "", fmt.Errorf("renderer didn't answer SSDP for %s after %d attempts: %w", service, attempts, lastTimeout)
}

type dlnaLocationReply struct {
	from, data string
	err        error
}

type dlnaLocationFixture struct {
	replies   []dlnaLocationReply
	sends     []string
	requests  []string
	deadlines []time.Time
}

func (f *dlnaLocationFixture) SetDeadline(deadline time.Time) error {
	f.deadlines = append(f.deadlines, deadline)
	return nil
}

func (f *dlnaLocationFixture) WriteToUDP(data []byte, to *net.UDPAddr) (int, error) {
	f.sends = append(f.sends, to.String())
	f.requests = append(f.requests, string(data))
	return len(data), nil
}

func (f *dlnaLocationFixture) ReadFromUDP(buf []byte) (int, *net.UDPAddr, error) {
	if len(f.replies) == 0 {
		return 0, nil, os.ErrDeadlineExceeded
	}
	reply := f.replies[0]
	f.replies = f.replies[1:]
	if reply.err != nil {
		return 0, nil, reply.err
	}
	return copy(buf, reply.data), &net.UDPAddr{IP: net.ParseIP(reply.from), Port: 1900}, nil
}

func TestDLNAControlDiscoveryRetriesMissedReply(t *testing.T) {
	const location = "http://" + DLNA + ":49494/description.xml"
	broken := errors.New("SSDP read failed")
	for _, tc := range []struct {
		name     string
		replies  []dlnaLocationReply
		attempts int
		want     string
		err      error
	}{
		{"first search missed", []dlnaLocationReply{
			{err: os.ErrDeadlineExceeded},
			{from: Computer, data: "Location: http://" + Computer + "/other\r\n"},
			{from: DLNA, data: "Location: " + location + "\r\n"},
		}, 2, location, nil},
		{"all searches missed", nil, 5, "", os.ErrDeadlineExceeded},
		{"non-timeout failure", []dlnaLocationReply{{err: broken}}, 1, "", broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &dlnaLocationFixture{replies: tc.replies}
			before := time.Now()
			got, err := dlnaFindLocation(fixture, dlnaAVT)
			after := time.Now()
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("location = %q, %v; want %q, %v", got, err, tc.want, tc.err)
			}
			if len(fixture.sends) != tc.attempts || len(fixture.deadlines) != tc.attempts {
				t.Errorf("sent %d requests with %d deadlines; want %d", len(fixture.sends), len(fixture.deadlines), tc.attempts)
			}
			for i, to := range fixture.sends {
				if to != DLNA+":1900" || fixture.requests[i] != string(dlnaSearch(dlnaAVT, 2)) {
					t.Error("SSDP retry changed the pinned destination or service")
				}
			}
			for _, deadline := range fixture.deadlines {
				if deadline.Before(before.Add(3*time.Second)) || deadline.After(after.Add(3*time.Second)) {
					t.Error("SSDP attempt must have a three-second deadline")
				}
			}
		})
	}
	t.Run("malformed renderer reply", func(t *testing.T) {
		fixture := &dlnaLocationFixture{replies: []dlnaLocationReply{{from: DLNA, data: "HTTP/1.1 200 OK\r\n"}}}
		if got, err := dlnaFindLocation(fixture, dlnaAVT); got != "" || err == nil || len(fixture.sends) != 1 {
			t.Fatalf("malformed reply = %q, %v; requests %d", got, err, len(fixture.sends))
		}
	})
}

func dlnaControl(t *testing.T, service string) *url.URL {
	t.Helper()
	c := dlnaUDP(t)
	defer c.Close()
	location, err := dlnaFindLocation(c, service)
	if err != nil {
		t.Fatal(err)
	}
	where, err := dlnaURL(location, nil)
	if err != nil {
		t.Fatal(err)
	}
	description := dlnaRequest(t, where, http.MethodGet, nil, nil, false)
	for _, svc := range dlnaService.FindAllStringSubmatch(description, -1) {
		if !strings.Contains(svc[1], service) {
			continue
		}
		if m := dlnaControlURL.FindStringSubmatch(svc[1]); m != nil {
			control, err := dlnaURL(strings.TrimSpace(m[1]), where)
			if err != nil {
				t.Fatal(err)
			}
			return control
		}
	}
	t.Fatalf("renderer has no %s", service)
	return nil
}

func (r *dlnaRendererFixture) soap(control *url.URL, service, action, args string, soft bool) string {
	r.t.Helper()
	body := `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:` + action + ` xmlns:u="` + service + `">` + args + `</u:` + action + `></s:Body></s:Envelope>`
	return dlnaRequest(r.t, control, http.MethodPost, http.Header{"Content-Type": {`text/xml; charset="utf-8"`}, "SOAPAction": {`"` + service + `#` + action + `"`}}, []byte(body), soft)
}

func (r *dlnaRendererFixture) av(action string, soft bool) string {
	return r.soap(r.avt, dlnaAVT, action, "<InstanceID>0</InstanceID>", soft)
}

func dlnaValue(xml, tag string) string {
	m := regexp.MustCompile(`<` + tag + `>([^<]*)</` + tag + `>`).FindStringSubmatch(xml)
	if m == nil {
		return ""
	}
	return m[1]
}

var dlnaDuration = regexp.MustCompile(`^(\d+):(\d\d):(\d\d)(?:\.\d+)?$`)
var dlnaDecimal = regexp.MustCompile(`^\d+(?:\.\d+)?$`)

func dlnaSeconds(value string) int {
	maxInt := int(^uint(0) >> 1)
	if dlnaDecimal.MatchString(value) {
		n, err := strconv.ParseFloat(value, 64)
		if err == nil && n < float64(maxInt) {
			return int(n)
		}
	}
	if m := dlnaDuration.FindStringSubmatch(strings.TrimSpace(value)); m != nil {
		h, e1 := strconv.Atoi(m[1])
		min, e2 := strconv.Atoi(m[2])
		s, e3 := strconv.Atoi(m[3])
		if e1 == nil && e2 == nil && e3 == nil && h <= (maxInt-min*60-s)/3600 {
			return h*3600 + min*60 + s
		}
	}
	return 0
}

func TestDLNAPositionTimeValues(t *testing.T) {
	for _, test := range []struct {
		value string
		want  int
	}{
		{"1:02:03", 3723}, {"62", 62}, {"62.9", 62}, {"0:00:12.5", 12},
		{"NOT_IMPLEMENTED", 0}, {"", 0}, {"-5", 0}, {"bad", 0},
		{"999999999999999999999:00:00", 0}, {"99999999999999999999999.0", 0},
	} {
		if got := dlnaSeconds(test.value); got != test.want {
			t.Errorf("seconds(%q) = %d, want %d", test.value, got, test.want)
		}
	}
}

func (r *dlnaRendererFixture) state() string {
	if state := dlnaValue(r.av("GetTransportInfo", true), "CurrentTransportState"); state != "" {
		return state
	}
	return "?"
}
func (r *dlnaRendererFixture) position() int {
	return dlnaSeconds(dlnaValue(r.av("GetPositionInfo", true), "RelTime"))
}
func (r *dlnaRendererFixture) uri() string {
	return dlnaValue(r.av("GetMediaInfo", true), "CurrentURI")
}
func (r *dlnaRendererFixture) mute() bool {
	xml := r.soap(r.rc, dlnaRC, "GetMute", "<InstanceID>0</InstanceID><Channel>Master</Channel>", false)
	return strings.Contains(xml, "<CurrentMute>1</CurrentMute>") || strings.Contains(xml, "<CurrentMute>true</CurrentMute>")
}

func dlnaOK(t *testing.T, result *contract.Result) *contract.Result {
	t.Helper()
	if result.Code != 0 {
		t.Fatalf("exit %d: %s\n%s", result.Code, result.Out, result.Err)
	}
	return result
}

func dlnaContains(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Fatalf("missing %q in %q", part, text)
	}
}

func dlnaHome(t *testing.T) *contract.Home {
	t.Helper()
	h := NewHome(t)
	// A cast daemon belongs to this scratch home only.
	t.Cleanup(func() {
		if _, err := os.Stat(h.Path("run/cast/control.sock")); err == nil {
			h.Run("cast", "quit")
		}
	})
	return h
}

// Real media tools belong only to these verified external emulator homes.
// Normal contract homes still have only their ordinary sandbox tools.
func dlnaMediaHome(t *testing.T) (*contract.Home, string) {
	t.Helper()
	guard(t)
	paths := map[string]string{}
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		path, err := exec.LookPath(name)
		if err != nil {
			if os.Getenv("RIMOKON_EMU_REQUIRE") == "1" {
				t.Fatalf("needs %s, and RIMOKON_EMU_REQUIRE=1 says not to skip", name)
			}
			t.Skipf("needs %s", name)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		paths[name] = path
	}
	// Media is binary data, not settings or scripts for the home seal to scan.
	// Register its cleanup first so any cast daemon stops before clips disappear.
	media := t.TempDir()
	h := dlnaHome(t)
	for name, path := range paths {
		h.Stub(name, "exec "+py.ShellQuote(path)+` "$@"`)
	}
	return h, media
}

func dlnaConfigured(h *contract.Home) {
	h.ConfigTOML("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '" + (DLNA) + "'\n")
}

func dlnaClip(t *testing.T, h *contract.Home, media, name string, seconds, tone int) string {
	t.Helper()
	guard(t)
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		if os.Getenv("RIMOKON_EMU_REQUIRE") == "1" {
			t.Fatal("needs ffmpeg, and RIMOKON_EMU_REQUIRE=1 says not to skip")
		}
		t.Skip("needs ffmpeg")
	}
	path := filepath.Join(media, name)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25", "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d", tone), "-t", strconv.Itoa(seconds), "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", path)
	cmd.Dir = h.Dir
	cmd.Env = []string{"HOME=" + h.Dir, "PATH=" + os.Getenv("PATH"), "BEAM_NO_DISCOVERY=1"}
	cmd.WaitDelay = 2 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make local test clip: %v\n%s", err, out)
	}
	return path
}

func TestDLNAGeneratedMediaKeepsScratchHomeSealed(t *testing.T) {
	if os.Getenv("RIMOKON_LIVINGROOM") != "1" {
		t.Skip("runs inside scripts/tv-emulator run")
	}
	h, media := dlnaMediaHome(t)
	clip := dlnaClip(t, h, media, "long clip.mp4", 40, 440)
	if info, err := os.Stat(clip); err != nil || info.Size() == 0 {
		t.Fatalf("generated clip missing or empty: %v", err)
	}
	// The same scratch-home validation runs before any subsequent media command.
	dlnaOK(t, h.Beam("--help"))
}

func TestDLNAEmulatorPIDFilesNameDevicesInNamespace(t *testing.T) {
	Need(t, DLNA, dlnaPort)
	dir := os.Getenv("RIMOKON_EMULATOR_DIR")
	if dir == "" {
		t.Skip("RIMOKON_EMULATOR_DIR isn't set")
	}
	here, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"dlna", "lg", "samsung", "roku"} {
		data, err := os.ReadFile(filepath.Join(dir, kind+".pid"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(string(data))
		if len(fields) == 0 {
			t.Fatalf("%s has empty pid file", kind)
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			t.Fatalf("%s has invalid pid", kind)
		}
		ns, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "ns", "net"))
		if err != nil || ns != here {
			t.Errorf("%s's pid %d isn't in this namespace: %v", kind, pid, err)
		}
	}
}

func TestDLNAEmulatorDevicesDoNotHoldLifecycleLock(t *testing.T) {
	Need(t, DLNA, dlnaPort)
	dir := os.Getenv("RIMOKON_EMULATOR_DIR")
	if dir == "" {
		t.Skip("no tv-emulator lock file")
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_WRONLY|os.O_APPEND, 0)
	if os.IsNotExist(err) {
		t.Skip("no tv-emulator lock file")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("device holds lifecycle lock: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
}

func TestDLNARendererAnswersSearchFromOwnAddress(t *testing.T) {
	newDLNARenderer(t)
	for _, to := range []string{DLNA, dlnaSSDP} {
		t.Run(to, func(t *testing.T) {
			c := dlnaUDP(t)
			raw, err := c.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			var optErr error
			var ip [4]byte
			copy(ip[:], net.ParseIP(Computer).To4())
			if err := raw.Control(func(fd uintptr) {
				optErr = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, ip)
			}); err != nil || optErr != nil {
				t.Fatalf("set multicast interface: %v %v", err, optErr)
			}
			senders := map[string]bool{}
			buf := make([]byte, 4096)
			for range 5 {
				if _, err := c.WriteToUDP(dlnaSearch(dlnaRenderer, 1), &net.UDPAddr{IP: net.ParseIP(to), Port: 1900}); err != nil {
					t.Fatal(err)
				}
				if err := c.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				for {
					n, from, err := c.ReadFromUDP(buf)
					if err != nil {
						if e, ok := err.(net.Error); ok && e.Timeout() {
							break
						}
						t.Fatal(err)
					}
					if strings.Contains(string(buf[:n]), "http://"+DLNA+":") {
						senders[from.IP.String()] = true
					}
				}
				if len(senders) > 0 {
					break
				}
			}
			if len(senders) != 1 || !senders[DLNA] {
				t.Fatalf("unexpected SSDP reply senders %v", senders)
			}
		})
	}
}

func TestDLNADiscoverFindsRenderer(t *testing.T) {
	newDLNARenderer(t)
	h := dlnaHome(t)
	out := dlnaOK(t, h.Beam("discover", "--json")).Out
	var found []struct {
		IP, Kind, Name string
		CanCast        bool `json:"can_cast"`
		CanControl     bool `json:"can_control"`
	}
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		t.Fatal(err)
	}
	for _, device := range found {
		if device.IP == DLNA {
			if device.Kind != "dlna" || device.Name != "Rimokon Test Renderer" || !device.CanCast || device.CanControl {
				t.Fatalf("renderer discovery %+v", device)
			}
			return
		}
	}
	t.Fatal("renderer not discovered")
}

func TestDLNASetupSavesRendererForCasting(t *testing.T) {
	newDLNARenderer(t)
	h := dlnaHome(t)
	dlnaContains(t, dlnaOK(t, h.Beam("setup", DLNA)).Out, "casting only")
	config, err := os.ReadFile(h.Path("config/beam/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dlnaContains(t, string(config), "[tv.dlna]\nkind = 'dlna'\nhost = '"+DLNA+"'")
}

func TestDLNAToolStateVolumeMute(t *testing.T) {
	r := newDLNARenderer(t)
	h := dlnaHome(t)
	if got := strings.TrimSpace(dlnaOK(t, h.Run("dlna", "state", DLNA)).Out); got != "STOPPED" && got != "NO_MEDIA_PRESENT" {
		t.Fatalf("state %q", got)
	}
	dlnaOK(t, h.Run("dlna", "volume", DLNA, "37"))
	if got := strings.TrimSpace(dlnaOK(t, h.Run("dlna", "volume", DLNA)).Out); got != "37" {
		t.Fatalf("volume %q", got)
	}
	dlnaOK(t, h.Run("dlna", "mute", DLNA, "on"))
	if !r.mute() {
		t.Fatal("renderer didn't mute")
	}
	dlnaOK(t, h.Run("dlna", "mute", DLNA, "off"))
	if r.mute() {
		t.Fatal("renderer didn't unmute")
	}
}

var dlnaPositions = regexp.MustCompile(`(?m)^position (\d+)`)
var dlnaPlaying40 = regexp.MustCompile(`position \d+ 40 PLAYING`)

func TestDLNACastPlaysSeeksStops(t *testing.T) {
	r := newDLNARenderer(t)
	h, media := dlnaMediaHome(t)
	clip := dlnaClip(t, h, media, "long clip.mp4", 40, 440)
	p := h.Program("dlna", "cast", DLNA, clip)
	defer func() {
		if !p.Ended() {
			p.Signal(syscall.SIGINT)
			p.Wait()
		}
	}()
	WaitFor(t, 30*time.Second, "dlna reporting position past 2 seconds", func() bool {
		for _, match := range dlnaPositions.FindAllStringSubmatch(p.Out()+p.Err(), -1) {
			n, _ := strconv.Atoi(match[1])
			if n >= 2 {
				return true
			}
		}
		if p.Ended() {
			t.Fatalf("dlna exited: %s\n%s", p.Out(), p.Err())
		}
		return false
	})
	out := p.Out() + p.Err()
	dlnaContains(t, out, "playing on the TV.")
	if !dlnaPlaying40.MatchString(out) {
		t.Fatalf("duration 40 PLAYING missing: %s", out)
	}
	if r.state() != "PLAYING" {
		t.Fatal("renderer not playing")
	}
	dlnaContains(t, r.uri(), "long%20clip.mp4")
	dlnaOK(t, h.Run("dlna", "seek", DLNA, "0:00:25"))
	Wait(t, "the renderer to be past 0:25", func() bool { return r.position() >= 25 })
	p.Signal(syscall.SIGINT)
	WaitFor(t, 20*time.Second, "the dlna command to end", p.Ended)
	result := p.Wait()
	dlnaContains(t, result.Out+result.Err, "stopped.")
	Wait(t, "the renderer to stop", func() bool { return r.state() == "STOPPED" })
}

func TestDLNACastEndsWithVideo(t *testing.T) {
	newDLNARenderer(t)
	h, media := dlnaMediaHome(t)
	clip := dlnaClip(t, h, media, "short.mp4", 6, 660)
	p := h.Program("dlna", "cast", DLNA, clip)
	WaitFor(t, 60*time.Second, "short movie to finish", p.Ended)
	out := dlnaOK(t, p.Wait()).Out
	dlnaContains(t, out, "playing on the TV.")
	dlnaContains(t, out, "finished.")
}

func TestDLNABeamStatusVolumeAndMute(t *testing.T) {
	r := newDLNARenderer(t)
	h := dlnaHome(t)
	dlnaConfigured(h)
	dlnaOK(t, h.Beam("vol", "21"))
	status := dlnaOK(t, h.Beam("status")).Out
	dlnaContains(t, status, "power:   Active")
	dlnaContains(t, status, "volume:  21")
	dlnaOK(t, h.Beam("mute"))
	if !r.mute() {
		t.Fatal("renderer didn't mute")
	}
	dlnaOK(t, h.Beam("unmute"))
	if r.mute() {
		t.Fatal("renderer didn't unmute")
	}
	var data struct {
		TV struct {
			Backend   string
			Reachable bool
			Volume    int
		}
	}
	if err := json.Unmarshal([]byte(dlnaOK(t, h.Beam("status", "--json")).Out), &data); err != nil {
		t.Fatal(err)
	}
	if data.TV.Backend != "dlna" || !data.TV.Reachable || data.TV.Volume != 21 {
		t.Fatalf("status %+v", data.TV)
	}
	refused := h.Beam("tv", "apps")
	if refused.Code == 0 {
		t.Fatal("casting-only renderer offered apps")
	}
	dlnaContains(t, refused.Err, "casting only")
}

func TestDLNACastQueuePauseSeekNextStop(t *testing.T) {
	r := newDLNARenderer(t)
	h, media := dlnaMediaHome(t)
	dlnaConfigured(h)
	long := dlnaClip(t, h, media, "long clip.mp4", 40, 440)
	short := dlnaClip(t, h, media, "short.mp4", 6, 660)
	type castStatus struct {
		State, Message  string
		Index, Position int
		Queue           []struct{ Title string }
	}
	status := func() castStatus {
		var st castStatus
		result := dlnaOK(t, h.Beam("cast", "status", "--json"))
		if err := json.Unmarshal([]byte(result.Out), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	dlnaOK(t, h.Beam("cast", long, short))
	WaitFor(t, 45*time.Second, "the cast to play", func() bool { return status().State == "playing" })
	if r.state() != "PLAYING" {
		t.Fatal("renderer is not playing")
	}
	var titles []string
	for _, q := range status().Queue {
		titles = append(titles, q.Title)
	}
	if !slices.Equal(titles, []string{"long clip.mp4", "short.mp4"}) {
		t.Fatalf("queue %q", titles)
	}
	dlnaOK(t, h.Beam("cast", "pause"))
	Wait(t, "the renderer to pause", func() bool { return r.state() == "PAUSED_PLAYBACK" })
	Wait(t, "cast to see the pause", func() bool { return status().State == "paused" })
	dlnaOK(t, h.Beam("cast", "resume"))
	Wait(t, "the renderer to play again", func() bool { return r.state() == "PLAYING" })
	dlnaOK(t, h.Beam("seek", "30"))
	Wait(t, "the renderer to be past 0:30", func() bool { return r.position() >= 30 })
	Wait(t, "cast to follow the position", func() bool { return status().Position >= 30 })
	dlnaOK(t, h.Beam("cast", "next"))
	WaitFor(t, 45*time.Second, "the second video to play", func() bool { s := status(); return s.Index == 1 && s.State == "playing" })
	dlnaContains(t, r.uri(), "/file/")
	WaitFor(t, 45*time.Second, "the queue to finish", func() bool { return status().State == "idle" })
	if got := status().Message; got != "Finished" {
		t.Fatalf("finish message %q", got)
	}
	dlnaOK(t, h.Beam("cast", "restart"))
	WaitFor(t, 45*time.Second, "the restart", func() bool { return r.state() == "PLAYING" })
	dlnaOK(t, h.Beam("cast", "stop"))
	Wait(t, "the stop", func() bool { s := r.state(); return s == "STOPPED" || s == "NO_MEDIA_PRESENT" })
}
