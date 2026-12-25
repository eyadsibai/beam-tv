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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func genericIntentEnv(host, artifact string) map[string]string {
	values := fakeIntentEnv(host, artifact)
	values["RIMOKON_E2E_GENERIC"] = "1"
	delete(values, "RIMOKON_E2E_WOL")
	return values
}

func TestGenericModeNeedsExplicitAuthorization(t *testing.T) {
	values := genericIntentEnv("127.80.1.20", "/staged/beam")
	if _, err := ParseIntent(lookup(values)); err != nil {
		t.Fatalf("already-on generic mode was refused: %v", err)
	}
	for _, flag := range []string{"RIMOKON_E2E_SCREENSHOT", "RIMOKON_E2E_PUBLIC_YOUTUBE", "RIMOKON_E2E_DEVMODE"} {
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
		delete(values, "RIMOKON_E2E_GENERIC")
		values["RIMOKON_E2E_WOL"] = "1"
		if _, err := ParseIntent(lookup(values)); err == nil {
			t.Fatalf("accepted %s outside generic mode", flag)
		}
		delete(values, "RIMOKON_E2E_WOL")
		values["RIMOKON_E2E_GENERIC"] = "1"
		delete(values, flag)
	}
	values["RIMOKON_E2E_SPEAKER"] = "den"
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
	includes(t, err.Error(), "real LG mode needs the TV on, or RIMOKON_E2E_WOL=1 to wake it explicitly")
	same(t, out.String(), "")
	f.verify(t, before)
}

func TestGenericOptionalCommandsUseOnlyScratchAndExplicitTargets(t *testing.T) {
	f := setupFake(t)
	values := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	values["RIMOKON_E2E_SCREENSHOT"] = "1"
	values["RIMOKON_E2E_PUBLIC_YOUTUBE"] = "1"
	values["RIMOKON_E2E_DEVMODE"] = "1"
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
	values["RIMOKON_E2E_SCREENSHOT"] = "1"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	var out, diag bytes.Buffer
	if err := RunDirected(context.Background(), intent, f.sources, f.parent, &out, &diag); err != nil {
		t.Fatalf("generic acceptance: %v\n%s\n%s", err, out.String(), diag.String())
	}
	passed, skipped := 20, 21
	if runtime.GOOS == "linux" { // without wake, no real sleep timer
		passed, skipped = 19, 22
	}
	same(t, strings.Count(out.String(), "PASS "), passed+1)
	same(t, strings.Count(out.String(), "SKIP "), skipped)
	includes(t, out.String(), fmt.Sprintf("summary: %d passed, 0 failed, %d skipped\n", passed, skipped))
	includes(t, out.String(), "SKIP sound_right_after_wake_on_lan: real LG power journeys require RIMOKON_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP cast_right_after_wake_on_lan: real LG power journeys require RIMOKON_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP cast_a_public_link_to_the_end: set RIMOKON_E2E_PUBLIC_YOUTUBE=1")
	includes(t, out.String(), "SKIP cast_a_converted_4k60_link: set RIMOKON_E2E_PUBLIC_YOUTUBE=1")
	includes(t, out.String(), "PASS cast_a_queue_next_jump_and_prev")
	includes(t, out.String(), "PASS peek_then_ctrl_c")
	includes(t, out.String(), "SKIP timing_of_seeks: set RIMOKON_E2E_RUN=timing")
	includes(t, out.String(), "SKIP timing_of_jumps_while_paused: set RIMOKON_E2E_RUN=timing")
	includes(t, out.String(), "SKIP starts_after_on: set RIMOKON_E2E_RUN=starts_after_on")
	includes(t, out.String(), "SKIP power_off_then_status_and_pipe_say_off: real LG power journeys require RIMOKON_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP power_on_with_wake_on_lan: real LG power journeys require RIMOKON_E2E_WOL=1 to wake the exact saved TV")
	includes(t, out.String(), "SKIP netflix_movie:")
	includes(t, out.String(), "PASS screenshot")
	includes(t, out.String(), "SKIP youtube: set RIMOKON_E2E_PUBLIC_YOUTUBE=1")
	includes(t, out.String(), "SKIP devmode_status_is_read_only: set RIMOKON_E2E_DEVMODE=1")
	// The screenshot journey's two, the Arabic notice, the keys before and after, and peek's frames.
	if shots := f.tv.State().Shots - before.Shots; shots < 7 {
		t.Fatalf("%d screenshots, want at least 7", shots)
	}
	f.verify(t, before)
}

