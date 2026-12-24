//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func journeysNamed(t *testing.T, list []journey, names ...string) []journey {
	t.Helper()
	var chosen []journey
	for _, name := range names {
		i := slices.IndexFunc(list, func(j journey) bool { return j.name == name })
		if i < 0 {
			t.Fatalf("no journey %s", name)
		}
		chosen = append(chosen, list[i])
	}
	return chosen
}

func TestNewJourneysOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	cases := journeysNamed(t, directedJourneys, "sleep_timer_set_and_cancel", "key_presses", "notify_in_arabic",
		"private_input_stays_out_of_the_log", "cast_a_file_and_stop", "cast_right_after_wake_on_lan")
	if err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	for _, j := range cases {
		includes(t, out.String(), "PASS "+j.name+"\n")
	}
	got := f.tv.State()
	if !slices.Contains(got.Toasts, arabicNotice) {
		t.Fatalf("the TV didn't show the Arabic notice: %q", got.Toasts)
	}
	includes(t, strings.Join(got.Keys, " "), "RIGHT RIGHT LEFT LEFT")
	launches, err := json.Marshal(got.Launches)
	check(t, err)
	if !regexp.MustCompile(`zqx[0-9]{9}`).Match(launches) {
		t.Fatalf("the search on stdin didn't reach the TV: %s", launches)
	}
	f.verify(t, before)
}

func TestGenericScreenshotJourneysOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	values := genericIntentEnv(f.tv.Host(), f.intent.artifact)
	values["RIMOKON_E2E_SCREENSHOT"] = "1"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	var out, diag bytes.Buffer
	cases := journeysNamed(t, genericJourneys, "notify_in_arabic", "key_presses", "peek_then_ctrl_c")
	if err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	for _, j := range cases {
		includes(t, out.String(), "PASS "+j.name+"\n")
	}
	includes(t, diag.String(), "e2e: saved a screenshot of the Arabic notice")
	includes(t, diag.String(), "e2e: tv key RIGHT RIGHT: the screen")
	// The notice, the keys before and after, and at least two of peek's frames.
	if shots := f.tv.State().Shots - before.Shots; shots < 5 {
		t.Fatalf("%d screenshots, want at least 5", shots)
	}
	f.verify(t, before)
}

func TestNotifyInArabicFailsWhenTheTVRefuses(t *testing.T) {
	f := setupFake(t)
	check(t, f.tv.Set(map[string]any{"errors": map[string]any{"ssap://system.notifications/createToast": "500 fixture refused"}}))
	before := f.tv.State()
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, journeysNamed(t, directedJourneys, "notify_in_arabic"))
	if err == nil {
		t.Fatal("a refused notice passed")
	}
	includes(t, out.String(), "FAIL notify_in_arabic\n")
	f.verify(t, before)
}

func TestPrivateInputFindsTheSearchInTheLog(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	const marker = "zqx000000001"
	cases := []journey{{"private_input_stays_out_of_the_log", func(ctx context.Context, r *runner, _ io.Writer) error {
		dir := filepath.Join(r.root, "state", "beam")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "beam.log"), []byte("fixture line with "+marker+"\n"), 0o600); err != nil {
			return err
		}
		return privateInputStaysOut(ctx, r, marker)
	}}}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases)
	if err == nil || !strings.Contains(err.Error(), "lines have the search given on stdin") {
		t.Fatalf("the search in the log wasn't found: %v", err)
	}
	f.verify(t, before)
}

func TestLogHasNo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "beam.log")
	if err := logHasNo(path, "zqx1"); err == nil || !strings.Contains(err.Error(), "wasn't written") {
		t.Fatalf("a missing log passed: %v", err)
	}
	check(t, os.WriteFile(path, nil, 0o600))
	if err := logHasNo(path, "zqx1"); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("an empty log passed: %v", err)
	}
	check(t, os.WriteFile(path, []byte("a\nb zqx1 c\nd\n"), 0o600))
	if err := logHasNo(path, "zqx1"); err == nil || !strings.Contains(err.Error(), "1 of beam.log's 3 lines") {
		t.Fatalf("the marker wasn't found: %v", err)
	}
	check(t, os.WriteFile(path, []byte("a\nb\n"), 0o600))
	check(t, logHasNo(path, "zqx1"))
}

