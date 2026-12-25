//go:build linux || darwin

package roku

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	rokusim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

type home struct {
	*contract.Home
	t   *testing.T
	sim *rokusim.Sim
}

func newTV(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	sim, err := rokusim.Start(rokusim.Options{Host: contract.Loopback(t), Port: rokusim.FreePort, SSDPPort: rokusim.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	h := contract.New(t)
	h.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'roku'\nhost = '%s'\napi_port = %d\nextra.port = 'preserve this text'\n", sim.Host(), sim.Port()))
	return &home{Home: h, t: t, sim: sim}
}

func (h *home) set(changes map[string]any) {
	h.t.Helper()
	if err := h.sim.Set(changes); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) keys(want ...string) {
	h.t.Helper()
	if got := h.sim.State().Keys; !slices.Equal(got, want) {
		h.t.Fatalf("keys = %v, want %v", got, want)
	}
}

func (h *home) wantNoEffects() {
	h.t.Helper()
	s := h.sim.State()
	if len(s.Keys) != 0 || len(s.Launches) != 0 || s.Text != "" {
		h.t.Fatalf("unexpected device effects: %+v", s)
	}
}

func TestHostHelpAndBadVerb(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "tv", "host").Want(0, h.sim.Host()+"\n", "")
	r := h.Run("rimokon", "tv", "--help")
	r.WantMatch(0, `(?s).+`, "")
	for _, verb := range []string{"find", "status", "on", "off", "vol", "mute", "unmute", "play", "pause", "input", "apps", "app", "youtube", "key", "type", "host", "remote", "pipe"} {
		if !strings.Contains(r.Out, verb) {
			t.Errorf("help misses %s", verb)
		}
	}
	h.Run("rimokon", "tv", "frobnicate").WantMatch(2, "", `rimokon: .*unknown command.*frobnicate.*\n`)
	if got := h.sim.State().Requests; len(got) != 0 {
		t.Errorf("help/host/unknown contacted the receiver: %v", got)
	}
}

func TestRemoteCapabilitiesReachTheCurrentTVAndPicker(t *testing.T) {
	h := newTV(t)
	r := h.Run("rimokon", "status", "--json")
	var status struct {
		TV struct {
			ControlOnly bool `json:"control_only"`
			VolumeSteps bool `json:"volume_steps_only"`
		} `json:"tv"`
		TVs []struct {
			ControlOnly bool `json:"control_only"`
		} `json:"tvs"`
	}
	if err := json.Unmarshal([]byte(r.Out), &status); err != nil {
		t.Fatal(err)
	}
	if !status.TV.ControlOnly || !status.TV.VolumeSteps || len(status.TVs) != 1 || !status.TVs[0].ControlOnly {
		t.Errorf("status doesn't give the remote and picker the driver's capabilities: %+v", status)
	}
}

func TestStatusAndInputsWithoutInventingVolume(t *testing.T) {
	h := newTV(t)
	h.set(map[string]any{"app": "12"})
	h.Run("rimokon", "tv", "status").Want(0, "tv:      Living Room Roku TV\npower:   on\napp:     12\n", "")
	h.set(map[string]any{"app": "tvinput.hdmi3"})
	h.Run("rimokon", "tv", "status").Want(0, "tv:      Living Room Roku TV\npower:   on\napp:     tvinput.hdmi3\ninput:   HDMI 3\n", "")
	h.set(map[string]any{"app": ""})
	h.Run("rimokon", "tv", "status").Want(0, "tv:      Living Room Roku TV\npower:   on\napp:     home\n", "")
	h.set(map[string]any{"power": "DisplayOff"})
	h.Run("rimokon", "tv", "status").Want(1, "tv:      Living Room Roku TV\npower:   standby\n", "")
	h.set(map[string]any{"kind": "stick"})
	h.Run("rimokon", "tv", "status").Want(0, "tv:      Bedroom Roku (Roku Streaming Stick 4K)\npower:   on\napp:     home\n", "")
}

func TestPowerExplicitAndStickPower(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "off").Want(0, "", "")
	if s := h.sim.State(); s.Power != "DisplayOff" {
		t.Fatal("off left screen on")
	}
	h.Run("rimokon", "on").Want(0, "asked the TV to turn on\n", "")
	if h.sim.State().Power != "PowerOn" {
		t.Fatal("on left screen off")
	}
	h.keys("PowerOff", "PowerOn")
	h.set(map[string]any{"kind": "stick", "clear": true})
	h.Run("rimokon", "off").WantMatch(1, "", `rimokon: off failed: .*streaming player.*\n`)
	h.Run("rimokon", "on").Want(0, "this Roku streaming player is always on\n", "")
	h.keys()
}

