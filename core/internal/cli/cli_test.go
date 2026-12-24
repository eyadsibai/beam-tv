package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

// sandbox gives the test a scratch home, and none of the user's TV settings, so nothing
// here can read the real config or reach a real TV.
func sandbox(t *testing.T, config string) string {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"XDG_DATA_HOME": filepath.Join(home, "share"), "XDG_CACHE_HOME": filepath.Join(home, "cache"),
		"BEAM_TV": "", "LGTV_HOST": "", "SAMSUNGTV_HOST": "", "ANDROIDTV_HOST": "", "CAST_HOST": "", "BEAM_SPEAKER": "", "BEAM_SONOS": "",
		"BEAM_NO_DISCOVERY": "1"} {
		t.Setenv(k, v)
	}
	dir := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(filepath.Join(dir, "scenes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestOptions(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_TV", "env")
	t.Setenv("BEAM_SONOS", "son")
	for _, c := range []struct {
		args        []string
		rest        []string
		tv, speaker string
		ok          bool
	}{
		{[]string{"vol"}, []string{"vol"}, "env", "son", true},
		{[]string{"-t", "a", "--tv", "b", "vol", "-t", "x"}, []string{"vol", "-t", "x"}, "b", "son", true},
		{[]string{"--tv=c", "-s", "d", "mute"}, []string{"mute"}, "c", "d", true},
		{[]string{"--speaker=e", "--sonos", "f"}, []string{}, "env", "f", true},
		{[]string{"--sonos=g", "on"}, []string{"on"}, "env", "g", true},
		{[]string{"-t"}, nil, "env", "son", false},
		{[]string{"on", "-s"}, []string{"on", "-s"}, "env", "son", true},
	} {
		b := &beam{}
		rest, ok := b.options(c.args)
		if ok != c.ok || ok && !slices.Equal(rest, c.rest) || ok && (b.wantTV != c.tv || b.wantSp != c.speaker) {
			t.Errorf("options(%q) = %q %v, tv %q speaker %q", c.args, rest, ok, b.wantTV, b.wantSp)
		}
	}
	t.Setenv("BEAM_SONOS", "")
	t.Setenv("BEAM_SPEAKER", "spk")
	if b := (&beam{}); func() bool { b.options(nil); return b.wantSp != "spk" }() {
		t.Error("BEAM_SPEAKER isn't read")
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		words []string
		op    op
		rest  []string
	}{
		{nil, opNone, nil},
		{[]string{"status"}, opStatus, []string{}},
		{[]string{"status", "--json"}, opStatusJSON, []string{"--json"}},
		{[]string{"on"}, opOn, []string{}},
		{[]string{"tv", "on"}, opOn, []string{}},
		{[]string{"off"}, opOff, []string{}},
		{[]string{"tv", "off"}, opOff, []string{}},
		{[]string{"off", "--in", "45m"}, opNone, nil},
		{[]string{"tv", "off", "--in=1h"}, opNone, nil},
		{[]string{"off", "--cancel"}, opNone, nil},
		{[]string{"vol", "up"}, opVol, []string{"up"}},
		{[]string{"volume"}, opVol, []string{}},
		{[]string{"mute"}, opMute, []string{}},
		{[]string{"unmute"}, opUnmute, []string{}},
		{[]string{"pipe"}, opPipe, []string{}},
		{[]string{"remote"}, opRemote, []string{}},
		{[]string{"tv", "pipe"}, opPipe, []string{}}, // the bar's: the TV's own, whatever speaker is linked
		{[]string{"tv", "remote"}, opRemote, []string{}},
		{[]string{"tv"}, opTVHelp, nil},
		{[]string{"tv", "--help"}, opTVHelp, nil},
		{[]string{"tv", "vol"}, opVol, []string{}},
		{[]string{"tv", "volume", "5"}, opVol, []string{"5"}},
		{[]string{"tv", "status"}, opTVStatus, []string{}},
		{[]string{"tv", "status", "--json"}, opTVStatus, []string{"--json"}},
		{[]string{"tv", "screen", "off"}, opTVScreen, []string{"off"}},
		{[]string{"tv", "host"}, opTVHost, []string{}},
		{[]string{"tv", "foreground"}, opTVForeground, []string{}},
		{[]string{"tv", "apps", "--json"}, opTVApps, []string{"--json"}},
		{[]string{"tv", "hdmi", "2"}, opInput, []string{"2"}},
		{[]string{"tv", "cast", "x.mp4"}, opTVCast, []string{"x.mp4"}},
		{[]string{"tv", "frob"}, opTVUnknown, []string{"frob"}},
		{[]string{"app"}, opApp, []string{}},
		{[]string{"app", "netflix", "--params", "{}"}, opApp, []string{"netflix", "--params", "{}"}},
		{[]string{"close", "--home", "plex"}, opClose, []string{"--home", "plex"}},
		{[]string{"input", "2"}, opInput, []string{"2"}},
		{[]string{"key", "up", "down"}, opKey, []string{"up", "down"}},
		{[]string{"notify", "hi"}, opNotify, []string{"hi"}},
		{[]string{"tv", "app", "netflix"}, opApp, []string{"netflix"}},
		{[]string{"tv", "input"}, opInput, []string{}},
		{[]string{"apps"}, opNone, nil}, // the favourites (an own command: favourites.go), not the TV's list
		{[]string{"apps", "--json"}, opNone, nil},
		{[]string{"apps", "--refresh"}, opNone, nil},
		{[]string{"apps", "--all"}, opAppsAll, []string{"--all"}},
		{[]string{"apps", "--json", "--all"}, opAppsAll, []string{"--json", "--all"}},
		{[]string{"apps", "--all", "--refresh"}, opNone, nil}, // the bash beam says it's wrong
		{[]string{"cast", "x"}, opNone, nil},
		{[]string{"open", "https://example.com"}, opOpen, []string{"https://example.com"}},
		{[]string{"type", "--enter", "hi"}, opType, []string{"--enter", "hi"}},
		{[]string{"gridtype", "--replace", "dune"}, opGridType, []string{"--replace", "dune"}},
		{[]string{"shot", "-"}, opShot, []string{"-"}},
		{[]string{"peek", "2"}, opPeek, []string{"2"}},
		{[]string{"play"}, opMedia, []string{"play"}},
		{[]string{"ff", "x"}, opMedia, []string{"ff", "x"}},
		{[]string{"rew"}, opMedia, []string{"rew"}},
		{[]string{"pair"}, opPair, []string{}},
		{[]string{"devmode", "renew", "--quiet"}, opDevmode, []string{"renew", "--quiet"}},
		{[]string{"tv", "play"}, opMedia, []string{"play"}},
		{[]string{"tv", "shot"}, opShot, []string{}},
		{[]string{"tv", "devmode"}, opTVDevmode, []string{}},
		{[]string{"youtube", "x"}, opYoutube, []string{"x"}},
		{[]string{"youtube", "--stdin"}, opYoutube, []string{"--stdin"}},
		{[]string{"youtube", "search", "--on-tv", "rain"}, opYoutubeSearch, []string{"--on-tv", "rain"}},
		{[]string{"youtube", "search"}, opYoutubeSearch, []string{}},
		{[]string{"tv", "youtube", "x"}, opYoutube, []string{"x"}},
		{[]string{"tv", "yt", "x"}, opYoutube, []string{"x"}},
		{[]string{"tv", "ytsearch", "x"}, opTVYtsearch, []string{"x"}},
		{[]string{"ytsearch", "x"}, opNone, nil},
		{[]string{"next"}, opNone, nil},
		{[]string{"sonos"}, opSonos, []string{}},
		{[]string{"sonos", "mute", "on"}, opSonos, []string{"mute", "on"}},
		{[]string{"tv", "sonos"}, opTVUnknown, []string{"sonos"}},
	} {
		o, rest := parse(c.words)
		if tvForm(c.words) && !tvOnOff(c.words) { // an LG TV's beam tv <command>: lgtv's
			if o != opNone {
				t.Errorf("parse(%q) = %v, want none: the TV's tool's", c.words, o)
			}
			o, rest = parseTool("lg", c.words[1:])
		}
		if o != c.op || o != opNone && !slices.Equal(rest, c.rest) {
			t.Errorf("parse(%q) = %v %q, want %v %q", c.words, o, rest, c.op, c.rest)
		}
	}
}

