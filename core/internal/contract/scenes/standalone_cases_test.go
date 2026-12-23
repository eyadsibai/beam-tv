//go:build linux || darwin

package scenes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

// A scene's child commands read the config again. A speaker selected for the
// scene (by option or environment) still wins over BEAM_SONOS in that config.
func TestSceneSpeakerOverridesSavedDefault(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	sim, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { sim.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", sim.Port()))
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.9'\n[environment]\nBEAM_SONOS = 'arc'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.9'\n[speaker.bedroom]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	scene(t, h, "movie", "vol 20\n")

	for _, tc := range []struct {
		home *contract.Home
		args []string
	}{
		{h, []string{"-s", "bedroom", "movie"}},
		{h.With("BEAM_SONOS=bedroom"), []string{"movie"}},
	} {
		must(t, sim.Set(map[string]any{"volume": 25, "clear": true}))
		tc.home.Beam(tc.args...).Want(0, "> rimokon vol 20\n", "")
		if got := sim.State(); got.Volume != 20 || len(got.Actions) != 1 || got.Actions[0].Action != "SetVolume" {
			t.Errorf("beam %v: selected speaker volume %d, actions %+v", tc.args, got.Volume, got.Actions)
		}
	}
}

// With an available TV and a linked speaker, the movie opens on the TV and its
// volume line reaches the speaker. An invalid explicit selector still prevents
// every earlier effect, including launching the app.
func TestSceneLaunchAndLinkedSpeakerSelection(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	spk, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { spk.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", spk.Port()))
	h.ConfigTOML("default = 'den'\n[tv.den]\nspeaker = 'bar'\nkind = 'lg'\nhost = '" + (tv.Host()) + "'\n[speaker.bar]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	tv.Set(map[string]any{"clear": true})

	for _, tc := range []struct{ line, why string }{
		{"-s nowhere vol 20", "no speaker called 'nowhere' (known: bar)"},
		{"--speaker=nowhere mute", "no speaker called 'nowhere' (known: bar)"},
		{"-t den --speaker nowhere vol 5", "no speaker called 'nowhere' (known: bar)"},
		{"--tv=den --sonos nowhere vol 5", "no speaker called 'nowhere' (known: bar)"},
		{"-t gone key up", "no TV called 'gone' (known: den)"},
		{"--tv=gone vol 5", "no TV called 'gone' (known: den)"},
	} {
		file := scene(t, h, "movie", "app netflix\n"+tc.line+"\n")
		h.Beam("movie").Want(1, "", "beam: "+file+":2: "+tc.why+"; nothing in the scene ran\n")
		var s lg.State
		tv.State(&s)
		if len(s.Launches) != 0 || s.App != "com.webos.app.livetv" || s.Volume != 12 || len(spk.State().Actions) != 0 {
			t.Errorf("invalid scene %q changed the TV or speaker", tc.line)
		}
	}

	scene(t, h, "movie", "app netflix\nvol 20\n")
	h.Beam("movie").Want(0, "> rimokon app netflix\nlaunched Netflix\n> rimokon vol 20\n", "")
	var s lg.State
	tv.State(&s)
	if s.App != "netflix" || s.Volume != 12 || spk.State().Volume != 20 {
		t.Errorf("movie: TV app %q, TV volume %d, speaker volume %d", s.App, s.Volume, spk.State().Volume)
	}
}

// The scene's unnamed renewal belongs to all LGs with a saved token, even
// when the current TV is Samsung, CEC or DLNA. Naming a non-LG expressly
// (on the scene or its line) prevents the all-TV renewal.
func TestSceneDevModeRenewSelectsOnlyLGs(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	var mu sync.Mutex
	var received []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		received = append(received, path.Base(r.URL.Path)+" "+r.URL.Query().Get("sessionToken"))
		mu.Unlock()
		fmt.Fprint(w, `{"result":"success","errorMsg":"512:00:00"}`)
	}))
	t.Cleanup(srv.Close)
	h = h.With("LGTV_DEVMODE_URL=" + srv.URL)
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
	for name, value := range map[string]string{"lounge": "loungeToken1", "office": "officeToken1", "den": "denToken1234", "attic": ""} {
		h.File("config/beam/keys/"+name+".lg-devmode-token", value+"\n", 0o600)
	}
	// Empty file rather than a newline is the unsaved-token case.
	h.File("config/beam/keys/attic.lg-devmode-token", "", 0o600)
	drain := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := received
		received = nil
		return out
	}
	configure := func(defaultTV, other string) {
		kind, host, _ := strings.Cut(other, " ")
		h.ConfigTOML(fmt.Sprintf("default = %s\n[tv.den]\nkind = %s\nhost = %s\n", contract.TOMLString(defaultTV), contract.TOMLString(kind), contract.TOMLString(host)) +
			"[tv.lounge]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.office]\nkind = 'lg'\nhost = '127.0.0.10'\n[tv.attic]\nkind = 'lg'\nhost = '127.0.0.12'\n[speaker.kitchen]\nkind = 'sonos'\nhost = '127.0.0.13'\n")
	}
	const renewal = "Developer Mode session renewed (512:00:00 remaining)\n"
	want := []string{"ResetDevModeSession.dev loungeToken1", "CheckDevModeSession.dev loungeToken1",
		"ResetDevModeSession.dev officeToken1", "CheckDevModeSession.dev officeToken1"}
	for _, kind := range []string{"samsung 127.0.0.11", "cec auto", "dlna 127.0.0.11"} {
		configure("den", kind)
		scene(t, h, "renew", "devmode renew\n")
		h.Beam("renew").Want(0, "> rimokon devmode renew\n"+renewal+renewal, "")
		if got := drain(); !slices.Equal(got, want) {
			t.Errorf("default %s: requests %q, want %q", kind, got, want)
		}
	}

	const refused = "beam: devmode is for LG webOS TVs only\n"
	for _, tc := range []struct {
		current, line string
		args          []string
	}{
		{"lounge", "-t den devmode renew", []string{"renew"}},
		{"lounge", "devmode renew", []string{"-t", "den", "renew"}},
		{"den", "-s kitchen devmode renew", []string{"renew"}},
	} {
		configure(tc.current, "cec auto")
		scene(t, h, "renew", tc.line+"\n")
		h.Beam(tc.args...).Want(1, "> rimokon "+tc.line+"\n", refused)
		if got := drain(); len(got) != 0 {
			t.Errorf("non-LG scene %q %v: unexpectedly renewed %q", tc.line, tc.args, got)
		}
	}
}

