//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func genericIntentEnv(host, artifact string) map[string]string {
	values := fakeIntentEnv(host, artifact)
	values["BEAM_E2E_GENERIC"] = "1"
	delete(values, "BEAM_E2E_WOL")
	return values
}

func TestGenericModeNeedsExplicitAuthorization(t *testing.T) {
	values := genericIntentEnv("127.80.1.20", "/staged/beam")
	if _, err := ParseIntent(lookup(values)); err != nil {
		t.Fatalf("already-on generic mode was refused: %v", err)
	}
	for _, flag := range []string{"BEAM_E2E_SCREENSHOT", "BEAM_E2E_PUBLIC_YOUTUBE", "BEAM_E2E_DEVMODE"} {
		values[flag] = "1"
		if _, err := ParseIntent(lookup(values)); err != nil {
			t.Fatalf("explicit %s opt-in refused: %v", flag, err)
		}
		for _, bad := range []string{"yes", "true"} {
			values[flag] = bad
			if _, err := ParseIntent(lookup(values)); err == nil {
				t.Fatalf("accepted non-exact %s=%s", flag, bad)
			}
		}
		values[flag] = "1"
		delete(values, "BEAM_E2E_GENERIC")
		values["BEAM_E2E_WOL"] = "1"
		if _, err := ParseIntent(lookup(values)); err == nil {
			t.Fatalf("accepted %s outside generic mode", flag)
		}
		delete(values, "BEAM_E2E_WOL")
		values["BEAM_E2E_GENERIC"] = "1"
		delete(values, flag)
	}
	values["BEAM_E2E_SPEAKER"] = "den"
	if _, err := ParseIntent(lookup(values)); err == nil {
		t.Fatal("generic LG mode must not be combined with Sonos")
	}
}

func TestGenericAlreadyOnRefusesOffBeforeContact(t *testing.T) {
	f := setupFake(t)
	check(t, f.tv.Set(map[string]any{"power": "off"}))
	before := f.tv.State()
	intent, err := ParseIntent(lookup(genericIntentEnv(f.tv.Host(), f.intent.artifact)))
	check(t, err)
	var out, diag bytes.Buffer
	err = RunDirected(context.Background(), intent, f.sources, f.parent, &out, &diag)
	if err == nil {
		t.Fatal("generic mode woke an off TV")
	}
	includes(t, err.Error(), "real LG mode needs the TV on, or BEAM_E2E_WOL=1 to wake it explicitly")
	same(t, out.String(), "")
	f.verify(t, before)
}

func TestGenericOptionalCommandsUseOnlyScratchAndExplicitTargets(t *testing.T) {
	f := setupFake(t)
	values := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	values["BEAM_E2E_SCREENSHOT"] = "1"
	values["BEAM_E2E_PUBLIC_YOUTUBE"] = "1"
	values["BEAM_E2E_DEVMODE"] = "1"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	sourceToken := filepath.Join(f.sources.ConfigDir, "keys", f.name+".lg-devmode-token")
	check(t, os.WriteFile(sourceToken, []byte("fixtureToken0123\n"), 0o600))
	before := f.tv.State()
	cases := []journey{{"check_permissions", func(ctx context.Context, r *runner, _ io.Writer) error {
		// Implicit wake in the YouTube/search/cast implementations must
		// have no selected MAC as well as no explicit power command.
		same(t, r.selection.TV.MAC, "")
		for _, args := range [][]string{{"off"}, {"on"}, {"tv", "on"}, {"tv", "shot", "/not-scratch.png"},
			{"tv", "youtube", "not-the-fixed-id"}, {"devmode", "renew"}} {
			if allowedArgs(r, args) {
				t.Fatalf("generic mode allowed %q", args)
			}
		}
		for _, args := range [][]string{{"tv", "shot"}, {"tv", "shot", filepath.Join(r.root, "shot.png")},
			{"tv", "youtube", "jNQXAC9IVRw"}, {"devmode", "status"}} {
			if !allowedArgs(r, args) {
				t.Fatalf("explicitly authorized command refused: %q", args)
			}
		}
		if strings.Contains(r.env["NO_PROXY"], "youtube.com") || strings.Contains(r.env["NO_PROXY"], "developer.lge.com") {
			t.Fatal("an ordinary command was given public network authorization")
		}
		copiedToken, err := os.ReadFile(filepath.Join(r.root, "config", "beam", "keys", f.name+".lg-devmode-token"))
		if err != nil {
			return err
		}
		same(t, string(copiedToken), "fixtureToken0123\n")
		return nil
	}}}
	var out, diag bytes.Buffer
	check(t, runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases))
	f.verify(t, before)
}

func TestGenericAllAlreadyOnJourneysOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	values := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	values["BEAM_E2E_SCREENSHOT"] = "1"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	var out, diag bytes.Buffer
	onlyIssue606(t, RunDirected(context.Background(), intent, f.sources, f.parent, &out, &diag), out.String(), diag.String())
	passed, skipped := 18, 12
	if runtime.GOOS == "linux" { // without wake, no real sleep timer
		passed, skipped = 17, 13
	}
	same(t, strings.Count(out.String(), "PASS "), passed+1)
	same(t, strings.Count(out.String(), "SKIP "), skipped)
	includes(t, out.String(), fmt.Sprintf("summary: %d passed, 1 failed, %d skipped\n", passed, skipped))
	includes(t, out.String(), "SKIP sound_right_after_wake_on_lan: real LG power journeys require BEAM_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP cast_right_after_wake_on_lan: real LG power journeys require BEAM_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP cast_a_public_link_to_the_end: set BEAM_E2E_PUBLIC_YOUTUBE=1")
	includes(t, out.String(), "SKIP cast_a_converted_4k60_link: set BEAM_E2E_PUBLIC_YOUTUBE=1")
	includes(t, out.String(), "PASS peek_then_ctrl_c")
	includes(t, out.String(), "SKIP power_off_then_status_and_pipe_say_off: real LG power journeys require BEAM_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP power_on_with_wake_on_lan: real LG power journeys require BEAM_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "PASS screenshot")
	includes(t, out.String(), "SKIP youtube: set BEAM_E2E_PUBLIC_YOUTUBE=1")
	includes(t, out.String(), "SKIP devmode_status_is_read_only: set BEAM_E2E_DEVMODE=1")
	// The screenshot journey's two, the Arabic notice, the keys before and after, and peek's frames.
	if shots := f.tv.State().Shots - before.Shots; shots < 7 {
		t.Fatalf("%d screenshots, want at least 7", shots)
	}
	f.verify(t, before)
}

func TestGenericDeveloperModeReadsLocalTokenOnly(t *testing.T) {
	f := setupFake(t)
	values := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	values["BEAM_E2E_DEVMODE"] = "1"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	sourceToken := filepath.Join(f.sources.ConfigDir, "keys", f.name+".lg-devmode-token")
	token := []byte("fixtureToken0123\n")
	check(t, os.WriteFile(sourceToken, token, 0o600))
	check(t, f.tv.Set(map[string]any{"devmode_token": "fixtureToken0123"}))
	before := f.tv.State()
	cases := []journey{{"devmode_status_is_read_only", func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		// The explicit test fixture is the LG simulator's read-only
		// HTTP stand-in. No production run inherits this override.
		r.env["LGTV_DEVMODE_URL"] = fmt.Sprintf("http://%s:%d", f.tv.Host(), f.tv.ControlPort())
		return developerModeJourney(ctx, r, diagnostic)
	}}}
	var out, diag bytes.Buffer
	check(t, runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases))
	includes(t, out.String(), "PASS devmode_status_is_read_only")
	same(t, f.tv.State().DevMode, lg.DevModeState{Checks: 1, Resets: 0})
	got, err := os.ReadFile(sourceToken)
	check(t, err)
	same(t, got, token)
	f.verify(t, before)

	// The explicitly requested case still skips when no saved token
	// exists; the old opt-out also suppresses copying the token.
	check(t, os.Remove(sourceToken))
	out.Reset()
	check(t, runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases))
	includes(t, out.String(), "SKIP devmode_status_is_read_only: no Developer Mode token saved for this TV")
	same(t, f.tv.State().DevMode, lg.DevModeState{Checks: 1, Resets: 0})
	values["BEAM_E2E_SKIP_DEVMODE"] = "1"
	intent, err = ParseIntent(lookup(values))
	check(t, err)
	same(t, intent.optional.devmode, false)
}

type publicVideoFixture struct {
	initial  string
	events   []string
	waitErr  error
	failArgs string            // the command that fails
	appAfter map[string]string // the app on screen after a command, if not the usual
	app      string            // the app on screen, once a command changed it
}