func TestVolumeLevel(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "7": 7, "007": 7, "100": 100, "150": 100, "99999999999999999999": 100,
		"٣": 3, "١٢": 12} {
		if got, ok := volumeLevel(in); !ok || got != want {
			t.Errorf("volumeLevel(%q) = %d %v, want %d", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "-5", "1.5", "loud", "+", " 5"} {
		if _, ok := volumeLevel(in); ok {
			t.Errorf("volumeLevel(%q) is a level", in)
		}
	}
}

// Each formerly delegated command is resolved directly by the standalone dispatcher.
func TestStandaloneDispatch(t *testing.T) {
	setupBox(t, "[tv.sam]\nkind = 'samsung'\nhost = '127.0.0.5'\n[tv.kit]\nkind = 'chromecast'\nhost = '127.0.0.4'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.3'\n")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cast"), []byte("#!/bin/sh\nprintf '%s|%s|%s\\n' \"$BEAM_TV\" \"$1\" \"${2:-}\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, tc := range []struct {
		args      []string
		code      int
		out, errs string
	}{
		{[]string{"-t"}, 2, "", "rimokon: -t needs a TV name\n"},
		{[]string{"--sonos"}, 2, "", "rimokon: --sonos needs a speaker name\n"},
		{[]string{"-t", "sam", "tv", "find"}, 0, "nothing found (see: rimokon setup --help)\n", "searching the network...\n"},
		{[]string{"-t", "kit", "tv", "cast", "pause"}, 0, "kit|pause|\n", ""},
		{[]string{"-t", "box", "tv", "cast", "movie.mp4"}, 0, "box|play|movie.mp4\n", ""},
		{[]string{"-t", "kit", "tv", "cast"}, 1, "", "rimokon: usage: rimokon cast <file|dir|url>... | --library <id>...  or  rimokon cast pause|next|status|...  (rimokon cast --help)\n"},
	} {
		code, out, errs, _ := runBeam(t, tc.args...)
		if code != tc.code || out != tc.out || errs != tc.errs {
			t.Errorf("%q: exit %d, %q %q", tc.args, code, out, errs)
		}
	}
}