func TestAllKeysValidatedBeforeAnyPress(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "key", "up", "DOWN", "left", "right", "ok", "back", "home").Want(0, "", "")
	h.Run("rimokon", "key", "enter", "select", "info", "InstantReplay", "search", "backspace").Want(0, "", "")
	h.Run("rimokon", "ff").Want(0, "", "")
	h.Run("rimokon", "rew").Want(0, "", "")
	h.keys("Up", "Down", "Left", "Right", "Select", "Back", "Home", "Select", "Select", "Info", "InstantReplay", "Search", "Backspace", "Fwd", "Rev")
	h.set(map[string]any{"clear": true})
	h.Run("rimokon", "key", "up", "nosuchkey").WantMatch(1, "", `rimokon: .*nosuchkey.*\n`)
	h.keys()
}

func TestPlayAndPauseAreIdempotent(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "youtube", "dQw4w9WgXcQ").Want(0, "", "")
	h.Run("rimokon", "pause").Want(0, "", "")
	h.Run("rimokon", "pause").Want(0, "", "")
	if s := h.sim.State(); s.Playing == nil || s.Playing.State != "pause" {
		t.Fatal("pause did not leave paused")
	}
	h.Run("rimokon", "play").Want(0, "", "")
	if s := h.sim.State(); s.Playing == nil || s.Playing.State != "play" {
		t.Fatal("play did not resume")
	}
	h.keys("Play", "Play")
	h.set(map[string]any{"app": "", "clear": true})
	h.Run("rimokon", "pause").WantMatch(1, "", `rimokon: .*playing or paused.*\n`)
	h.keys()
}

func TestVolumeOnlyStepsAndUnmute(t *testing.T) {
	h := newTV(t)
	for _, step := range []string{"up", "down", "down"} {
		h.Run("rimokon", "vol", step).Want(0, "", "")
	}
	if s := h.sim.State(); s.Volume != 19 {
		t.Fatalf("volume = %d", s.Volume)
	}
	h.keys("VolumeUp", "VolumeDown", "VolumeDown")
	h.Run("rimokon", "mute").Want(0, "", "")
	if !h.sim.State().Muted {
		t.Fatal("mute had no effect")
	}
	h.Run("rimokon", "unmute").Want(0, "", "")
	h.Run("rimokon", "unmute").Want(0, "", "")
	if s := h.sim.State(); s.Muted || s.Volume != 19 {
		t.Fatalf("unmute state = %v %d", s.Muted, s.Volume)
	}
	h.set(map[string]any{"clear": true})
	h.Run("rimokon", "vol", "30").WantMatch(1, "", `rimokon: .*vol up.*vol down.*\n`)
	h.Run("rimokon", "vol").WantMatch(1, "", `rimokon: .*vol up.*vol down.*\n`)
	h.keys()
}

