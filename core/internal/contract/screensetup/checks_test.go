//go:build linux || darwin

package screensetup

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// Without a terminal nothing is asked, and nothing done.

// A secret is looked for in what the log says, not in its times and process ids: the PIN
// (7294) was "found" in a line from process 57294.
func TestTheLogsWords_APidOrTimeThatHoldsThePIN(t *testing.T) {
	log := "2026-12-15T11:22:12.510+0000 beam INFO [5" + pin + "] screen pair: exit 0 in 6.54s\n" +
		"2026-12-15T" + pin[:2] + ":" + pin[2:] + ":00.000+0000 beam INFO [1] screen pair: started\n"
	if strings.Contains(said(log), pin) {
		t.Errorf("found in %q", said(log))
	}
	if with := strings.Replace(log, "exit 0", "PIN "+pin, 1); !strings.Contains(said(with), pin) {
		t.Errorf("not found in %q", said(with))
	}
}

func TestChecks_EverythingInPlace(t *testing.T) {
	h := newHome(t)
	h.setupSays(0, says(nil)+allSet)
	h.Screen("setup").Want(0, says(nil)+allSet, "") // its own name
	h.nothingDone()
	var st struct{ App string }
	h.sim.State(&st)
	if st.App != "netflix" {
		t.Errorf("the TV shows %q", st.App)
	}
}

func TestChecks_SunshinesLogin(t *testing.T) {
	h := newHome(t)
	h.state(false, "living")
	h.setupSays(1, says(map[line]string{login: "  ✗ sunshine login: none yet; Sunshine needs one to pair  → rimokon screen " +
		"pair offers to make one (or open https://localhost:47990 while the screen is on)\n"})+toFix)
	creds := h.Path("config", "sunshine", "mine.json") // sunshine.conf may keep it elsewhere
	h.sunshine("credentials_file = mine.json\n", desktop.Certs()[0])
	h.state(false, "living")
	h.File("config/sunshine/mine.json", `{"username": "eve", "password": "HASH"}`, 0o600)
	h.setupSays(0, says(nil)+allSet)
	h.File("config/sunshine/mine.json", "{not json", 0o600)
	h.setupSays(0, says(map[line]string{login: "  ! sunshine login: can't read " + creds + "\n"})+allSet)
}

func TestChecks_WhoIsPaired(t *testing.T) {
	h := newHome(t)
	path := h.Path("config", "sunshine", "sunshine_state.json")
	h.state(true, "Steam Deck", "phone")
	h.setupSays(0, says(map[line]string{pairedLine: "  ✓ paired: Sunshine knows Steam Deck, phone (if the TV isn't one " +
		"of them: rimokon screen pair)\n"})+allSet)
	h.state(true)
	h.setupSays(1, says(map[line]string{pairedLine: "  ✗ paired: Moonlight on the TV isn't paired with Sunshine yet  → " +
		"rimokon screen pair\n"})+toFix)
	// an older Sunshine's
	h.File("config/sunshine/sunshine_state.json", `{"username": "eve", "root": {"devices": [{"uniqueid": "0", "certs": ["a", "b"]}]}}`, 0o600)
	h.setupSays(0, says(map[line]string{pairedLine: "  ✓ paired: Sunshine knows unnamed, unnamed (if the TV isn't one of " +
		"them: rimokon screen pair)\n"})+allSet)
	for _, text := range []string{"{not json", "null", `["not", "an", "object"]`} {
		h.File("config/sunshine/sunshine_state.json", text, 0o600)
		h.setupSays(0, says(map[line]string{login: "  ! sunshine login: can't read " + path + "\n",
			pairedLine: "  ! paired: can't read " + path + "  → rimokon screen pair\n"})+allSet)
	}
}

var cantAsk = regexp.MustCompile(`  ! moonlight on the TV: couldn't ask the TV \(lgtv: .+\)  → turn the TV on, then run rimokon ` +
	`screen setup again\n`)