// Both spellings of discovery must see the validated settings before searching.
func TestDiscoverSettingsGuard(t *testing.T) {
	setupBox(t, "default = 'sam'\n[tv.sam]\nkind = 'samsung'\nhost = '127.0.0.5'\n[discovery]\ndisabled = true\n")
	// No network is used: setupBox replaces the search, and this stand-in only
	// observes its environment. Model a caller relying on the saved guard.
	t.Setenv("BEAM_NO_DISCOVERY", "")
	for _, args := range [][]string{{"discover"}, {"tv", "find"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			called := false
			findDevices = func(context.Context, string, io.Writer) ([]discover.Device, bool, error) {
				called = true
				if got := os.Getenv("BEAM_NO_DISCOVERY"); got != "1" {
					t.Errorf("search saw BEAM_NO_DISCOVERY=%q, want saved value 1", got)
				}
				return nil, false, nil
			}
			code, out, errs, _ := runBeam(t, args...)
			if !called || code != 0 || out != "nothing found (see: rimokon setup --help)\n" ||
				errs != "searching the network...\n" {
				t.Errorf("search called %v; exit %d, stdout %q, stderr %q", called, code, out, errs)
			}
		})
	}
}

func TestBeamPathSurvivesAnUpgrade(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old-beam")
	stable := filepath.Join(dir, "beam")
	for _, path := range []string{old, stable} {
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b := &beam{executable: old, startedAs: stable}
	if got := b.beamNow(); got != old {
		t.Fatalf("executable before upgrade = %q", got)
	}
	if got := b.launcher(); got != stable {
		t.Errorf("timer should use the stable path before the upgrade, got %q", got)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if got := b.beamNow(); got != stable {
		t.Errorf("executable after upgrade = %q", got)
	}
	if got := b.launcher(); got != stable {
		t.Errorf("timer executable = %q", got)
	}
}

// beam tv uses the selected TV's command set and voice.
func TestTVCommandByKind(t *testing.T) {
	sandbox(t, "default = 'sam'\n[tv.sam]\nkind = 'samsung'\nhost = '127.0.0.5'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.4'\n[tv.lounge]\nkind = 'androidtv'\nhost = '127.0.0.9'\n[tv.kit]\nkind = 'chromecast'\nhost = '127.0.0.3'\n[tv.nowhere]\nkind = 'chromecast'\n")
	t.Setenv("CAST_HOST", "")
	cant := func(verb string) string {
		return "rimokon: kit is a Google Cast device (kind chromecast): rimokon cast, vol, mute, and rimokon tv play, pause, " +
			"stop, youtube work; '" + verb + "' doesn't\n"
	}
	for _, c := range []struct {
		tv   string
		args []string
		code int
		out  string
		err  string
	}{
		{"sam", []string{"host"}, 0, "127.0.0.5\n", ""},
		{"", []string{"host"}, 0, "127.0.0.5\n", ""},
		{"sam", []string{"foreground"}, 1, "", "samsungtv: unknown command 'foreground'; see: rimokon tv --help\n"},
		{"sam", []string{"cast"}, 1, "", "samsungtv: usage: rimokon tv cast <file|dir|url>...   (see: cast --help)\n"},
		{"sam", nil, 0, samsungHelp, ""},
		{"living", []string{"host"}, 0, "127.0.0.8\n", ""},
		{"living", nil, 0, tvHelpText, ""},
		{"living", []string{"frob"}, 1, "", "lgtv: unknown command 'frob'; see: rimokon tv --help\n"},
		{"box", []string{"--help"}, 0, dlnaHelp, ""},
		{"lounge", []string{"host"}, 0, "127.0.0.9\n", ""},
		{"lounge", nil, 0, androidtvHelp + "\n", ""},
		{"lounge", []string{"notify", "hi"}, 2, "", "rimokon: the lounge (androidtv) can't show a message\n"},
		{"lounge", []string{"frob"}, 1, "", "androidtv: unknown command 'frob'; see: rimokon tv --help\n"},
		{"kit", []string{"host"}, 0, "127.0.0.3\n", ""},
		{"kit", nil, 1, "", cant("")},
		{"kit", []string{"--help"}, 0, chromecastHelp, ""},
		{"kit", []string{"off"}, 1, "", cant("off")},
		{"kit", []string{"apps", "--json"}, 1, "", cant("apps")},
		{"kit", []string{"devmode"}, 1, "", cant("devmode")},
		{"kit", []string{"frob"}, 1, "", cant("frob")},
		{"kit", []string{"youtube"}, 1, "", "rimokon: usage: rimokon tv youtube <url|id>\n"},
		{"nowhere", []string{"host"}, 1, "", "rimokon: set the TV's host in " + config.ConfigFile() + " (or run: rimokon setup)\n"},
	} {
		t.Setenv("BEAM_TV", c.tv)
		code, out, errs, _ := runBeam(t, append([]string{"tv"}, c.args...)...)
		if code != c.code || out != c.out || errs != c.err {
			t.Errorf("%s %q: exit %d, %q %q", c.tv, c.args, code, out, errs)
		}
	}
}

// With no TV set up, the TV's command set is LG's.
func TestTVCommandWithNoTV(t *testing.T) {
	sandbox(t, "")
	code, out, errs, _ := runBeam(t, "tv", "frob")
	if code != 1 || out != "" || errs != "lgtv: unknown command 'frob'; see: rimokon tv --help\n" {
		t.Errorf("exit %d, %q %q", code, out, errs)
	}
	if code, out, errs, _ = runBeam(t, "tv", "--help"); code != 0 || out != tvHelpText || errs != "" {
		t.Errorf("help: exit %d, %q %q", code, out, errs)
	}
}

func TestJQ(t *testing.T) {
	o := py.NewObject().Set("a", "x\u0001\u007f\"\\\n\té/").Set("b", []any{}).Set("c", py.NewObject()).
		Set("d", []any{py.Number("12"), true, nil}).Set("e", py.NewObject().Set("f", false))
	want := "{\n  \"a\": \"x\\u0001\\u007f\\\"\\\\\\n\\té/\",\n  \"b\": [],\n  \"c\": {},\n  \"d\": [\n    12,\n    true,\n" +
		"    null\n  ],\n  \"e\": {\n    \"f\": false\n  }\n}\n"
	if got := jqDump(o); got != want {
		t.Errorf("jqDump = %q, want %q", got, want)
	}
}

func TestStatusHelpers(t *testing.T) {
	for in, want := range map[string]bool{"Active": false, "Active Standby": true, "Screen Off": false,
		"screen off": false, "SUSPEND": true, "off": true, "Power Off": true, "offline": false, "": false} {
		if got := !powerOn(in); got != want {
			t.Errorf("%q is off: %v", in, got)
		}
	}
	for in, want := range map[string]any{"12": py.Number("12"), "007": py.Number("7"), "0": py.Number("0"),
		"?": nil, "": nil, "1.5": nil} {
		if got := num(in); got != want {
			t.Errorf("num(%q) = %v, want %v", in, got, want)
		}
	}
}

// A command gets its line in the log, preserving the existing component and redaction.
func TestMainLogsTheCommand(t *testing.T) {
	home := sandbox(t, "[tv.living]\nmac = 'aa:bb:cc:dd:ee:ff'\nkind = 'lg'\nhost = '127.0.0.1'\n")
	log := filepath.Join(home, "state", "rimokon", "beam.log")
	stderr := os.Stderr
	devnull, _ := os.Open(os.DevNull)
	os.Stderr = devnull
	code := Main([]string{"vol", "https://x.test/?token=SECRET"})
	os.Stderr = stderr
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	line := string(b)
	if !regexp.MustCompile(`^\S+ beam-core (INFO|ERROR) \[\d+\] vol: exit `+regexp.QuoteMeta(strconv.Itoa(code))+` in \d+\.\d\ds`).MatchString(line) ||
		strings.Contains(line, "SECRET") || strings.Count(line, "\n") != 1 {
		t.Errorf("log: %q", line)
	}
}

// A missing caster logs only the command's words, never its arguments.
func TestBrokenInstallLogsTheVerbOnly(t *testing.T) {
	home := sandbox(t, "")
	t.Setenv("PATH", t.TempDir())
	stderr := os.Stderr
	devnull, _ := os.Open(os.DevNull)
	os.Stderr = devnull
	code := Main([]string{"cast", "/home/me/secret film.mkv"})
	os.Stderr = stderr
	b, _ := os.ReadFile(filepath.Join(home, "state", "rimokon", "beam.log"))
	if code != 127 || strings.Contains(string(b), "secret") || !strings.Contains(string(b), "] cast: exit 127") {
		t.Errorf("exit %d, log %q", code, b)
	}
}

// takeSignals makes SIGINT and SIGHUP count in this test, though the tests' run may have them
// ignored (a script's background has the first, nohup the second), which beam would respect.
// They come on the channel it returns too.
func takeSignals(t *testing.T) <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(ch) })
	return ch
}