func (f *publicVideoFixture) status(context.Context) (statusSnapshot, error) {
	f.events = append(f.events, "status")
	status := statusSnapshot{}
	status.App = f.initial
	if f.app != "" {
		status.App = f.app
	}
	return status, nil
}
func (f *publicVideoFixture) okWithin(_ context.Context, limit time.Duration, args ...string) (Result, error) {
	command := strings.Join(args, " ")
	f.events = append(f.events, fmt.Sprintf("%s %s", limit, command))
	if command == f.failArgs {
		return Result{Code: 1}, errors.New("fixture command failed")
	}
	switch {
	case f.appAfter[command] != "":
		f.app = f.appAfter[command]
	case len(args) == 3 && args[0] == "tv" && args[1] == "youtube":
		f.app = youtubeApp
	case len(args) == 2 && args[0] == "youtube":
		f.app = youtubeApp
	case len(args) == 3 && args[0] == "tv" && args[1] == "app":
		f.app = args[2]
	}
	return Result{}, nil
}
func (f *publicVideoFixture) waitApp(_ context.Context, limit time.Duration, app string) error {
	f.events = append(f.events, fmt.Sprintf("%s wait %s", limit, app))
	return f.waitErr
}

func TestGenericPublicVideoExactCommandsAndRestorableApp(t *testing.T) {
	ctx := context.Background()
	f := &publicVideoFixture{initial: "com.webos.app.livetv"}
	check(t, playPublicVideo(ctx, f))
	same(t, f.events, []string{"status", "2m0s youtube jNQXAC9IVRw", "30s wait youtube.leanback.v4",
		"1m30s tv pause", "status", "1m30s tv play", "status",
		"1m30s tv close youtube", "30s wait com.webos.app.livetv",
		"2m0s tv youtube jNQXAC9IVRw", "30s wait youtube.leanback.v4", "1m30s tv close youtube", "30s wait com.webos.app.livetv"})
	// Already on YouTube, it starts from the Web Browser, which it then
	// closes, back to YouTube.
	f = &publicVideoFixture{initial: youtubeApp}
	check(t, playPublicVideo(ctx, f))
	same(t, f.events, []string{"status", "1m30s tv app com.webos.app.browser", "20s wait com.webos.app.browser",
		"2m0s youtube jNQXAC9IVRw", "30s wait youtube.leanback.v4",
		"1m30s tv pause", "status", "1m30s tv play", "status",
		"1m30s tv close youtube", "30s wait com.webos.app.browser",
		"2m0s tv youtube jNQXAC9IVRw", "30s wait youtube.leanback.v4", "1m30s tv close youtube", "30s wait com.webos.app.browser",
		"1m30s tv close com.webos.app.browser"})
	f = &publicVideoFixture{initial: youtubeApp, failArgs: "tv app com.webos.app.browser"}
	var skip skipped
	if err := playPublicVideo(ctx, f); !errors.As(err, &skip) {
		t.Fatalf("with no browser to start from, YouTube on screen must skip: %v", err)
	}
	same(t, f.events, []string{"status", "1m30s tv app com.webos.app.browser"})
	f = &publicVideoFixture{initial: "com.webos.app.livetv", waitErr: errors.New("fixture foreground read failed")}
	if err := playPublicVideo(ctx, f); !errors.Is(err, f.waitErr) {
		t.Fatalf("lost foreground failure: %v", err)
	}
	same(t, f.events, []string{"status", "2m0s youtube jNQXAC9IVRw", "30s wait youtube.leanback.v4"})
	// Pause must leave YouTube on screen.
	f = &publicVideoFixture{initial: "com.webos.app.livetv", appAfter: map[string]string{"tv pause": "com.webos.app.livetv"}}
	if err := playPublicVideo(ctx, f); err == nil || !strings.Contains(err.Error(), "tv pause") {
		t.Fatalf("YouTube leaving the screen on pause wasn't a failure: %v", err)
	}
	f = &publicVideoFixture{initial: "com.webos.app.livetv", failArgs: "tv play"}
	if err := playPublicVideo(ctx, f); err == nil {
		t.Fatal("a failed tv play wasn't a failure")
	}
	f = &publicVideoFixture{initial: "com.webos.app.livetv", failArgs: "tv youtube jNQXAC9IVRw"}
	if err := playPublicVideo(ctx, f); err == nil {
		t.Fatal("a failed beam tv youtube wasn't a failure")
	}
}