func TestInputsTVVersusStick(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "input", "2").WantMatch(0, `switched to HDMI_2 \(HDMI 2\)\n`, "")
	if h.sim.State().App != "tvinput.hdmi2" {
		t.Fatal("HDMI 2 was not selected")
	}
	h.Run("rimokon", "input", "tuner").WantMatch(0, `switched to tuner \(Live TV\)\n`, "")
	if h.sim.State().App != "tvinput.dtv" {
		t.Fatal("tuner was not selected")
	}
	h.Run("rimokon", "input", "av").WantMatch(0, `switched to av \(AV\)\n`, "")
	h.keys("InputHDMI2", "InputTuner", "InputAV1")
	h.set(map[string]any{"clear": true})
	h.Run("rimokon", "input", "9").WantMatch(1, "", `rimokon: .*no input matching.*\n`)
	h.set(map[string]any{"kind": "stick"})
	h.Run("rimokon", "input", "1").WantMatch(2, "", `rimokon: .*can't switch inputs.*\n`)
	h.keys()
}

func TestAppListAndResolveOnlyInstalledChannels(t *testing.T) {
	h := newTV(t)
	r := h.Run("rimokon", "tv", "apps")
	r.WantMatch(0, `(?s).+`, "")
	for _, app := range []string{"Netflix", "YouTube", "Prime Video", "Disney Plus"} {
		if !strings.Contains(r.Out, app) {
			t.Errorf("app missing: %s", app)
		}
	}
	r = h.Run("rimokon", "tv", "apps", "--json")
	r.WantMatch(0, `(?s).*"id": "837", "name": "YouTube".*`, "")
	if strings.Contains(r.Out, "tvinput.") {
		t.Fatal("input leaked into apps")
	}
	for _, a := range []struct{ query, id string }{{"netflix", "12"}, {"Prime Video", "13"}, {"disney", "291097"}, {"13535", "13535"}} {
		h.Run("rimokon", "app", a.query).WantMatch(0, `launched .+\n`, "")
		if h.sim.State().App != a.id {
			t.Fatalf("app %s did not launch %s", a.query, a.id)
		}
	}
	h.set(map[string]any{"clear": true})
	h.Run("rimokon", "app", "nosuchapp").WantMatch(1, "", `rimokon: .*no app matching.*\n`)
	h.Run("rimokon", "app", "tvinput.hdmi1").WantMatch(1, "", `rimokon: .*no app matching.*\n`)
	h.wantNoEffects()
	h.set(map[string]any{"apps": []map[string]string{{"id": "555", "name": "Test Channel"}}})
	h.Run("rimokon", "app", "test channel").Want(0, "launched Test Channel\n", "")
	if h.sim.State().App != "555" {
		t.Fatal("custom channel did not launch")
	}
}

func TestYouTubeDeepLinksAndTypingEscapes(t *testing.T) {
	h := newTV(t)
	const video = "dQw4w9WgXcQ"
	for _, link := range []string{"https://youtu.be/" + video, "https://www.youtube.com/watch?v=" + video + "&t=42", video} {
		h.Run("rimokon", "tv", "youtube", link).Want(0, "", "")
	}
	for _, launch := range h.sim.State().Launches {
		if launch.ID != "837" || launch.Params.Get("contentId") != video || launch.Params.Get("mediaType") != "live" {
			t.Fatalf("bad YouTube launch %+v", launch)
		}
	}
	if len(h.sim.State().Launches) != 3 {
		t.Fatal("missing launch")
	}
	h.set(map[string]any{"clear": true})
	h.Run("rimokon", "youtube", "https://example.com/not-a-video").WantMatch(1, "", `rimokon: .*YouTube.*\n`)
	h.wantNoEffects()
	const text = "hé llo&1/?#%+"
	h.Run("rimokon", "type", text).Want(0, "", "")
	if got := h.sim.State().Text; got != text {
		t.Fatalf("text = %q, want %q", got, text)
	}
	for _, key := range h.sim.State().Keys {
		if !strings.HasPrefix(key, "Lit_") {
			t.Errorf("not a literal: %s", key)
		}
	}
	h.set(map[string]any{"clear": true})
	h.Run("rimokon", "type", "--enter", "x").Want(0, "", "")
	h.keys("Lit_x", "Enter")
}