func TestGenericDeveloperModeReadsLocalTokenOnly(t *testing.T) {
	f := setupFake(t)
	values := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	values["RIMOKON_E2E_DEVMODE"] = "1"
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
	values["RIMOKON_E2E_SKIP_DEVMODE"] = "1"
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
	for _, flag := range []string{"RIMOKON_E2E_PUBLIC_YOUTUBE", "RIMOKON_E2E_DEVMODE"} {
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
			var profile *config.Dict
			refusedAt, later := -1, false
			cases := []journey{{"learned_mac", func(ctx context.Context, r *runner, _ io.Writer) error {
				path := filepath.Join(r.root, "config", "beam", "config.toml")
				learned := testProfile("living", f.tv.Host(), tc.learned, "")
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
				profile, err = config.ReadSettings(path)
				return err
			}}, {"must_not_run", func(context.Context, *runner, io.Writer) error { later = true; return nil }}}
			var out, diag bytes.Buffer
			err = runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases)
			if tc.refusal == "" {
				if err != nil {
					t.Fatalf("the learned MAC stopped the run: %v\n%s\n%s", err, out.String(), diag.String())
				}
				includes(t, out.String(), "PASS learned_mac")
				if profile == nil || profile.Record(config.TVPrefix+"living").Has("mac") {
					t.Fatal("the scratch profile was not read or kept the learned MAC")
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

// foreignMAC writes the scratch profile Beam would save on learning another
// device's MAC at the selected LG's address; cleanMAC, the one without it.
func foreignMAC(r *runner, host string) error {
	return config.WritePrivate(filepath.Join(r.root, "config", "beam", "config.toml"),
		[]byte(testProfile("living", host, "02:00:00:00:00:99", "")))
}

func cleanMAC(r *runner, host string) error {
	return config.WritePrivate(filepath.Join(r.root, "config", "beam", "config.toml"),
		[]byte(testProfile("living", host, "", "")))
}

func genericWithoutWake(t *testing.T, f *fakeSetup) Intent {
	t.Helper()
	intent, err := ParseIntent(lookup(genericIntentEnv(f.tv.Host(), f.intent.artifact)))
	check(t, err)
	return intent
}

// After the refusal, no command goes to the TV even once the profile no
// longer shows the other MAC; the run's own caster is still quit, and is
// gone; and the refusal is reported as itself, not as a failed clean-up.
func TestDifferentMACRefusesEveryLaterCommand(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var later error
	refusedAt, quit, casterLeft := -1, false, true
	cases := []journey{{"refused", func(ctx context.Context, r *runner, _ io.Writer) error {
		video, err := r.longVideo(ctx)
		if err != nil {
			return err
		}
		if err = r.Run(ctx, "cast", video); err != nil {
			return err
		}
		if _, err = waitPlaying(ctx, r, 60*time.Second); err != nil {
			return err
		}
		if !casterRuns(r) {
			t.Error("a cast plays, and no caster answers")
		}
		if err = foreignMAC(r, f.tv.Host()); err != nil {
			return err
		}
		refused := r.Run(ctx, "vol", "42")
		refusedAt = f.tv.State().Registrations
		if err = cleanMAC(r, f.tv.Host()); err != nil {
			return err
		}
		later = r.Run(ctx, "vol", "43")
		// As Beam left it: the other MAC in the profile.
		if err = foreignMAC(r, f.tv.Host()); err != nil {
			return err
		}
		r.ran = func(args []string) {
			if !slices.Equal(args, []string{"cast", "quit"}) {
				return
			}
			quit = true
			casterLeft = casterRuns(r)
		}
		return refused
	}}, {"must_not_run", func(context.Context, *runner, io.Writer) error {
		t.Error("a journey ran after the refusal")
		return nil
	}}}
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), genericWithoutWake(t, f), f.sources, f.parent, &out, &diag, cases)
	if err == nil || !errors.Is(err, errDifferentMAC) {
		t.Fatalf("want the refusal: %v\n%s\n%s", err, out.String(), diag.String())
	}
	if !errors.Is(later, errDifferentMAC) {
		t.Fatalf("a command after the refusal wasn't refused: %v", later)
	}
	if strings.Contains(err.Error(), "cleanup") {
		t.Fatalf("the refusal was reported as a failed clean-up: %v", err)
	}
	same(t, f.tv.State().Registrations, refusedAt)
	same(t, quit, true)
	same(t, casterLeft, false)
	includes(t, out.String(), "FAIL refused\n")
	includes(t, diag.String(), "e2e: NOT PUTTING THE TV BACK")
	f.verify(t, before)
}

// A MAC the clean-up's own commands learned is read before the profile is
// written again: by putBack's unlink after the first status read, and, after
// the last one, before the next journey. The run stops, and nothing more
// reaches the TV.
func TestDifferentMACLearnedByTheCleanUp(t *testing.T) {
	for _, at := range []int{1, 2} {
		t.Run(fmt.Sprintf("after status read %d", at), func(t *testing.T) { differentMACLearnedByTheCleanUp(t, at) })
	}
}

func differentMACLearnedByTheCleanUp(t *testing.T, at int) {
	f := setupFake(t)
	before := f.tv.State()
	var commands []string
	writtenAt := -1
	cases := []journey{{"quiet", func(_ context.Context, r *runner, _ io.Writer) error {
		statuses := 0
		r.ran = func(args []string) {
			commands = append(commands, strings.Join(args, " "))
			// Clean-up with nothing to put back: tv off --cancel, cast
			// quit, then RestoreSome's two status reads.
			if slices.Equal(args, []string{"status", "--json"}) {
				if statuses++; statuses == at {
					check(t, foreignMAC(r, f.tv.Host()))
					writtenAt = f.tv.State().Registrations
				}
			}
		}
		return nil
	}}, {"must_not_run", func(context.Context, *runner, io.Writer) error {
		t.Error("a journey ran after the refusal")
		return nil
	}}}
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), genericWithoutWake(t, f), f.sources, f.parent, &out, &diag, cases)
	if err == nil || !errors.Is(err, errDifferentMAC) {
		t.Fatalf("want the refusal: %v\n%s\n%s", err, out.String(), diag.String())
	}
	if writtenAt < 0 {
		t.Fatalf("the clean-up's commands changed: %q", commands)
	}
	same(t, f.tv.State().Registrations, writtenAt)
	includes(t, out.String(), "FAIL quiet\n")
	includes(t, out.String(), "not run: stopped, as another device answered at the TV's address after quiet")
	if strings.Contains(err.Error(), "cleanup") {
		t.Fatalf("the refusal was reported as a failed clean-up: %v", err)
	}
	includes(t, diag.String(), "e2e: NOT PUTTING THE TV BACK")
	f.verify(t, before)
}