// All spellings previously guarded by the old sleep-timer API work in a scene
// now: the command is executed and the same timer record is set or cancelled.
func TestSceneSleepTimerForms(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	h.Stub("systemd-run", "exit 0")
	h.Stub("systemctl", "exit 0")
	record := h.Path("run/beam-sleep/living.json")
	for i, set := range []string{"off --in 5", "off --in=5", "tv off --in 5"} {
		cancel := []string{"off --cancel", "tv off --cancel", "tv off --cancel"}[i]
		scene(t, h, "later", set+"\n")
		h.Beam("later").WantMatch(0, regexp.QuoteMeta("> rimokon "+set+"\n")+
			`living turns off in 5 min, at \d\d:\d\d \(cancel: rimokon -t living tv off --cancel\)
`, "")
		data, err := os.ReadFile(record)
		must(t, err)
		var got struct {
			TV      string `json:"tv"`
			Seconds int    `json:"seconds"`
		}
		must(t, json.Unmarshal(data, &got))
		if got.TV != "living" || got.Seconds != 300 {
			t.Errorf("%s saved timer %+v, want living 300 seconds", set, got)
		}
		scene(t, h, "awake", cancel+"\n")
		h.Beam("awake").Want(0, "> rimokon "+cancel+"\ncancelled living's sleep timer\n", "")
		if _, err := os.Stat(record); !os.IsNotExist(err) {
			t.Errorf("%s left the timer: %v", cancel, err)
		}
	}
}