func TestLimitedAndDisabledControlsRefuseClearly(t *testing.T) {
	h := newTV(t)
	for _, mode := range []string{"limited", "disabled"} {
		h.set(map[string]any{"control": mode, "clear": true})
		for _, args := range [][]string{{"key", "home"}, {"app", "netflix"}, {"youtube", "dQw4w9WgXcQ"}, {"type", "x"}, {"off"}} {
			h.Run("rimokon", args...).WantMatch(1, "", `rimokon: .*Control by mobile apps.*\n`)
		}
		h.wantNoEffects()
		if h.sim.State().Forbidden == 0 {
			t.Fatal("no refusal reached the simulator")
		}
	}
	h.Run("rimokon", "tv", "status").WantMatch(1, "", `rimokon: .*Control by mobile apps.*\n`)
}

func TestUnreachableNamesSelectedHost(t *testing.T) {
	// Reserve a loopback port throughout the command but do not listen for HTTP.
	h := newTV(t)
	listener, err := net.Listen("tcp", net.JoinHostPort(h.sim.Host(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	h.ConfigTOML(fmt.Sprintf("[tv.living]\nkind='roku'\nhost='%s'\napi_port=%d\n", h.sim.Host(), port))
	h.Run("rimokon", "tv", "status").WantMatch(1, "", `rimokon: .*`+regexp.QuoteMeta(h.sim.Host())+`.*\n`)
}

func TestPipeTextDeletionAndWake(t *testing.T) {
	h := newTV(t)
	h.Input("key UP\ntext hé\ndel 1\nenter\nwake\n").Run("rimokon", "pipe").Want(0, "{\"power\": \"Active\"}\n{\"ready\": true, \"keyboard\": false}\n", "")
	h.keys("Up", "Lit_h", "Lit_é", "Backspace", "Enter", "PowerOn")
	if s := h.sim.State(); s.Text != "h" {
		t.Fatalf("pipe text = %q", s.Text)
	}
}

func TestHoldReleasesTheKey(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "key", "--hold", "100ms", "right").Want(0, "", "")
	h.keys("down:Right", "up:Right")
}

func TestPairNeedsNoKey(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "pair").Want(0, "Roku needs no pairing\n", "")
	h.wantNoEffects()
}

func TestSavedIdentityMismatchRefusesMutation(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML(fmt.Sprintf("[tv.living]\nkind='roku'\nhost='%s'\napi_port=%d\nmac='aa:bb:cc:dd:ee:ff'\n", h.sim.Host(), h.sim.Port()))
	h.Run("rimokon", "key", "home").WantMatch(1, "", `rimokon: .*different Roku.*rimokon setup.*\n`)
	h.wantNoEffects()
}

func TestLearnedMACBelongsOnlyToTheSelectedECPEndpoint(t *testing.T) {
	h := newTV(t)
	otherPort := h.sim.Port() + 1
	if otherPort > 65535 {
		otherPort = h.sim.Port() - 1
	}
	h.ConfigTOML(fmt.Sprintf("default='living'\n[tv.living]\nkind='roku'\nhost='%s'\napi_port=%d\n[tv.second]\nkind='roku'\nhost='%s'\napi_port=%d\n", h.sim.Host(), h.sim.Port(), h.sim.Host(), otherPort))
	h.Run("rimokon", "tv", "status").WantMatch(0, `(?s).*power:   on.*`, "")
	r := h.Run("rimokon", "tvs", "--json")
	r.WantMatch(0, `(?s).+`, "")
	var tvs []struct {
		Name string `json:"name"`
		MAC  string `json:"mac"`
	}
	if err := json.Unmarshal([]byte(r.Out), &tvs); err != nil {
		t.Fatal(err)
	}
	if len(tvs) != 2 || tvs[0].Name != "living" || tvs[0].MAC == "" || tvs[1].Name != "second" || tvs[1].MAC != "" {
		t.Fatal("MAC learning crossed ECP endpoints")
	}
}