// A signal caught before last is called counts, read by then or not; with none, the context
// goes on until stop.
func TestTheLastSignalCounts(t *testing.T) {
	for range 200 {
		ctx, c := untilSignal(context.Background())
		c.ch <- os.Interrupt
		c.last()
		var g gotSignal
		if !errors.As(context.Cause(ctx), &g) || g.sig != syscall.SIGINT {
			t.Fatalf("caught, then dropped: %v", context.Cause(ctx))
		}
		c.stop()
	}
	ctx, c := untilSignal(context.Background(), os.Interrupt)
	c.last()
	c.last()
	if ctx.Err() != nil {
		t.Error("ended with no signal")
	}
	c.stop()
	if ctx.Err() == nil {
		t.Error("not ended")
	}
}

// signalled sends this process a SIGINT as a command's last step, and returns once it has been
// caught: whoever ran the command finds it finished well, and a signal waiting.
func signalled(t *testing.T) {
	ch := takeSignals(t)
	syscall.Kill(os.Getpid(), syscall.SIGINT)
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Error("no signal came")
	}
}

// lateTV's commands end well, with a Ctrl-C as they do.
type lateTV struct {
	bareTV
	t *testing.T
}

func (l lateTV) Pipe(context.Context, <-chan keypress.Line, io.Writer) error {
	signalled(l.t)
	return nil
}
func (l lateTV) Remote(context.Context, *os.File, io.Writer) error { signalled(l.t); return nil }
func (l lateTV) SearchYouTube(context.Context, string, func(string)) (string, error) {
	signalled(l.t)
	return "found", nil
}