// unreadableMAC is a profile Beam saved, with another MAC, that beam tvs
// can't read back (exit 2).
func unreadableMAC(r *runner, host string) error {
	return config.WritePrivate(filepath.Join(r.root, "config", "beam", "config.toml"),
		[]byte(testProfile("living", host, "", "")+"mac = '02:00:00:00:00:99\n"))
}

// A profile that can't be read after the clean-up's last command stops the
// run before it is written again: what it hides may be another device's MAC.
func TestUnreadableProfileAfterTheCleanUpStops(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	writtenAt := -1
	cases := []journey{{"quiet", func(_ context.Context, r *runner, _ io.Writer) error {
		statuses := 0
		r.ran = func(args []string) {
			if slices.Equal(args, []string{"status", "--json"}) {
				if statuses++; statuses == 2 {
					check(t, unreadableMAC(r, f.tv.Host()))
					writtenAt = f.tv.State().Registrations
				}
			}
		}
		return nil
	}}, {"must_not_run", func(context.Context, *runner, io.Writer) error {
		t.Error("a journey ran after an unreadable profile")
		return nil
	}}}
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), genericWithoutWake(t, f), f.sources, f.parent, &out, &diag, cases)
	if err == nil || !strings.Contains(err.Error(), "--json failed with exit 2") {
		t.Fatalf("want the failed read: %v\n%s\n%s", err, out.String(), diag.String())
	}
	if writtenAt < 0 {
		t.Fatal("the clean-up's commands changed")
	}
	same(t, f.tv.State().Registrations, writtenAt)
	includes(t, out.String(), "FAIL quiet\n")
	includes(t, out.String(), "not run: stopped, as the TV couldn't be checked or put back after quiet")
	f.verify(t, before)
}

