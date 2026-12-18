//go:build linux || darwin

// Package samsung is beam's contract on a Samsung TV: what every command prints, its exit
// code, and what the TV got. Each test has a simulated TV of its own (internal/sim/samsung).
//
// Beam ran a Python tool, samsungtv, for these once. It's gone, and what it said is kept here
// byte for byte, but for the differences docs/go-redesign.md lists.
//
// The bash beam has beam-core do the TV's part (beam-core tv), and says and does the same:
// BEAM_IMPL=python holds it to every test here. The tests that compare the two beams, or say
// what each does itself, run both whatever BEAM_IMPL is (beams, bothWays).
//
// This file is what the tests share. The commands are in commands_test.go and apps_test.go;
// beam tv <command>, what's handed back to the bash beam and beam's own commands in
// tv_test.go; pairing, setup and keeping the token secret in pairing_test.go.
package samsung

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/shared/apps"
	"github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	mac     = samsung.DefaultMAC
	tv      = samsung.DefaultName + " " + samsung.DefaultModel
	on      = "tv:      " + tv + "\npower:   on\nvolume: 15\n"
	standby = "tv:      " + tv + "\npower:   standby\n"
	woken   = "wake packet sent (needs TV setting: General > Network > Expert Settings > Power On with Mobile)\n"
	prompt  = "Accept the prompt on the TV...\n"
	noWOL   = "BEAM_TEST_NO_WOL=1" // the wake packet is made, not sent
	nowhere = "127.0.0.9"          // a loopback address nothing answers on
	video   = "dQw4w9WgXcQ"
)

// to is changes to the simulator (samsung.Sim.Set says what there is).
type to = map[string]any

// home is a home whose TV, called living, is a simulator.
type home struct {
	*contract.Home
	sim  *contract.Sim
	host string
	t    *testing.T
	bash bool // the bash beam does it all (BEAM_NO_CORE=1)
}

// newTV is a home whose only TV is a simulator of its own, on, and paired with it.
func newTV(t *testing.T) *home {
	t.Helper()
	h := newUnpaired(t)
	h.sim.Set(to{"next_token": "10203040"})
	h.Beam("tv", "pair").Want(0, prompt+"paired.\n", "")
	h.sim.Set(to{"clear": true, "next_token": ""})
	return h
}

// newUnpaired is newTV, before it's paired.
func newUnpaired(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
	h := &home{Home: contract.New(t), sim: sim, host: sim.Host(), t: t, bash: !contract.InGo()}
	h.Stub("avahi-resolve", "exit 1") // mDNS finds no TV
	h.tv(h.host)
	return h
}

// tv is the config: living, the current TV, at this address, with the simulator's MAC saved.
func (h *home) tv(host string) {
	h.t.Helper()
	h.Config("BEAM_TV=living", `BEAM_TV_living="samsung `+host+" mac="+mac+`"`)
}

// noMAC is the config before the TV's MAC was saved.
func (h *home) noMAC() {
	h.t.Helper()
	h.Config("BEAM_TV=living", `BEAM_TV_living="samsung `+h.host+`"`)
}

// speaker is the config with a speaker linked to the TV, which nobody answers at.
func (h *home) speaker() {
	h.t.Helper()
	h.Config("BEAM_TV=living", `BEAM_TV_living="samsung `+h.host+" mac="+mac+` speaker=den"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`)
}

// with is the home with these variables set too, inGo with the Go beam doing what it can,
// inBash with the bash beam doing it all, and input with this to read on stdin.
func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

func (h *home) inGo() *home {
	with := h.with("BEAM_NO_CORE=")
	with.bash = false
	return with
}

func (h *home) inBash() *home {
	with := h.with("BEAM_NO_CORE=1")
	with.bash = true
	return with
}

func (h *home) input(text string) *home {
	with := *h
	with.Home = h.Input(text)
	return &with
}

// beams are both beams, for what each must do the same.
func (h *home) beams() map[string]*home { return map[string]*home{"go": h.inGo(), "bash": h.inBash()} }

// Beam runs beam with these arguments, and fails the test unless the Go beam did it itself
// (or, inBash, the bash beam with no more of beam-core than the TV's part). Use
// h.Home.Beam for what the Go beam hands back.
func (h *home) Beam(args ...string) *contract.Result {
	h.t.Helper()
	before := len(h.coreRuns())
	r := h.Home.Beam(args...)
	ran := h.coreRuns()[before:]
	if h.bash {
		if slices.ContainsFunc(ran, func(s string) bool { return !strings.HasPrefix(s, "tv") }) {
			h.t.Errorf("beam %s, in bash: beam-core ran as %q", name(args), ran)
		}
	} else if len(ran) != 1 || !strings.HasPrefix(ran[0], "beam ") {
		h.t.Errorf("beam %s: beam-core ran as %q, want once, as beam", name(args), ran)
	}
	return r
}

// coreRuns is what beam-core has been run with (Home.CoreRuns), but the sleep timers and the
// name of the app on screen, which the bash beam's status asks beam-core for besides the TV's half.
func (h *home) coreRuns() []string {
	return slices.DeleteFunc(h.CoreRuns(), func(s string) bool {
		return s == "beam --sleep-timer status" || s == "beam --sleep-timer status --json" ||
			strings.HasPrefix(s, "beam --app-name ")
	})
}