// A Ctrl-C as a command ends is never caught and dropped: beam ends by it, so that a loop
// running beam stops.
func TestCtrlCAsACommandEnds(t *testing.T) {
	for name, run := range map[string]func(c *command) int{
		"pipe":   func(c *command) int { return c.pipe(context.Background(), nil) },
		"remote": func(c *command) int { return c.remote(context.Background()) },
		"search": func(c *command) int { return c.searchOnTV(context.Background(), "rain") },
		// any command for a TV over HDMI-CEC, which catches them for all it does
		"cec": func(c *command) int {
			return c.stoppably(context.Background(), func(context.Context) int { signalled(t); return 0 })
		},
	} {
		for i := range 50 {
			var out, errOut bytes.Buffer
			c := &command{beam: &beam{stdout: &out, stderr: &errOut}, kind: "lg", drv: fakeDriver{s: lateTV{t: t}}}
			if code := run(c); code != 130 || c.endBy != syscall.SIGINT || out.Len()+errOut.Len() != 0 {
				t.Fatalf("%s, run %d: exit %d, to end by %v; %q %q", name, i, code, c.endBy, out.String(), errOut.String())
			}
		}
	}
}

// What a command that was stopped leaves Main to do: end by the signal. Not by SIGPIPE, which
// only gives the exit code, and not for a context that something else ended.
func TestStopped(t *testing.T) {
	takeSignals(t)
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, catching := untilSignal(context.Background(), sig)
			defer catching.stop()
			inner, cancel := context.WithCancel(ctx)
			defer cancel()
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			select {
			case <-inner.Done():
			case <-time.After(5 * time.Second):
				t.Fatalf("%v didn't end it", sig)
			}
			b := &beam{}
			if code := b.stopped(inner); code != 128+int(sig) || b.endBy != sig {
				t.Errorf("%v: exit %d, to end by %v", sig, code, b.endBy)
			}
		})
	}
	// An actual closed output pipe counts even when the runner has inherited an
	// ignored or blocked SIGPIPE. A raw SIGPIPE is not beam's way to detect this.
	for _, name := range []string{"stdout", "stderr"} {
		t.Run(name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			b := &beam{stdout: io.Discard, stderr: io.Discard}
			if name == "stdout" {
				b.stdout = w
			} else {
				b.stderr = w
			}
			code := b.stoppably(context.Background(), func(ctx context.Context) int {
				out := b.stdout
				if name == "stderr" {
					out = b.stderr
				}
				if _, err := out.Write([]byte("x")); !errors.Is(err, syscall.EPIPE) {
					t.Fatalf("expected a broken pipe: %v", err)
				}
				if !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatal("the closed output didn't end the command")
				}
				return 7
			})
			if code != 128+int(syscall.SIGPIPE) || b.endBy != 0 {
				t.Errorf("broken pipe: exit %d, to end by %v", code, b.endBy)
			}
		})
	}
	ctx, catching := untilSignal(context.Background(), syscall.SIGINT)
	catching.stop()
	b := &beam{}
	if code := b.stopped(ctx); code != 130 || b.endBy != 0 {
		t.Errorf("with no signal: exit %d, to end by %v", code, b.endBy)
	}
}