func TestSleepTimerChecks(t *testing.T) {
	in := func(n int) *int { return &n }
	on := statusSnapshot{}
	on.Reachable, on.Power = true, "Active"
	armed := on
	armed.SleepIn = in(119)
	check(t, sleepArmed(armed, 120))
	for _, bad := range []*int{nil, in(0), in(121)} {
		s := on
		s.SleepIn = bad
		if sleepArmed(s, 120) == nil {
			t.Fatalf("a timer due in %v passed", bad)
		}
	}
	check(t, sleepCancelled(on))
	if sleepCancelled(armed) == nil {
		t.Fatal("a timer still set passed")
	}
	off := on
	off.Power = "Active Standby"
	if sleepCancelled(off) == nil {
		t.Fatal("a TV that went off passed")
	}
}

func TestEndedByInterrupt(t *testing.T) {
	check(t, endedByInterrupt(-int(syscall.SIGINT)))
	for code, want := range map[int]string{130: "a script running it would go on", 0: "exit 0", -int(syscall.SIGKILL): "exit -9"} {
		if err := endedByInterrupt(code); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("exit %d: %v, want %q", code, err, want)
		}
	}
}

func TestNewJourneysAllowlist(t *testing.T) {
	r := &runner{root: "/private/scratch"}
	r.selection.TV.Name = "living"
	for _, args := range [][]string{
		{"seek", "30"}, {"seek", "+10"}, {"seek", "-5"}, {"tv", "notify", arabicNotice},
		{"tv", "key", "RIGHT", "RIGHT"}, {"tv", "key", "LEFT", "LEFT"}, {"youtube", "search", "--on-tv", "--stdin"},
		{"cast", "/private/scratch/Videos/beam-e2e-long.mp4"},
		{"cast", "/private/scratch/Videos/beam-e2e-long.mp4", "/private/scratch/Videos/beam-e2e-long-b.mp4"},
		{"cast", "next"}, {"cast", "prev"}, {"cast", "jump", "1"},
		{"cast", "pause"}, {"cast", "resume"}, {"cast", "resync"},
		{"cast", "/private/scratch/Videos/beam-e2e-long.mp4", "--to", "living"},
		{"tv", "vol"}, {"tv", "input", "hdmi_2"}, {"tv", "input", "HDMI_2"},
	} {
		if !allowedArgs(r, args) {
			t.Fatalf("refused journey command %q", args)
		}
	}
	same(t, allowedArgs(r, []string{"tv", "off", "--in", "2m"}), runtime.GOOS == "linux")
	for _, args := range [][]string{
		{"seek", "100"}, {"tv", "off", "--in", "1m"}, {"peek", "1"}, {"peek"}, {"tv", "pause"}, {"tv", "play"}, {"tv", "youtube", publicYouTubeID}, {"tv", "input", "hdmi_0"}, {"tv", "vol", "20"},
		{"cast", publicShortLink}, {"cast", public4KLink}, {"youtube", publicYouTubeID},
		{"tv", "shot", "/private/scratch/shots/notify-arabic.png"}, {"tv", "notify", "another notice"},
		{"youtube", "search", "--stdin"}, {"type", "--stdin"}, {"cast", "jump", "2"},
		{"cast", "/private/scratch/Videos/beam-e2e-long-b.mp4", "/private/scratch/Videos/beam-e2e-long.mp4"},
		{"cast", "/private/scratch/Videos/beam-e2e-long.mp4", "/elsewhere/beam-e2e-long-b.mp4"},
		{"cast", "/elsewhere/beam-e2e-long.mp4", "--to", "living"}, {"cast", "/private/scratch/Videos/beam-e2e-long.mp4", "--to", "bedroom"},
		{"cast", "/private/scratch/Videos/beam-e2e-long.mp4", "--all"},
	} {
		if allowedArgs(r, args) {
			t.Fatalf("accepted %q without its opt-in", args)
		}
	}
	values := genericIntentEnv("127.80.1.20", "/staged/beam")
	values["RIMOKON_E2E_SCREENSHOT"], values["RIMOKON_E2E_PUBLIC_YOUTUBE"] = "1", "1"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	r.intent = intent
	for _, args := range [][]string{
		{"peek", "1"}, {"tv", "shot", "/private/scratch/shots/notify-arabic.png"}, {"tv", "shot", "/private/scratch/shots/keys-after.png"},
		{"cast", publicShortLink}, {"youtube", publicYouTubeID}, {"tv", "youtube", publicYouTubeID}, {"tv", "pause"}, {"tv", "play"},
	} {
		if !allowedArgs(r, args) {
			t.Fatalf("refused opted-in command %q", args)
		}
	}
	for _, args := range [][]string{{"cast", public4KLink}, {"tv", "shot", "/private/scratch/shots/other.png"}, {"tv", "shot", "/elsewhere/shots/keys-after.png"}} {
		if allowedArgs(r, args) {
			t.Fatalf("accepted %q", args)
		}
	}
	same(t, optionalPublicDomain(r, []string{"cast", publicShortLink}), publicLinkDomains)
	values["RIMOKON_E2E_4K"] = "1"
	intent, err = ParseIntent(lookup(values))
	check(t, err)
	r.intent = intent
	same(t, allowedArgs(r, []string{"cast", public4KLink}), true)
	delete(values, "RIMOKON_E2E_PUBLIC_YOUTUBE")
	if _, err = ParseIntent(lookup(values)); err == nil || !strings.Contains(err.Error(), "RIMOKON_E2E_PUBLIC_YOUTUBE") {
		t.Fatalf("RIMOKON_E2E_4K without the public opt-in: %v", err)
	}
}

func TestSoundRightAfterWakeOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	cases := journeysNamed(t, directedJourneys, "sound_right_after_wake_on_lan")
	if err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "PASS sound_right_after_wake_on_lan\n")
	f.verify(t, before)
}

// #628: with Quick Start+, an LG that's off stays reachable in Active
// Standby and reports its app as "?". The power journeys read its status
// all along, and their clean-ups wake it (power_on_with_wake_on_lan is the
// first one again).
func TestPowerJourneysFromActiveStandby(t *testing.T) {
	for _, name := range []string{"power_off_then_status_and_pipe_say_off", "sound_right_after_wake_on_lan", "cast_right_after_wake_on_lan"} {
		t.Run(name, func(t *testing.T) {
			f := setupFake(t)
			check(t, f.tv.Set(map[string]any{"quick_start": true}))
			before := f.tv.State()
			var out, diag bytes.Buffer
			err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, journeysNamed(t, directedJourneys, name))
			if err != nil {
				t.Fatalf("%v (the TV is left %s)\n%s\n%s", err, f.tv.State().Power, out.String(), diag.String())
			}
			includes(t, out.String(), "PASS "+name+"\n")
			f.verify(t, before)
		})
	}
}

// #628: a journey that fails with the TV in Active Standby, on another app
// than the saved one: its clean-up wakes the TV and puts the app back, and
// the next journey runs.
func TestCleanupWakesActiveStandbyAndRelaunchesTheApp(t *testing.T) {
	f := setupFake(t)
	check(t, f.tv.Set(map[string]any{"quick_start": true}))
	before := f.tv.State()
	var out, diag bytes.Buffer
	leaves := journey{"leaves_it_in_standby", func(ctx context.Context, r *runner, _ io.Writer) error {
		if err := f.tv.Set(map[string]any{"app": browserApp}); err != nil {
			return err
		}
		if err := r.Run(ctx, "off"); err != nil {
			return err
		}
		if power := f.tv.State().Power; power != "Active Standby" {
			return fmt.Errorf("fixture: off left it %q", power)
		}
		return errors.New("fixture: failed in standby")
	}}
	next := journey{"next", func(context.Context, *runner, io.Writer) error { return nil }}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{leaves, next})
	if err == nil || !strings.Contains(err.Error(), "fixture: failed in standby") || strings.Contains(err.Error(), "cleanup") {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "FAIL leaves_it_in_standby\n")
	includes(t, out.String(), "PASS next\n")
	f.verify(t, before)
}

