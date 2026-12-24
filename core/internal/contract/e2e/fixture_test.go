//go:build linux || darwin

// Package e2e runs the terminal's end-to-end simulator journeys against the
// actual staged or built beam executable, with a new scratch home for each.
package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestMain(m *testing.M) {
	if os.Getenv("RIMOKON_E2E_REAL") != "" {
		fmt.Fprintln(os.Stderr, "the simulator E2E suite cannot run hardware acceptance; use the explicitly built rimokon-e2e-real with the hardware opt-ins (see core/cmd/rimokon-e2e-real/README.md)")
		os.Exit(2)
	}
	contract.Main(m, contract.Programs{"sonos": e2eSoco})
}

const (
	tvName  = "living"
	liveTV  = "com.webos.app.livetv"
	homeApp = "com.webos.app.home"
	browser = "com.webos.app.browser"
	youtube = "youtube.leanback.v4"
	mac     = lg.DefaultMAC
)

var standby = regexp.MustCompile(`(?i)standby|suspend|^off$`)

type journey struct {
	*contract.Home
	t            *testing.T
	tv           *lg.Sim
	den, kitchen *sonos.Sim
}

// requireNetwork is also checked before adding external media programs to PATH
// or starting the wildcard WOL listener. The native simulator E2E runner, like
// its old runner, needs a verified private Linux network.
func requireNetwork(t *testing.T) {
	t.Helper()
	if os.Getenv("RIMOKON_E2E_SIM") != "1" {
		t.Skip("set RIMOKON_E2E_SIM=1 to run the native simulator journeys")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the simulator E2E runner requires a private Linux network namespace")
	}
	contract.Need(t, contract.E2ENetwork(), "the simulator E2E runner needs a verified private Linux network")
}

func newJourney(t *testing.T, wol bool) *journey {
	t.Helper()
	requireNetwork(t)
	if wol && contract.OneLoopback() {
		t.Skip("Wake-on-LAN needs more than one loopback address")
	}
	h := &journey{Home: contract.New(t), t: t}
	h.tv = startTV(t, wol, true)
	h.Home = h.With(
		"DLNA_PORT="+strconv.Itoa(freePort(t)), "XDG_PICTURES_DIR="+h.Path("Pictures"),
		"LGTV_DEVMODE_URL=http://"+net.JoinHostPort(h.tv.Host(), strconv.Itoa(h.tv.ControlPort())),
	)
	must(t, os.Mkdir(h.Path("Pictures"), 0o700))
	h.Stub("avahi-resolve", "exit 1")
	h.writeConfig("")
	h.ok("tv", "pair")
	must(t, h.tv.Set(map[string]any{"clear": true}))
	t.Cleanup(func() { h.Beam("tv", "off", "--cancel") })
	return h
}

func startTV(t *testing.T, wol, dlna bool) *lg.Sim {
	t.Helper()
	if wol {
		requireNetwork(t)
		// The simulator attempts both ports and can start even when neither
		// is available. Fail here rather than waiting for an unwakeable TV.
		var ready bool
		var failure error
		for _, port := range []string{"9", "7"} {
			listener, err := net.ListenPacket("udp4", "0.0.0.0:"+port)
			if err == nil {
				must(t, listener.Close())
				ready = true
			} else {
				failure = err
			}
		}
		if !ready {
			t.Fatalf("Wake-on-LAN fixture cannot bind UDP 7 or 9 in the private namespace: %v", failure)
		}
	}
	tv, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), WOL: wol, DLNA: dlna, MAC: mac})
	must(t, err)
	t.Cleanup(func() { must(t, tv.Close()) })
	return tv
}

func newSpeakerJourney(t *testing.T) *journey {
	t.Helper()
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	h := newJourney(t, false)
	h.den = startSpeaker(t, "Den", 25)
	h.kitchen = startSpeaker(t, "Kitchen", 40)
	h.writeConfig("den")
	return h
}

func startSpeaker(t *testing.T, name string, volume int) *sonos.Sim {
	t.Helper()
	return startSpeakerWithOptions(t, sonos.Options{
		Host: contract.Loopback(t, sonos.DefaultPort), Name: name, Volume: &volume,
	})
}

func startSpeakerWithOptions(t *testing.T, options sonos.Options) *sonos.Sim {
	t.Helper()
	s, err := sonos.Start(options)
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	return s
}