func TestChecks_Moonlight(t *testing.T) {
	h := newHome(t)
	h.sim.Set(to{"power": "off"})
	r := h.Beam("screen", "setup")
	if r.Code != 0 || r.Err != "" || !cantAsk.MatchString(r.Out) {
		t.Errorf("exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	var st struct{ Power string }
	h.sim.State(&st)
	if st.Power != "off" {
		t.Errorf("the TV is %q", st.Power)
	}
}

func TestChecks_AnAndroidTV(t *testing.T) {
	h := newHome(t)
	h.state(true, "droid")
	h.Home = h.With("BEAM_TV=droid")
	h.setupSays(0, says(map[line]string{tv: "  ✓ tv: droid (Android TV)\n", devmode: "", renewal: "",
		moonlight: "  ! moonlight on the TV: Rimokon can't see the TV's apps without its network debugging  → install " +
			"Moonlight Game Streaming from Google Play on the TV; to let Rimokon check (and open it straight into the " +
			"stream): rimokon -t droid tv adb setup\n",
		pairedLine: "  ✓ paired: Sunshine knows the TV as droid\n"})+"all set: rimokon -t droid screen on (or the bar's screen row) streams to the TV\n")
}

func TestChecks_ATVThatCant(t *testing.T) {
	h := newHome(t)
	only := map[line]string{devmode: "", moonlight: "", renewal: "", pairedLine: ""}
	with := func(l string) map[line]string {
		m := map[line]string{tv: l}
		for k, v := range only {
			m[k] = v
		}
		return m
	}
	box := *h
	box.Home = h.With("BEAM_TV=box")
	box.setupSays(1, says(with("  ✗ tv: box is a samsung TV; the wireless screen needs an LG or Android TV  → rimokon -t <tv> "+
		"screen setup, for another TV (see: rimokon tvs)\n"))+toFix)
	h.ConfigTOML("# none yet\n")
	h.setupSays(1, says(with("  ✗ tv: no TV set up yet  → rimokon setup\n"))+toFix)
}

func TestChecks_DeveloperMode(t *testing.T) {
	h := newHome(t)
	if err := os.Remove(h.token); err != nil {
		t.Fatal(err)
	}
	h.timer("is-enabled", "disabled\n", "", 1)
	h.setupSays(0, says(map[line]string{
		devmode: "  ! developer mode on living: no Developer Mode token saved, so Rimokon can't renew the session " +
			"automatically; when it runs out, the TV removes Moonlight  → rimokon -t living devmode fetch\n",
		renewal: "  ! renewal timer: off; it renews with the Developer Mode token, which isn't saved yet  → rimokon -t " +
			"living devmode fetch, then: systemctl --user enable --now " + timer + "\n"})+allSet)
}

func TestChecks_TheRenewalTimer(t *testing.T) {
	h := newHome(t)
	enable := "systemctl --user enable --now " + timer
	h.timer("is-enabled", "disabled\n", "", 1)
	h.setupSays(0, says(map[line]string{renewal: "  ! renewal timer: off, " + goneAfter + "  → " + enable + "\n"})+allSet)
	h.timer("is-enabled", "masked\n", "", 1)
	h.setupSays(0, says(map[line]string{renewal: "  ! renewal timer: " + timer + " is masked  → systemctl --user unmask " +
		timer + " && " + enable + "\n"})+allSet)
	h.timer("is-enabled", "not-found\n", "", 4)
	r := h.Beam("screen", "setup")
	for _, part := range []string{"  ! renewal timer: " + timer + " isn't installed, " + goneAfter + "  → mkdir -p " +
		"~/.config/systemd/user && cp ", "examples/systemd/lgtv-devmode-renew.* ~/.config/systemd/user/ && systemctl " +
		"--user daemon-reload && " + enable + "\n"} {
		if !strings.Contains(r.Out, part) {
			t.Errorf("no %q in %q", part, r.Out)
		}
	}
	h.timer("is-enabled", "enabled\n", "", 0)
	h.timer("is-active", "", "", 3)
	h.setupSays(0, says(map[line]string{renewal: "  ! renewal timer: enabled but stopped, so it renews nothing until the " +
		"next login  → systemctl --user start " + timer + "\n"})+allSet)
}

func TestMoonlightSelectedTVInstructions(t *testing.T) {
	h := homeWithMoonlight(t, false)
	h.state(true)
	for _, tc := range []struct {
		args   []string
		prefix string
	}{
		{nil, "rimokon"},
		{[]string{"-t", "living"}, "rimokon -t living"},
		{[]string{"-t", "guest"}, "rimokon -t guest"},
	} {
		h.ConfigTOML(strings.Join(h.config, "\n") + "\n[tv.guest]\nkind='lg'\nhost='" + h.sim.Host() + "'\n")
		r := h.Beam(append(tc.args, "screen", "setup")...)
		if r.Code != 1 {
			t.Fatalf("missing Moonlight: %d %q %q", r.Code, r.Out, r.Err)
		}
		for _, cmd := range []string{"devmode install moonlight", "screen pair", "screen setup again"} {
			if !strings.Contains(r.Out, tc.prefix+" "+cmd) {
				t.Errorf("missing %s %s in %q", tc.prefix, cmd, r.Out)
			}
		}
	}
}