// #479: an LG that refuses volume and mute just after it wakes (error 19).
// One refusal is allowed, as long as it's said in a line; two fail.
func TestSoundRightAfterWakeRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refused map[string]any
		pass    bool
	}{
		{"volume refused", map[string]any{"ssap://audio/setVolume": "19 fixture: invalid parameters"}, true},
		{"volume and mute refused", map[string]any{"ssap://audio/setVolume": "19 fixture: invalid parameters", "ssap://audio/setMute": "19 fixture: invalid parameters"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupFake(t)
			before := f.tv.State()
			var out, diag bytes.Buffer
			refuse := journey{"sound_right_after_wake_on_lan", func(ctx context.Context, r *runner, w io.Writer) error {
				// Only once the TV is off, so that the run's restoration isn't refused too.
				return soundRightAfterWakeWith(ctx, r, w, func() error { return f.tv.Set(map[string]any{"errors": tc.refused}) },
					func() error { return f.tv.Set(map[string]any{"errors": map[string]any{}}) })
			}}
			err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{refuse})
			if tc.pass {
				if err != nil {
					t.Fatalf("one refusal failed the journey: %v\n%s", err, diag.String())
				}
				includes(t, diag.String(), "e2e: one command failed right after the wake: beam vol ")
			} else if err == nil || !strings.Contains(err.Error(), "#479") {
				t.Fatalf("two refusals: %v\n%s", err, out.String())
			}
			f.verify(t, before)
		})
	}
}

// On a real LG that's off, beam tv vol fails after the driver's 14 s
// connect wait (#611's real run: 15 s), once, saying what to do.
func TestOffVolFailure(t *testing.T) {
	said := "TV at <selected LG> not reachable (no answer in 14 s). Is it on? Try: rimokon on\n"
	check(t, offVolFailure(Result{Code: 1, Err: said}, 15*time.Second))
	for _, tc := range []struct {
		name   string
		result Result
		took   time.Duration
		want   string
	}{
		{"a retry loop", Result{Code: 1, Err: said}, 26 * time.Second, "took 26s"},
		{"said twice", Result{Code: 1, Err: said + said}, 15 * time.Second, "2 times: does it retry"},
		{"another message", Result{Code: 1, Err: "TV at <selected LG> not reachable\n"}, 2 * time.Second, "Is it on? Try: rimokon on"},
		{"it succeeded", Result{Code: 0, Out: "volume: 12\n"}, time.Second, "exited 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := offVolFailure(tc.result, tc.took); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a failure with %q", err, tc.want)
			}
		})
	}
}

// The README's journey counts are the lists' (#611's review found one
// wrong).
func TestReadmeJourneyCounts(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "..", "cmd", "rimokon-e2e-real", "README.md"))
	check(t, err)
	for mode, list := range map[string][]journey{"Directed LG": directedJourneys, "Directed Sonos": directedSpeakerJourneys, "Generic LG": genericJourneys} {
		includes(t, string(text), fmt.Sprintf("| %s, %d journeys |", mode, len(list)))
	}
}

// A real sleep timer turns the TV off when it fires, even if the run stalls
// before cancelling it: a generic run sets one only when it may wake the TV.
func TestSleepTimerNeedsWakeToSet(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the journey sets a timer on Linux only")
	}
	f := setupFake(t)
	before := f.tv.State()
	intent, err := ParseIntent(lookup(genericIntentEnv(f.tv.Host(), f.intent.artifact)))
	check(t, err)
	var out, diag bytes.Buffer
	if err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, journeysNamed(t, genericJourneys, "sleep_timer_set_and_cancel")); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "SKIP sleep_timer_set_and_cancel: no timer was set before, and none is set now, as a stalled run would leave the TV off: real LG power journeys require RIMOKON_E2E_WOL=1")
	f.verify(t, before)
}

// The skip says why the timer isn't set: no leave to wake, or no MAC to wake by.
func TestSleepTimerSkipReason(t *testing.T) {
	r := &runner{intent: Intent{generic: true}}
	if err := sleepTimerAllowed(r); err == nil || !strings.Contains(err.Error(), "require RIMOKON_E2E_WOL=1") {
		t.Fatalf("without wake: %v", err)
	}
	r.intent.wake = true
	err := sleepTimerAllowed(r)
	if err == nil || strings.Contains(err.Error(), "RIMOKON_E2E_WOL") || !strings.Contains(err.Error(), "MAC isn't saved") {
		t.Fatalf("with wake and no MAC: %v", err)
	}
	r.selection.TV.MAC = "02:00:00:00:00:20"
	check(t, sleepTimerAllowed(r))
}
