//go:build linux || darwin

// Package chromecast holds beam's Google Cast commands to the same output, exit
// status and device effects in both dispatchers. The unchanged Cast simulator
// serves its receiver and Eureka endpoints on a loopback address of the test's
// own. YouTube gets as far as the simulator's screen ID; outbound HTTPS goes to
// the dead proxy provided by contract.New.
package chromecast

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const (
	deviceName = "Kitchen TV"
	nowhere    = "127.0.0.9"
	video      = "dQw4w9WgXcQ"
	mdx        = "urn:x-cast:com.google.youtube.mdx"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

type castSim struct {
	host string
	proc *contract.Process
}

func (s *castSim) Host() string     { return s.host }
func (s *castSim) ControlPort() int { return 8008 }

func (s *castSim) Close() error {
	if !s.proc.Ended() {
		s.proc.Signal(syscall.SIGTERM)
	}
	s.proc.Wait()
	return nil
}

type home struct {
	*contract.Home
	t   *testing.T
	sim *contract.Sim
}

func newCast(t *testing.T) *home {
	t.Helper()
	return newCastWithPython(t, "exec python3 -B")
}

func newCastWithPython(t *testing.T, python string) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t}
	for _, tool := range []string{"python3", "openssl"} {
		path, err := exec.LookPath(tool)
		contract.Need(t, err == nil, "the Cast simulator needs "+tool)
		if tool == "openssl" {
			// Keep the general contract home allowlist unchanged. Only the
			// simulator uses this stand-in, to make its throwaway certificate:
			// anything else is refused, and said at the end.
			h.Stub(tool, `[ "$1" = req ] && exec `+py.ShellQuote(path)+` "$@"
printf '%s\n' "$*" >>"$HOME/openssl-runs"
echo "openssl $*: only the Cast simulator's openssl req" >&2
exit 127`)
		}
	}
	host := contract.Loopback(t, 8009, 8443, 8008)
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		script := py.ShellQuote(contract.Repo("tests", "sim", "cast_sim.py"))
		p := h.Script(python + " " + script + " --host " + host)
		p.CloseInput()
		h.Within(60*time.Second, "the Cast simulator to start", func() bool {
			return strings.Contains(p.Out(), "Cast simulator on "+host) || p.Ended()
		})
		if p.Ended() {
			return nil, fmt.Errorf("Cast simulator exited: %q", p.Wait().Err)
		}
		return &castSim{host, p}, nil
	})
	h.Stub("avahi-resolve", "exit 1")
	h.Stub("uv", `printf '%s\n' "$*" >>"$HOME/uv-runs"; exit 127`)
	t.Cleanup(func() {
		for tool, runs := range map[string]string{"uv": "uv-runs", "openssl": "openssl-runs"} {
			if out, err := os.ReadFile(h.Path(runs)); err == nil {
				t.Errorf("a Cast command ran %s: %q", tool, out)
			} else if !os.IsNotExist(err) {
				t.Error(err)
			}
		}
	})
	h.tv(h.sim.Host())
	return h
}

// openssl is in the home for the simulator's certificate (openssl req) and nothing else:
// anything else that runs it, as beam might, is refused and said.
func TestOpensslIsTheSimulatorsOnly(t *testing.T) {
	h := newCast(t)
	r := h.Script("openssl version").Wait()
	if r.Code != 127 || !strings.Contains(r.Err, "openssl version: only the Cast simulator's openssl req") {
		t.Errorf("openssl version: code %d, said %q", r.Code, r.Err)
	}
	if runs, err := os.ReadFile(h.Path("openssl-runs")); err != nil || string(runs) != "version\n" {
		t.Errorf("noted %q, %v", runs, err)
	}
	os.Remove(h.Path("openssl-runs")) // said here, not again at the end
}

func (h *home) tv(host string) {
	h.t.Helper()
	h.Config("BEAM_TV=kitchen", `BEAM_TV_kitchen="chromecast `+host+`"`)
}

func (h *home) reset() {
	h.t.Helper()
	h.sim.Set(map[string]any{"reset": true, "refuse": false})
}

type message struct {
	NS   string
	Type string
	Dest string
}

type eurekaRequest struct {
	Port int
	Host string
}

type castState struct {
	App         string
	Volume      int
	Muted       bool
	Connections int
	Eureka      []eurekaRequest
	ScreenIDs   []string `json:"screen_ids"`
	Media       *struct{ State string }
	Messages    []message
}

func (h *home) state() castState {
	h.t.Helper()
	var state castState
	h.sim.State(&state)
	return state
}

func (h *home) sent() []message {
	h.t.Helper()
	return slices.DeleteFunc(h.state().Messages, func(m message) bool { return m.NS == "tp.heartbeat" })
}

func (h *home) types(namespace string) (types []string) {
	h.t.Helper()
	for _, m := range h.sent() {
		if m.NS == namespace {
			types = append(types, m.Type)
		}
	}
	return types
}

func (h *home) wantNoMessages() {
	h.t.Helper()
	if messages := h.sent(); len(messages) != 0 {
		h.t.Errorf("the device received %v", messages)
	}
}

func (h *home) wantVolume(volume int, muted bool) {
	h.t.Helper()
	s := h.state()
	if s.Volume != volume || s.Muted != muted {
		h.t.Errorf("device volume %d, muted %t; want %d, %t", s.Volume, s.Muted, volume, muted)
	}
}

func textStatus(name, app, volume string) string {
	return fmt.Sprintf("tv:      %s\npower:   Active\napp:     %s\nvolume:  %s\n", name, app, volume)
}

func unreachable(host string) string {
	return fmt.Sprintf("chromecast: can't reach the Cast device at %s\n", host)
}

func cant(word string) string {
	return "beam: kitchen is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam tv play, pause, stop, youtube work; '" +
		word + "' doesn't\n"
}
