package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/kindtable"
	"github.com/eyadsibai/rimokon/core/internal/mpris"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/web"
)

// What each kind of TV gets from every command that says something before it asks the TV:
// recorded in testdata/kinds, so that moving a fact about a kind to its driver (#848) shows when
// it changes an answer. RIMOKON_GOLDEN=write records them again.
//
// Kinds with the same answer share a line. "unknown" is a kind that nobody registered. The
// registered but invented one has a file of its own: what a new driver gets for free.

var recordedKinds = []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec", "unknown"}

// invented is a TV of a kind that only this test knows, which doesn't answer.
type invented struct{ device.Config }

func (d invented) Info() device.Info {
	return device.Info{Kind: d.Kind, Name: d.Name, Host: d.Host}
}

func (invented) Connect(context.Context, device.PairMode) (device.Session, error) {
	return nil, device.Errorf(device.ErrUnreachable, "the invented TV doesn't answer")
}

// explained are the commands that explain is asked about: every one that a TV may do or refuse.
var explained = [][]string{
	{"status"}, {"status", "--json"}, {"on"}, {"off"}, {"vol"}, {"vol", "20"}, {"mute"}, {"unmute"}, {"apps"}, {"apps", "--all"},
	{"app", "netflix"}, {"close", "netflix"}, {"input", "1"}, {"key", "UP"}, {"notify", "hello"}, {"alert", "hello"},
	{"open", "https://example.invalid/"}, {"type", "hello"}, {"gridtype", "hello"}, {"shot"}, {"peek"}, {"play"}, {"pause"},
	{"stop"}, {"ff"}, {"rew"}, {"seek", "10"}, {"pair"}, {"pipe"}, {"remote"}, {"cast", "a.mp4"}, {"screen", "on"}, {"firewall"},
	{"devmode", "status"}, {"devmode", "renew"}, {"wait-tv"}, {"test-screen"}, {"youtube", "https://youtu.be/abcdefghijk"},
	{"youtube", "search", "cats"}, {"youtube", "search", "--on-tv", "cats"}, {"sonos", "volume"},
	{"tv"}, {"tv", "help"}, {"tv", "find"}, {"tv", "host"}, {"tv", "status"}, {"tv", "on"}, {"tv", "off"}, {"tv", "vol", "20"},
	{"tv", "mute"}, {"tv", "apps"}, {"tv", "app", "netflix"}, {"tv", "launch", "netflix"}, {"tv", "foreground"},
	{"tv", "close", "netflix"}, {"tv", "input", "1"}, {"tv", "hdmi", "1"}, {"tv", "key", "UP"}, {"tv", "notify", "hello"},
	{"tv", "open", "https://example.invalid/"}, {"tv", "type", "hello"}, {"tv", "gridtype", "hello"}, {"tv", "shot"},
	{"tv", "peek"}, {"tv", "playing"}, {"tv", "play"}, {"tv", "pause"}, {"tv", "stop"}, {"tv", "next"}, {"tv", "prev"},
	{"tv", "seek", "10"}, {"tv", "pair"}, {"tv", "pipe"}, {"tv", "remote"}, {"tv", "cast", "a.mp4"}, {"tv", "screen", "off"},
	{"tv", "adb", "status"}, {"tv", "moonlight"}, {"tv", "youtube", "https://youtu.be/abcdefghijk"}, {"tv", "ytsearch", "cats"},
	{"tv", "dance"},
}

// said are the commands that are run: they answer, or refuse, without the TV. A kind that would
// go on to ask its TV, or to start something, is left out by name.
var said = []struct {
	words []string
	but   []string
}{
	{words: []string{"apps", "--json"}}, // (askKind has saved an LG's or a Samsung's list)
	{words: []string{"tv", "cast", "a.mp4"}, but: []string{"lg", "samsung", "androidtv", "cec"}}, // for these the caster takes the process over
	{words: []string{"cast", "a.mp4"}},
	{words: []string{"test-screen"}, but: []string{"lg", "samsung", "androidtv", "chromecast", "dlna"}},
	{words: []string{"firewall"}},
	{words: []string{"notify", "hello"}, but: []string{"lg"}},
	{words: []string{"alert", "hello"}, but: []string{"lg"}},
	{words: []string{"youtube", "search", "--on-tv", "cats"}, but: []string{"lg"}},
	{words: []string{"devmode", "status"}, but: []string{"lg"}},
	{words: []string{"screen", "pair"}, but: []string{"lg", "androidtv"}},
	{words: []string{"test-screen", "--panel-care"}, but: []string{"lg"}},
	{words: []string{"tv", "off", "--in", "1h"}, but: []string{"lg", "samsung", "androidtv", "cec"}},
	{words: []string{"tv", "find"}, but: []string{"lg", "samsung", "androidtv", "roku", "cec"}},
	{words: []string{"tv", "dance"}},
	{words: []string{"tv", "notify", "hello"}, but: []string{"lg"}},
}