// state is what the TV shows, and what it was sent.
func (h *home) state() (s samsung.State) {
	h.t.Helper()
	h.sim.State(&s)
	return s
}

// wantKeys checks every key the TV was sent.
func (h *home) wantKeys(keys ...string) {
	h.t.Helper()
	if got := h.state().Keys; !slices.Equal(got, keys) {
		h.t.Errorf("the TV was sent the keys %q, want %q", got, keys)
	}
}

// wantLaunches checks every app launched, and how.
func (h *home) wantLaunches(launches ...samsung.Launch) {
	h.t.Helper()
	if got := h.state().Launches; !slices.Equal(got, launches) {
		h.t.Errorf("launched %+v, want %+v", got, launches)
	}
}

// overREST is an app opened by its ID alone.
func overREST(id string) samsung.Launch { return samsung.Launch{AppID: id, Via: "rest"} }

func (h *home) wantPrompts(n int) {
	h.t.Helper()
	if got := h.state().Prompts; got != n {
		h.t.Errorf("the TV asked %d times whether to let Beam in, want %d", got, n)
	}
}

// wantUntouched checks that nothing reached the TV's remote channel or its apps.
func (h *home) wantUntouched() {
	h.t.Helper()
	s := h.state()
	if len(s.Clients)+len(s.Keys)+len(s.Launches)+len(s.AppProbes)+s.Prompts+s.AppListAsks > 0 {
		h.t.Errorf("the TV was asked something: %+v", s)
	}
}

// read is a file of the home's.
func (h *home) read(path string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(path))
	must(h.t, err)
	return string(b)
}

const config = "config/beam/config"

// token is where a TV's token is kept.
func token(tv string) string { return "config/beam/keys/" + tv + ".samsung-token" }

// tokens are the tokens there are, by file name.
func (h *home) tokens() map[string]string {
	h.t.Helper()
	files, err := os.ReadDir(h.Path("config/beam/keys"))
	must(h.t, err)
	all := map[string]string{}
	for _, f := range files {
		all[f.Name()] = h.read("config/beam/keys/" + f.Name())
	}
	return all
}

func (h *home) wantTokens(want map[string]string) {
	h.t.Helper()
	if got := h.tokens(); !reflect.DeepEqual(got, want) {
		h.t.Errorf("the tokens saved are %q, want %q", got, want)
	}
}

func (h *home) wantFile(path, want string) {
	h.t.Helper()
	if got := h.read(path); got != want {
		h.t.Errorf("%s is %q, want %q", path, got, want)
	}
}

// wantPrivate checks that only the user can read a file, or look in a folder.
func (h *home) wantPrivate(path string) {
	h.t.Helper()
	f, err := os.Stat(h.Path(path))
	must(h.t, err)
	if want := map[bool]os.FileMode{false: 0o600, true: 0o700}[f.IsDir()]; f.Mode().Perm() != want {
		h.t.Errorf("%s has mode %v, want %v", path, f.Mode().Perm(), want)
	}
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// name is a subtest's name for these arguments.
func name(args []string) string { return strings.Join(args, " ") }

// Words beam says in more than one test.

func notReachable(host string) string {
	return "samsungtv: TV at " + host + " not reachable. Is it on? Try: beam on\n"
}

// didntTake is a pattern: why is one for the reason.
func didntTake(host, why string) string {
	return `samsungtv: TV at ` + regexp.QuoteMeta(host) + ` didn't take the key press \(` + why + `\)\. Is it on and paired\?\n`
}

func doesntHave(app string) string { return "samsungtv: the TV doesn't have " + app + "\n" }

func cant(what string) string { return "beam: the living (samsung) can't " + what + "\n" }

func contains(s string) string { return "(?s).*" + regexp.QuoteMeta(s) + ".*" }

const anything = "(?s).*"

// app is an app and one of its IDs.
type app struct{ id, name string }

// listed are the simulator's apps as beam lists them, by name; known are the IDs Beam knows.
var (
	listed = []app{{"org.tizen.browser", "Internet"}, {"3201907018807", "Netflix"}, {"3201512006963", "Plex"},
		{"3201910019365", "Prime Video"}, {"111299001912", "YouTube"}}
	known = func() (known []app) {
		for _, a := range apps.Known("samsung") {
			for _, id := range a.Samsung {
				known = append(known, app{id, a.Label})
			}
		}
		return known
	}()
)

// table is a list of apps as beam app prints it.
func table(list []app) string {
	var b strings.Builder
	for _, a := range list {
		b.WriteString(a.name + strings.Repeat(" ", 28-len(a.name)) + " " + a.id + "\n")
	}
	return b.String()
}

// toolJSON is a list of apps as beam tv apps --json prints it.
func toolJSON(isListed bool, list []app) string {
	var items []string
	for _, a := range list {
		items = append(items, `{"id": "`+a.id+`", "name": "`+a.name+`"}`)
	}
	says, _ := json.Marshal(isListed)
	return `{"listed": ` + string(says) + `, "apps": [` + strings.Join(items, ", ") + "]}\n"
}