func TestGenericExternalProxyExceptionIsCommandLocal(t *testing.T) {
	values := genericIntentEnv("127.80.1.20", "/staged/beam")
	for _, flag := range []string{"BEAM_E2E_PUBLIC_YOUTUBE", "BEAM_E2E_DEVMODE"} {
		values[flag] = "1"
	}
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	r := &runner{intent: intent}
	for _, tc := range []struct {
		args   []string
		domain string
	}{
		{[]string{"tv", "youtube", "jNQXAC9IVRw"}, "www.youtube.com"},
		{[]string{"devmode", "status"}, "developer.lge.com"},
		{[]string{"devmode", "renew"}, ""},
		{[]string{"tv", "youtube", "anything-else"}, ""},
		{[]string{"youtube", "search", "--on-tv", searchText}, ""},
		{[]string{"status"}, ""},
		{[]string{"tv", "shot"}, ""},
	} {
		same(t, optionalPublicDomain(r, tc.args), tc.domain)
		r.intent.generic = false
		same(t, optionalPublicDomain(r, tc.args), "")
		r.intent.generic = true
	}
}

// On a real LAN, every successful LG connection makes Beam save the MAC it
// finds in the neighbour table into the scratch profile. The generic run
// without wake permission withholds the MAC, so it must take that learned
// MAC out again rather than refuse every command after the first (#611).
func TestGenericWithoutWakeWithholdsTheLearnedMAC(t *testing.T) {
	for _, tc := range []struct {
		name, learned, refusal string
		quiet                  bool // no command after it: only the clean-up reads it
	}{
		{"saved MAC", lg.DefaultMAC, "", false},
		{"saved MAC in capitals", strings.ToUpper(lg.DefaultMAC), "", false},
		{"another device's MAC", "02:00:00:00:00:99", "a different MAC", false},
		{"another device's MAC, seen at clean-up", "02:00:00:00:00:99", "a different MAC", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupFake(t)
			before := f.tv.State()
			intent, err := ParseIntent(lookup(genericIntentEnv(f.tv.Host(), f.intent.artifact)))
			check(t, err)
			profile, refusedAt, later := "", -1, false
			cases := []journey{{"learned_mac", func(ctx context.Context, r *runner, _ io.Writer) error {
				path := filepath.Join(r.root, "config", "beam", "config")
				learned := "BEAM_TV=living\nBEAM_TV_living=" + py.ShellQuote("lg "+f.tv.Host()+" mac="+tc.learned) + "\n"
				if err := config.WritePrivate(path, []byte(learned)); err != nil {
					return err
				}
				refusedAt = f.tv.State().Registrations
				if tc.quiet {
					return nil
				}
				err := r.Run(ctx, "vol", "42")
				refusedAt = f.tv.State().Registrations
				if err != nil {
					return err
				}
				data, err := os.ReadFile(path)
				profile = string(data)
				return err
			}}, {"must_not_run", func(context.Context, *runner, io.Writer) error { later = true; return nil }}}
			var out, diag bytes.Buffer
			err = runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases)
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("the learned MAC stopped the run: %v\n%s\n%s", err, out.String(), diag.String())
				}
				includes(t, out.String(), "PASS learned_mac")
				if strings.Contains(strings.ToLower(profile), "mac=") {
					t.Fatalf("the scratch profile kept the learned MAC: %q", profile)
				}
			} else {
				if err == nil {
					t.Fatal("a different device's MAC at the selected address was accepted")
				}
				includes(t, err.Error(), tc.refusal)
				same(t, f.tv.State().Volume, before.Volume)
				// Terminal: no next journey, and no command at all to that address,
				// restoration's included.
				same(t, later, false)
				if strings.Contains(out.String(), "RUN must_not_run") {
					t.Fatal("a journey ran after the different MAC")
				}
				same(t, f.tv.State().Registrations, refusedAt)
				includes(t, diag.String(), "e2e: NOT PUTTING THE TV BACK")
			}
			f.verify(t, before)
		})
	}
}

// With YouTube already on screen, the YouTube journeys start from the Web
// Browser instead of skipping, and the run puts YouTube back (#611).
func TestYouTubeSearchStartsOffYouTube(t *testing.T) {
	f := setupFake(t)
	check(t, f.tv.Set(map[string]any{"app": youtubeApp}))
	before := f.tv.State()
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{{"youtube_search_on_tv", youtubeSearch}})
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "PASS youtube_search_on_tv")
	var launched []string
	for _, l := range f.tv.State().Launches {
		launched = append(launched, l.ID)
	}
	includes(t, strings.Join(launched, " "), browserApp+" "+youtubeApp)
	f.verify(t, before)
}