// The first SIGINT cancels the context and is the last one caught: a second goes to its
// default handler, and ends beam even when what runs didn't stop for the first. A child
// process (this test, run again) waits on regardless after the first.
func TestASecondCtrlCEndsBeamOutright(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		ctx, catching := untilSignal(context.Background(), os.Interrupt)
		defer catching.stop()
		fmt.Println("ready")
		<-ctx.Done()
		fmt.Println("cancelled")
		time.Sleep(time.Minute) // a step that doesn't stop
		os.Exit(0)
	}
	next, send, exited := signalChild(t)
	next("ready")
	send(syscall.SIGINT)
	next("cancelled")
	select {
	case err := <-exited():
		t.Fatalf("the first SIGINT ended it: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	send(syscall.SIGINT)
	endedBy(t, exited(), syscall.SIGINT)
}

// One Ctrl-C goes to a whole pipeline: whoever read beam is gone, and beam gets it too, before
// or after it has noticed. It mustn't end beam in its clean-up; the next one does.
func TestTheSignalThatTookTheReader(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		r, w, err := os.Pipe()
		if err != nil {
			os.Exit(3)
		}
		r.Close()
		b := &beam{stdout: w, stderr: io.Discard}
		b.stoppably(context.Background(), func(ctx context.Context) int {
			fmt.Fprintln(b.stdout, "nobody reads this")
			<-ctx.Done()
			fmt.Println("cancelled")
			time.Sleep(time.Minute) // a clean-up that takes its time
			return 0
		})
		os.Exit(0)
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		next, send, exited := signalChild(t)
		next("cancelled")
		send(sig)
		select {
		case err := <-exited():
			t.Fatalf("the first %v ended it: %v", sig, err)
		case <-time.After(300 * time.Millisecond):
		}
		send(sig)
		endedBy(t, exited(), sig)
	}
}