func TestWhatEachKindGets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("recorded on Linux, where the firewall and the wireless screen are")
	}
	checkKinds(t, "known.txt", recordedKinds, func(k string) string {
		if k == "unknown" {
			return "toaster"
		}
		return k
	})
}

// What a new driver gets before anything else knows of its kind. Unlike the others' answers,
// these are meant to change with #848.
func TestWhatAnInventedKindGets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("recorded on Linux, where the firewall and the wireless screen are")
	}
	kind := screenTestDriver("invented", func(c device.Config) device.Driver { return invented{c} })
	checkKinds(t, "invented.txt", []string{"invented"}, func(string) string { return kind })
}

// checkKinds holds what the kinds get against the file. named is a kind as the settings have it.
func checkKinds(t *testing.T, file string, kinds []string, named func(string) string) {
	t.Helper()
	table := kindtable.New(kinds...)
	for _, kind := range kinds {
		askKind(t, kind, named(kind), func(asked, said string) { table.Add(kind, named(kind), asked, said) })
	}
	table.Hold(t, filepath.Join("testdata", "kinds", file))
}

// askKind asks for all that one kind of TV gets, and gives each answer to answer.
func askKind(t *testing.T, kind, named string, answer func(what, said string)) {
	t.Helper()
	const link = "http://127.0.0.1/a.mp4"
	config := func(fields string) string {
		return "default = 'box'\n[tv.box]\nkind = '" + named + "'\nhost = '127.0.0.9'\n" + fields
	}
	setupBox(t, config(""))
	fakeUFW(t)
	appsCache{name: "box", kind: named, host: "127.0.0.9"}.write([]apps.Listed{{ID: "org.example.netflix", Name: "Netflix"}})
	run := func(words ...string) string {
		code, out, errs, _ := runBeam(t, words...)
		return strings.ReplaceAll(fmt.Sprintf("exit %d\n%s%s", code, out, errs), os.Getenv("HOME"), "<home>")
	}
	for _, words := range explained {
		answer("explain "+strings.Join(words, " "), planned(t, append([]string{"explain", "--json"}, words...)...))
	}
	answer("cast --plan", planned(t, "cast", "--plan", "--json", link))
	answer("cast --plan --all", planned(t, "cast", "--plan", "--json", "--all", link))
	for _, c := range said {
		if !slices.Contains(c.but, kind) {
			answer(strings.Join(c.words, " "), run(c.words...))
		}
	}

	// once the wireless screen has been on, the firewall is asked for its ports too
	conf := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sunshine", "tv-screen.conf")
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	answer("firewall, with a wireless screen", run("firewall"))
	tv := parseTVConfig(t)
	answer("another firewall than ufw, what it has to let in", letIn(tv))

	answer("screen pair, whether it can", (&beam{}).cantPair(tv))

	// setup, as it lists a TV that the search found
	var out strings.Builder
	b := &beam{stdout: &out, stderr: &out}
	b.showTVs([]discover.Device{{IP: "127.0.0.9", Kind: named, Name: "Den"}, {IP: "127.0.0.9", Kind: named, Name: "Den", Cast: "id"}}, []string{"", "box"})
	answer("setup's list", out.String())
	out.Reset()
	if err := b.offerFirewall(t.Context(), []string{"box"}); err != nil {
		t.Fatal(err)
	}
	answer("setup, about the firewall", out.String())

	// setup, once a TV is picked. The context has ended, so no TV is asked: only its own words are left
	over, cancel := context.WithCancel(t.Context())
	cancel()
	for _, key := range []string{"none", "saved"} {
		if key == "saved" {
			for _, path := range []string{pair.Path("lg", "box", "client-key"), pair.Path("samsung", "box", "token")} {
				if err := pair.Save(path, "key"); err != nil {
					t.Fatal(err)
				}
			}
		}
		out.Reset()
		if err := b.pairNew(over, discover.Device{IP: "127.0.0.9", Kind: named, Name: "Den"}, "box"); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintln(&out, err)
		}
		answer("setup, about pairing, key: "+key, out.String())
	}

	// with an address nowhere, and with a cast field
	for _, c := range [][2]string{{"no address", "default = 'box'\n[tv.box]\nkind = '" + named + "'\n"}, {"a cast field", config("cast = 'yes'\n")}} {
		what, text := c[0], c[1]
		setupBox(t, text)
		fakeUFW(t)
		answer("with "+what+": explain vol 20", planned(t, "explain", "--json", "vol", "20"))
		answer("with "+what+": cast --plan", planned(t, "cast", "--plan", "--json", link))
		answer("with "+what+": cast --plan --all", planned(t, "cast", "--plan", "--json", "--all", link))
		answer("with "+what+": somewhere to ask for it", fmt.Sprint(b.hasAddress("box")))
		if what == "no address" && kind != "lg" { // an LG TV is looked for
			answer("with "+what+": firewall", run("firewall"))
		}
		if what == "no address" && (kind == "chromecast" || kind == "dlna") {
			answer("with "+what+": tv cast a.mp4", run("tv", "cast", "a.mp4"))
		}
	}
	schedules(t, named, answer)
}