// What the last command before a journey saved is read before the journey
// rewrites the profile: another MAC, or a profile that can't be read, stops
// the run there, with the journey not run and the summary.
func TestProfileReadBeforeAJourney(t *testing.T) {
	for _, tc := range []struct {
		name, why string
		write     func(*runner, string) error
		want      error
	}{
		{"another MAC", "another device answered at the TV's address", foreignMAC, errDifferentMAC},
		{"unreadable", "the TV couldn't be checked or put back", unreadableMAC, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupFake(t)
			before := f.tv.State()
			writtenAt := -1
			beforeJourneys = func(r *runner) {
				check(t, tc.write(r, f.tv.Host()))
				writtenAt = f.tv.State().Registrations
			}
			t.Cleanup(func() { beforeJourneys = nil })
			cases := []journey{{"must_not_run", func(context.Context, *runner, io.Writer) error { t.Error("a journey ran"); return nil }}}
			var out, diag bytes.Buffer
			err := runJourneys(context.Background(), genericWithoutWake(t, f), f.sources, f.parent, &out, &diag, cases)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("want it stopped: %v\n%s\n%s", err, out.String(), diag.String())
			}
			same(t, writtenAt >= 0, true)
			same(t, f.tv.State().Registrations, writtenAt)
			if strings.Contains(out.String(), "RUN must_not_run") {
				t.Fatal("the journey started")
			}
			includes(t, out.String(), "summary: 0 passed, 0 failed, 0 skipped, 1 not run: stopped, as "+tc.why+" after saving the TV's state\n")
			f.verify(t, before)
		})
	}
}

func TestSavedMovieIsOptInAndUsesTheScratchLauncher(t *testing.T) {
	f := setupFake(t)
	vars := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	vars["RIMOKON_E2E_NETFLIX_MOVIE"] = "814111000001"
	if _, err := ParseIntent(lookup(vars)); err == nil {
		t.Fatal("movie opt-in should require a dedicated run")
	}
	vars["RIMOKON_E2E_RUN"] = "^netflix_movie$"
	for _, bad := range []string{"--help", "81234567?private=hidden", "https://www.netflix.com/title/81411100", "12\nshow another"} {
		vars["RIMOKON_E2E_NETFLIX_MOVIE"] = bad
		if _, err := ParseIntent(lookup(vars)); err == nil || strings.Contains(err.Error(), bad) {
			t.Fatal("accepted or printed non-numeric input")
		}
	}
	vars["RIMOKON_E2E_NETFLIX_MOVIE"] = "814111000001"
	intent, err := ParseIntent(lookup(vars))
	check(t, err)
	var out, diag bytes.Buffer
	check(t, RunDirected(context.Background(), intent, f.sources, f.parent, &out, &diag))
	includes(t, out.String(), "PASS netflix_movie")
	includes(t, diag.String(), "Check the title on screen")
	if strings.Contains(out.String()+diag.String(), "814111000001") {
		t.Fatal("the journey logged the owner's movie")
	}
	var sent []string
	for _, app := range f.tv.State().Launches {
		if app.ID == "netflix" {
			sent = append(sent, app.ContentID)
		}
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "814111000001") {
		t.Fatalf("wrong title, or launched twice: %v", sent)
	}
}

func TestSavedMovieCheckIsNotPartOfOrdinaryTVPermission(t *testing.T) {
	r := &runner{}
	r.intent.generic = true
	for _, args := range [][]string{{"shows", "add", "checkfilm", "--kind", "movie"}, {"show", "checkfilm"}} {
		if allowedArgs(r, args) {
			t.Fatal("a generic run may not launch personal titles")
		}
	}
}