// A remote or a pipe on an HDMI-CEC TV catches the signals twice over (stoppably, and its
// own). One signal reaches both, so the inner one may see it once the outer has already ended
// the context: it's still the first, and beam has its clean-up to do.
func TestOneSignalCaughtTwice(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		outer, end := context.WithCancelCause(context.Background())
		end(gotSignal{syscall.SIGTERM})
		_, inner := untilSignal(outer, syscall.SIGTERM)
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		<-inner.read
		fmt.Println("cleaned up")
		os.Exit(0)
	}
	next, _, _ := signalChild(t)
	next("cleaned up")
}

// signalChild runs this test again as a child process, with RIMOKON_TEST_SIGNAL_CHILD=1. next
// reads its output up to a line, send signals it, and exited waits for its end from then on.
func signalChild(t *testing.T) (next func(string), send func(os.Signal), exited func() <-chan error) {
	t.Helper()
	sandbox(t, "")
	takeSignals(t)
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "RIMOKON_TEST_SIGNAL_CHILD=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	lines := bufio.NewScanner(out)
	next = func(want string) {
		t.Helper()
		for lines.Scan() {
			if lines.Text() == want {
				return
			}
		}
		t.Fatalf("no %q from the child", want)
	}
	ended := make(chan error, 1)
	var once sync.Once
	return next, func(sig os.Signal) { cmd.Process.Signal(sig) }, func() <-chan error {
		once.Do(func() { go func() { ended <- cmd.Wait() }() })
		return ended
	}
}

// endedBy is whether a child process ends now, and by this signal.
func endedBy(t *testing.T, exited <-chan error, sig syscall.Signal) {
	t.Helper()
	select {
	case err := <-exited:
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("exit: %v", err)
		}
		if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != sig {
			t.Errorf("not ended by %v: %v", sig, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%v didn't end it", sig)
	}
}

// A signal that comes while a command is taking its signals (untilSignal) is never lost:
// beam ends by it, or the command has it; it isn't left to a command that never got it (#386).
func TestASignalWhileACommandTakesItsSignals(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		arrived := make(chan struct{})
		receivedSignal = func() {
			if catchers.TryLock() {
				catchers.Unlock()
				fmt.Println("registration did not hold the catcher lock")
				os.Exit(1)
			}
			fmt.Println("signal checkpoint")
			close(arrived)
		}
		registering = func() {
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				fmt.Println("send signal:", err)
				os.Exit(1)
			}
			select {
			case <-arrived:
			case <-time.After(5 * time.Second):
				fmt.Println("signal checkpoint timed out")
				os.Exit(1)
			}
		}
		c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard}}
		code := c.signalled(context.Background(), func(ctx context.Context) int {
			ctx, catching := untilSignal(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer catching.stop()
			select {
			case <-ctx.Done():
				fmt.Println("catcher received signal")
				return c.stopped(ctx)
			case <-time.After(3 * time.Second):
				fmt.Println("swallowed")
				return 0
			}
		})
		fmt.Println("exit", code)
		os.Exit(0)
	}
	next, _, exited := signalChild(t)
	next("signal checkpoint")
	next("catcher received signal")
	next("exit 143")
	select {
	case err := <-exited():
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal fixture did not exit")
	}
}