func (h *journey) writeConfig(link string, extra ...string) {
	h.t.Helper()
	lines := []string{fmt.Sprintf("default = %s\n[tv.%s]\nkind = 'lg'\nhost = %s\nmac = %s", contract.TOMLString(tvName), contract.TOMLKey(tvName), contract.TOMLString(h.tv.Host()), contract.TOMLString(mac))}
	if link != "" {
		lines = append(lines, "speaker = "+contract.TOMLString(link))
	}
	hosts := []string{"127.0.0.1", "localhost", h.tv.Host()}
	if h.den != nil {
		lines = append(lines, fmt.Sprintf("[speaker.den]\nkind = 'sonos'\nhost = %s", contract.TOMLString(h.den.Host())), fmt.Sprintf("[speaker.kitchen]\nkind = 'sonos'\nhost = %s", contract.TOMLString(h.kitchen.Host())))
		hosts = append(hosts, h.den.Host(), h.kitchen.Host())
	}
	h.ConfigTOML(strings.Join(append(lines, extra...), "\n") + "\n")
	h.Home = h.With("no_proxy="+strings.Join(hosts, ","), "NO_PROXY="+strings.Join(hosts, ","))
}

func (h *journey) ok(args ...string) *contract.Result {
	h.t.Helper()
	r := h.Beam(args...)
	if r.Code != 0 {
		h.t.Fatalf("beam %s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
	}
	return r
}

func (h *journey) statusJSON() map[string]any {
	h.t.Helper()
	return decode[map[string]any](h.t, h.ok("status", "--json").Out)
}

type tvStatus struct {
	Reachable bool   `json:"reachable"`
	On        bool   `json:"on"`
	Power     string `json:"power"`
	Volume    *int   `json:"volume"`
	Muted     *bool  `json:"muted"`
	App       string `json:"app"`
	SleepIn   *int   `json:"sleep_in"`
}

func (h *journey) status() tvStatus {
	h.t.Helper()
	return decode[struct {
		TV tvStatus `json:"tv"`
	}](h.t, h.ok("status", "--json").Out).TV
}

func (h *journey) waitTV(what string, limit time.Duration, cond func(lg.State) bool) {
	h.t.Helper()
	h.Within(limit, what, func() bool { return cond(h.tv.State()) })
}

func (h *journey) setTV(changes map[string]any) { h.t.Helper(); must(h.t, h.tv.Set(changes)) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, got, expected any) {
	t.Helper()
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %#v, want %#v", got, expected)
	}
}

func contains(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Fatalf("%q does not contain %q", text, part)
	}
}

func notContains(t *testing.T, text, part string) {
	t.Helper()
	if strings.Contains(text, part) {
		t.Fatalf("%q contains %q", text, part)
	}
}

func match(t *testing.T, text, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		t.Fatalf("%q does not match %q", text, pattern)
	}
}

func decode[T any](t *testing.T, text string) T {
	t.Helper()
	var value T
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return value
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return b
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	must(t, l.Close())
	return port
}

// These executables are needed only for local generated media. They are
// deliberately absent from the ordinary test home's PATH. Use a private
// namespace, exact tool names, the usual sealed environment and local URLs.
func (h *journey) mediaTool(name string) {
	h.t.Helper()
	requireNetwork(h.t)
	switch name {
	case "ffmpeg", "ffprobe", "yt-dlp":
	default:
		h.t.Fatalf("%s is not a media fixture tool", name)
	}
	path, err := exec.LookPath(name)
	contract.Need(h.t, err == nil, "casting needs "+name)
	path, err = filepath.Abs(path)
	must(h.t, err)
	if name == "yt-dlp" {
		// The explicitly installed optional media tool may need an env
		// Python shebang. Only its resolved interpreter is available in
		// this verified fixture, rather than ambient Python in every home.
		interpreter, err := acceptance.YTDLPInterpreter(path, os.Getenv("PATH"))
		if errors.Is(err, acceptance.ErrYTDLPInterpreterUnavailable) {
			contract.Need(h.t, false, err.Error())
		}
		must(h.t, err)
		if interpreter != "" {
			h.Stub("python3", acceptance.PythonInterpreterCommand(interpreter))
		}
		h.Stub(name, pythonBackedToolCommand(path))
		return
	}
	h.Stub(name, "exec "+py.ShellQuote(path)+` "$@"`)
}

// Only the explicitly selected Python-backed external test tools inherit
// this setting. They must not write bytecode beside host-owned packages.
func pythonBackedToolCommand(path string) string {
	return "export PYTHONDONTWRITEBYTECODE=1\nexec " + py.ShellQuote(path) + ` "$@"`
}

var direct = &http.Client{
	Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	Timeout:   90 * time.Second,
}

func localURL(host string, port int, path string) string {
	return fmt.Sprintf("http://%s%s", net.JoinHostPort(host, strconv.Itoa(port)), path)
}