// The Web Browser a YouTube journey opened to start from is closed however
// the journey ends.
func TestOffYouTubeClosesTheBrowserOnEveryPath(t *testing.T) {
	ctx := context.Background()
	const closing = "1m30s tv close com.webos.app.browser"
	failure := errors.New("fixture journey failed")
	f := &publicVideoFixture{initial: youtubeApp}
	if err := offYouTube(ctx, f, youtubeApp, func(string) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("lost the journey's failure: %v", err)
	}
	same(t, f.events[len(f.events)-1], closing)
	// It didn't come up: closed too.
	f = &publicVideoFixture{initial: youtubeApp, waitErr: errors.New("fixture: not on screen")}
	if err := offYouTube(ctx, f, youtubeApp, func(string) error { t.Fatal("the journey ran"); return nil }); !errors.Is(err, f.waitErr) {
		t.Fatalf("lost the wait's failure: %v", err)
	}
	same(t, f.events, []string{"1m30s tv app com.webos.app.browser", "20s wait com.webos.app.browser", closing})
	// A failed close is said too.
	f = &publicVideoFixture{initial: youtubeApp, failArgs: "tv close com.webos.app.browser"}
	if err := offYouTube(ctx, f, youtubeApp, func(string) error { return nil }); err == nil {
		t.Fatal("a failed close of the Web Browser passed")
	}
	// Not on YouTube: nothing opened, nothing closed.
	f = &publicVideoFixture{initial: "com.webos.app.livetv"}
	check(t, offYouTube(ctx, f, "com.webos.app.livetv", func(start string) error {
		return expect(start == "com.webos.app.livetv", "started elsewhere")
	}))
	same(t, len(f.events), 0)
	// The public video journey, failing on YouTube, closes it.
	f = &publicVideoFixture{initial: youtubeApp, failArgs: "tv pause"}
	if err := playPublicVideo(ctx, f); err == nil {
		t.Fatal("a failed tv pause passed")
	}
	same(t, f.events[len(f.events)-1], closing)
}

// keysFixture records the keys sent, and can fail a screenshot.
type keysFixture struct {
	keys    []string
	failKey string
	shotErr map[string]error
	dir     string
}

func (k *keysFixture) Run(_ context.Context, args ...string) error {
	command := strings.Join(args, " ")
	k.keys = append(k.keys, command)
	if command == k.failKey {
		return errors.New("fixture key failed")
	}
	return nil
}

func (k *keysFixture) shot(_ context.Context, name string) (string, error) {
	if err := k.shotErr[name]; err != nil {
		return "", err
	}
	path := filepath.Join(k.dir, name+".png")
	return path, os.WriteFile(path, []byte(name), 0o600)
}

// After RIGHT RIGHT, LEFT LEFT puts the focus back however the journey ends.
func TestKeyFocusPutsTheFocusBack(t *testing.T) {
	ctx := context.Background()
	const right, left = "tv key RIGHT RIGHT", "tv key LEFT LEFT"
	k := &keysFixture{dir: t.TempDir()}
	check(t, keyFocus(ctx, k, true, io.Discard))
	same(t, k.keys, []string{right, left})
	shotFailed := errors.New("fixture screenshot failed")
	k = &keysFixture{dir: t.TempDir(), shotErr: map[string]error{"keys-after": shotFailed}}
	if err := keyFocus(ctx, k, true, io.Discard); !errors.Is(err, shotFailed) {
		t.Fatalf("lost the screenshot's failure: %v", err)
	}
	same(t, k.keys, []string{right, left})
	k = &keysFixture{dir: t.TempDir(), shotErr: map[string]error{"keys-after": shotFailed}, failKey: left}
	if err := keyFocus(ctx, k, true, io.Discard); !errors.Is(err, shotFailed) || !strings.Contains(err.Error(), "fixture key failed") {
		t.Fatalf("want both failures: %v", err)
	}
	// RIGHT RIGHT failing: nothing to put back.
	k = &keysFixture{dir: t.TempDir(), failKey: right}
	if err := keyFocus(ctx, k, false, io.Discard); err == nil {
		t.Fatal("a failed RIGHT RIGHT passed")
	}
	same(t, k.keys, []string{right})
}