// fakeUFW is a firewall that's on, with no rules yet, and a sudo that only says what it's asked.
// The caster only says what it's given, and fails: where it takes this process over, the tests
// after it wouldn't run, and that mustn't look like a pass.
func fakeUFW(t *testing.T) {
	t.Helper()
	rules := t.TempDir()
	if err := os.WriteFile(filepath.Join(rules, "user.rules"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	was := ufwDir
	ufwDir = rules
	t.Cleanup(func() { ufwDir = was })
	for name, script := range map[string]string{"ufw": "exit 1", "systemctl": `[ "$*" = "is-active -q ufw" ]`, "sudo": ":",
		"cast": `echo "the caster is run: $*"; exit 3`} {
		if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// planned is what explain or cast --plan says, one thing a line.
func planned(t *testing.T, words ...string) string {
	t.Helper()
	code, out, errs, _ := runBeam(t, words...)
	var p planning.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("%q: exit %d, %q %q", words, code, out, errs)
	}
	text := fmt.Sprintf("exit %d, %s %s", code, p.Command, p.Verb)
	if p.Complete {
		text += ", complete"
	}
	for _, target := range p.Targets {
		text += "\n" + strings.Join(slices.DeleteFunc([]string{target.Role, target.Name, target.SelectedName, target.Kind, target.Selection,
			target.AddressSource, target.Capability, target.Mode, target.Reason}, func(s string) bool { return s == "" }), ", ")
	}
	return strings.TrimRight(strings.Join(append(append([]string{text}, p.Notes...), p.Error), "\n"), "\n")
}

// parseTVConfig is the one TV in the settings, box.
func parseTVConfig(t *testing.T) *config.Dict {
	t.Helper()
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, all := config.TVs(s)
	all["box"].Set("name", "box")
	return all["box"]
}

// A status that fails says why, once, whatever the kind.
func TestTVStatusOfEachKindThatDoesntAnswer(t *testing.T) {
	for _, kind := range recordedKinds {
		var errs strings.Builder
		c := &command{beam: &beam{stdout: io.Discard, stderr: &errs}, drv: invented{device.Config{Kind: kind}}, tv: "box", kind: kind}
		if code := c.tvStatusOnly(t.Context()); code != 1 {
			t.Errorf("%s: exit %d", kind, code)
		}
		if got := strings.Count(errs.String(), "the invented TV doesn't answer"); got != 1 {
			t.Errorf("%s: said %d times: %q", kind, got, errs.String())
		}
	}
}

// schedules are the actions that box may be given at a time: what's taken, and whether a TV that's
// got another MAC address by then would be noticed.
func schedules(t *testing.T, named string, answer func(what, said string)) {
	t.Helper()
	take := func(host string, words ...string) string {
		setupBox(t, "[tv.box]\nkind = '"+named+"'\nhost = '"+host+"'\nmac = '02:00:00:00:00:01'\n")
		s, err := config.Settings()
		if err != nil {
			t.Fatal(err)
		}
		a, err := bindScheduleAction(s, schedule.Selection{Type: "tv", Name: "box"}, words)
		if err != nil {
			return err.Error()
		}
		return fmt.Sprintf("%s %d %q, its MAC address counts: %v", a.Command, a.Level, a.App, a.Target.MACRevision != "")
	}
	for _, words := range [][]string{{"on"}, {"off"}, {"mute"}, {"play"}, {"vol", "20"}, {"wait-tv"}, {"app", "netflix"}, {"message", "hello"}} {
		answer("schedule: "+strings.Join(words, " "), take("127.0.0.9", words...))
	}
	answer("schedule, host = 'auto': mute", take("auto", "mute")) // an adapter to be found, or a TV of that name
}

// How test-screen shows its patterns: over Google Cast or DLNA, and whether to an LG's own player.
func TestScreenCheckOfEachKind(t *testing.T) {
	was := screenCheck
	defer func() { screenCheck = was }()
	for _, c := range []struct{ kind, plain, field string }{ // field: with cast = 'yes'
		{"lg", "dlna, an LG", "dlna, an LG"}, {"samsung", "dlna", "dlna"}, {"androidtv", "dlna", "cast"},
		{"chromecast", "cast", "cast"}, {"dlna", "dlna", "dlna"}, {"cec", "", ""}, {"toaster", "", ""},
	} {
		for field, want := range map[string]string{"no": c.plain, "yes": c.field} {
			setupBox(t, "default = 'box'\n[tv.box]\nkind = '"+c.kind+"'\nhost = '127.0.0.9'\ncast = '"+field+"'\n")
			t.Setenv("CAST_HOST", "127.0.0.8") // so no TV is looked for
			got := ""
			screenCheck = func(_ context.Context, _ string, useCast, lg bool, _ io.Reader, _ io.Writer, _ func(context.Context) caster.ScreenForeground) error {
				got = "dlna"
				if useCast {
					got = "cast"
				}
				if lg {
					got += ", an LG"
				}
				return nil
			}
			if runBeam(t, "test-screen"); got != want {
				t.Errorf("%s, cast = %s: %q, want %q", c.kind, field, got, want)
			}
		}
	}
}

// listing is a TV that's asked to open an app, and lists none.
type listing struct {
	device.Session
	opened string
}

func (l *listing) Launch(_ context.Context, a device.App, _ device.Params) error {
	l.opened = a.ID
	return nil
}
func (*listing) Apps(context.Context) ([]device.App, error) { return nil, nil }

// A scheduled app has to be on the TV's list, but on an Android TV, which is told its ID.
func TestScheduledAppOfEachKind(t *testing.T) {
	for _, kind := range recordedKinds {
		tv := &listing{}
		err := scheduledApp(t.Context(), tv, kind, "Netflix")
		if want := map[string]string{"androidtv": "com.netflix.ninja"}[kind]; tv.opened != want || (err == nil) != (want != "") {
			t.Errorf("%s: opened %q (%v), want %q", kind, tv.opened, err, want)
		}
	}
}

// What the media player and beam web's page are told of each kind: the player shows what a TV with a
// remote plays itself, and asks it, but not over HDMI-CEC, whose adapter that would keep busy.
func TestWhatThePlayerAndThePageHearOfEachKind(t *testing.T) {
	previous := runMpris
	t.Cleanup(func() { runMpris = previous })
	var player mpris.Options
	runMpris = func(_ []string, o mpris.Options) int { player = o; return 0 }
	for _, c := range []struct {
		kind          string
		remote, asked bool
		page          web.Kind
	}{
		{"lg", true, true, web.Kind{Pipe: true, Apps: true, YouTube: true, Cast: true}},
		{"samsung", true, true, web.Kind{Apps: true, YouTube: true, Cast: true}},
		{"androidtv", true, true, web.Kind{Pipe: true, Apps: true, YouTube: true, Cast: true}},
		{"chromecast", false, false, web.Kind{YouTube: true, Cast: true}},
		{"dlna", false, false, web.Kind{Cast: true}},
		{"cec", true, false, web.Kind{Pipe: true}},
		{"", true, true, web.Kind{Pipe: true, Apps: true, YouTube: true, Cast: true}}, // an LG, when nothing says it
		{"toaster", false, false, web.Kind{Cast: true}},                               // a kind that nobody knows
	} {
		config := ""
		if c.kind != "" {
			config = "default = 'box'\n[tv.box]\nkind = '" + c.kind + "'\nhost = '127.0.0.9'\n"
		}
		setupBox(t, config)
		if runtime.GOOS == "linux" {
			b := &beam{stdout: io.Discard, stderr: io.Discard}
			if code := b.mpris(nil); code != 0 || player.Remote != c.remote || player.Asked != c.asked {
				t.Errorf("%q: the player is told %+v (exit %d), want a remote %t, asked %t", c.kind, player, code, c.remote, c.asked)
			}
		}
		if got := webKind(c.kind); got != c.page {
			t.Errorf("%q: the page is told %+v, want %+v", c.kind, got, c.page)
		}
	}
}
