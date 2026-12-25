//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

const syntheticOptIn = "RIMOKON_E2E_REAL_TEST_SIM"
const signalChildName = "rimokon-e2e-real-signal-child"

// realWaits are standbyWait and followFor as a real run has them, before
// TestMain shortens them.
var realWaits [2]time.Duration

func TestMain(m *testing.M) {
	if isMPVStandIn(os.Args) {
		os.Exit(mpvStandIn(os.Args, os.Getenv))
	}
	if IsWatchdog(os.Args) {
		if err := WatchdogMain(os.Args, os.Getenv, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if isDryProfileChild(os.Args) {
		os.Exit(dryProfileChild(os.Args, os.Getenv, os.Stderr))
	}
	if filepath.Base(os.Args[0]) == signalChildName {
		os.Exit(signalFixtureChild())
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	// The simulator journeys wait less than a real TV needs: CI runs them
	// all, twice, under -race, in the e2e job's 15 minutes. The fixture
	// tests keep their own clock. TestRealRunWaits checks the real ones.
	realWaits = [2]time.Duration{standbyWait, followFor}
	standbyWait, followFor = time.Second, 5*time.Second
	if os.Getenv(syntheticOptIn) == "1" {
		os.Setenv("RIMOKON_E2E_SIM", "1")
		contract.Main(m, nil)
		return
	}
	os.Exit(m.Run())
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
func includes(t *testing.T, text, part string) {
	t.Helper()
	if !strings.Contains(text, part) {
		t.Fatalf("%q does not contain %q", text, part)
	}
}
func lookup(values map[string]string) Lookup { return func(name string) string { return values[name] } }

func fakeIntentEnv(host, beam string) map[string]string {
	return map[string]string{"RIMOKON_E2E_REAL": "1", "RIMOKON_E2E_WOL": "1", "RIMOKON_E2E_HOST": host, "RIMOKON_E2E_BEAM": beam, "RIMOKON_CONTRACT_STRICT": "1"}
}

func TestDirectedDefaultRefusesBeforeLookingAtSourcePaths(t *testing.T) {
	var lookedAt []string
	get := func(name string) string { lookedAt = append(lookedAt, name); return "" }
	var out bytes.Buffer
	code := mainWithRun([]string{"rimokon-e2e-real"}, get, strings.NewReader(""), &out, &out,
		func(context.Context, Intent, Sources, string, io.Writer, io.Writer) error {
			t.Fatal("runner called without opt-in")
			return nil
		})
	same(t, code, 2)
	same(t, lookedAt, []string{"RIMOKON_E2E_REAL"})
	includes(t, out.String(), "set RIMOKON_E2E_REAL=1 and RIMOKON_E2E_WOL=1")
}

func TestDirectedIntentGates(t *testing.T) {
	valid := fakeIntentEnv("127.80.1.20", "/staged/beam")
	intent, err := ParseIntent(lookup(valid))
	check(t, err)
	same(t, intent.valid, true)
	same(t, intent.lateBoot, time.Minute)
	valid["RIMOKON_E2E_LATE_BOOT"] = "75"
	custom, err := ParseIntent(lookup(valid))
	check(t, err)
	same(t, custom.lateBoot, 75*time.Second)
	delete(valid, "RIMOKON_E2E_LATE_BOOT")
	for _, tc := range []struct{ key, value string }{
		{"RIMOKON_E2E_REAL", "0"}, {"RIMOKON_E2E_WOL", "0"}, {"RIMOKON_E2E_SPEAKER", "den"}, {"RIMOKON_E2E_NETNS", "1"},
		{"RIMOKON_E2E_SIM", "1"}, {"CI", "true"}, {"GITHUB_ACTIONS", "true"}, {"RIMOKON_E2E_HOST", " "},
		{"RIMOKON_E2E_HOST", "LGwebOSTV.local"}, {"RIMOKON_E2E_HOST", "::1"}, {"RIMOKON_E2E_HOST", "0.0.0.0"},
		{"RIMOKON_E2E_HOST", "224.0.0.1"}, {"RIMOKON_E2E_HOST", "255.255.255.255"}, {"RIMOKON_E2E_BEAM", "beam"},
		{"RIMOKON_E2E_LATE_BOOT", "bad"}, {"RIMOKON_E2E_LATE_BOOT", "0"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			get := func(name string) string {
				if name == tc.key {
					return tc.value
				}
				return valid[name]
			}
			if got, err := ParseIntent(get); err == nil || got.valid {
				t.Fatalf("unsafe invocation accepted: %s", tc.key)
			}
		})
	}
}

func TestDirectedRejectsWrongArtifactBeforeScratchOrSources(t *testing.T) {
	parent := t.TempDir()
	fake := filepath.Join(parent, "beam")
	check(t, os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	for _, artifact := range []string{fake, mustExecutable(t)} {
		intent, err := ParseIntent(lookup(fakeIntentEnv("127.80.1.20", artifact)))
		check(t, err)
		_, err = prepare(context.Background(), intent, Sources{filepath.Join(parent, "nonexistent"), filepath.Join(parent, "nonexistent", "learned")}, parent)
		if err == nil {
			t.Fatal("accepted a wrong staged binary")
		}
		includes(t, err.Error(), "RIMOKON_E2E_BEAM must")
		entries, err := os.ReadDir(parent)
		check(t, err)
		same(t, len(entries), 1)
	}
}

func mustExecutable(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	check(t, err)
	return self
}

func TestScratchWatchdogRefusesWrongMarker(t *testing.T) {
	root := filepath.Join(t.TempDir(), scratchPrefix+"synthetic")
	check(t, os.Mkdir(root, 0o700))
	check(t, os.WriteFile(filepath.Join(root, ownerMarker), []byte("fixture"), 0o600))
	err := WatchdogMain([]string{watchdogName, root}, lookup(map[string]string{watchdogToken: "wrong"}), strings.NewReader(""), io.Discard)
	if err == nil {
		t.Fatal("watchdog accepted a wrong marker")
	}
	if _, err = os.Stat(root); err != nil {
		t.Fatal("watchdog deleted an unregistered directory")
	}
}

func TestScratchWatchdogStartRejectsUnregisteredDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), scratchPrefix+"synthetic")
	check(t, os.Mkdir(root, 0o700))
	root, err := filepath.EvalSymlinks(root)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(root, ownerMarker), []byte("fixture"), 0o600))
	w, err := contract.StartScratchWatchdog(mustExecutable(t), watchdogName, root, []string{
		watchdogToken + "=wrong", "PATH=/usr/bin:/bin", "HOME=/nonexistent",
	})
	if err == nil {
		w.Finish()
		t.Fatal("scratch watchdog start accepted a child that refused its directory")
	}
	includes(t, err.Error(), "scratch watchdog did not confirm readiness")
	_, err = os.Stat(root)
	check(t, err)
}

// The Nix check environment supplies tools through its store PATH.
// Resolve the named fixture program before starting a child with its
// private environment.
func fixtureTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	check(t, err)
	path, err = filepath.Abs(path)
	check(t, err)
	return path
}

func TestScratchWatchdogReadinessAndCleanup(t *testing.T) {
	parent := t.TempDir()
	root, w, err := newScratch(parent)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(root, "fake-key"), []byte("fixture"), 0o600))
	check(t, w.Finish())
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("watchdog did not remove its own scratch")
	}
	// A caller cannot substitute a different executable for the watcher.
	if w, err = contract.StartScratchWatchdog(fixtureTool(t, "true"), watchdogName, parent, nil); err == nil {
		w.Finish()
		t.Fatal("watchdog started a different executable")
	}
	includes(t, err.Error(), "scratch watchdog executable is not this executable")
}

func TestProcessCancellationAndGroupStop(t *testing.T) {
	root, w, err := newScratch(t.TempDir())
	check(t, err)
	t.Cleanup(func() { check(t, w.Finish()) })
	set := newProcessSet(root, w)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := []string{"HOME=" + root, "PATH="}
	shell, touch, sleep := fixtureTool(t, "sh"), fixtureTool(t, "touch"), fixtureTool(t, "sleep")
	// The delayed marker belongs to a descendant of the group leader.
	// Killing only that leader must not make this test pass.
	p, err := set.start(ctx, []string{shell, "-ec", `("$1" "$HOME/started"; "$2" 3; "$1" "$HOME/late") & wait`, "fixture", touch, sleep}, env, childIO{})
	check(t, err)
	check(t, waitFor(ctx, 5*time.Second, "the group to start", func(context.Context) (bool, error) {
		_, err := os.Stat(filepath.Join(root, "started"))
		if err != nil && p.isEnded() {
			stderr, _ := p.stderr.text()
			return false, fmt.Errorf("fixture group ended before its marker: %s", stderr)
		}
		return err == nil, nil
	}))
	cancel()
	if _, err = set.start(ctx, []string{fixtureTool(t, "true")}, env, childIO{}); !errors.Is(err, context.Canceled) {
		t.Fatal("a canceled journey started another command")
	}
	check(t, set.stopAll())
	if !p.isEnded() {
		t.Fatal("stopped group still running")
	}
	timer := time.NewTimer(4 * time.Second)
	<-timer.C
	if _, err = os.Stat(filepath.Join(root, "late")); !os.IsNotExist(err) {
		t.Fatal("a cut-short child acted after the stop pass")
	}
}

func requireSynthetic(t *testing.T) {
	t.Helper()
	if os.Getenv(syntheticOptIn) != "1" {
		t.Skip("the directed runner's integration tests require the explicit synthetic opt-in")
	}
	if !contract.E2ENetwork() {
		t.Fatal("the synthetic directed runner has no verified private loopback network")
	}
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
}

type fakeSetup struct {
	name                  string
	h                     *contract.Home
	tv, other             *lg.Sim
	otherBefore           lg.State
	speaker               *sonos.Sim
	speakerBefore         sonos.State
	intent                Intent
	sources               Sources
	parent                string
	configBytes, keyBytes []byte
}

// fakeLoad is how the fake TVs load a video: as a real LG does, a stale PLAYING, STOPPED,
// TRANSITIONING with and without a duration, slow replies; so the journeys catch a cast status
// that says playing before the TV does, or stands still after a move (#625, #629). At twice its
// pace, as the journeys load many videos, and the package's tests run near go test's 10 min;
// TestDirectedCastQueueOnFakeDevices has the real one's.
var fakeLoad = lg.RealLoad().Scaled(0.5)

// fakeWakeDelay is how long after a wake a fake TV's DLNA player answers.
var fakeWakeDelay time.Duration

func fakeTV(t *testing.T, wol bool, load lg.Load, fault string) *lg.Sim {
	t.Helper()
	s, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, DLNAWakeDelay: fakeWakeDelay, WOL: wol, LoadTransition: load, PlayFault: fault})
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	return s
}

func testTV(name, host, mac, speaker string) string {
	text := fmt.Sprintf("[tv.%s]\nkind = 'lg'\nhost = %q\n", name, host)
	if mac != "" {
		text += fmt.Sprintf("mac = %q\n", mac)
	}
	if speaker != "" {
		text += fmt.Sprintf("speaker = %q\n", speaker)
	}
	return text
}

func testProfile(name, host, mac, speaker string) string {
	return fmt.Sprintf("default = %q\n", name) + testTV(name, host, mac, speaker)
}

func testSonos(name, host string) string {
	return fmt.Sprintf("[speaker.%s]\nkind = 'sonos'\nhost = %q\n", name, host)
}

func setupFake(t *testing.T) *fakeSetup {
	t.Helper()
	return setupFakeNamed(t, "living")
}

func setupFakeNamed(t *testing.T, name string) *fakeSetup {
	t.Helper()
	return setupFakeLoading(t, name, fakeLoad)
}

// setupFakeLoading is setupFakeNamed with TVs that load a video as load says.
func setupFakeLoading(t *testing.T, name string, load lg.Load) *fakeSetup {
	t.Helper()
	return setupFakePlaying(t, name, load, "")
}

// setupFakePlaying is setupFakeLoading with TVs that do this with a Play (lg.Options.PlayFault).
func setupFakePlaying(t *testing.T, name string, load lg.Load, fault string) *fakeSetup {
	t.Helper()
	requireSynthetic(t)
	h := contract.New(t)
	tv, other := fakeTV(t, true, load, fault), fakeTV(t, false, load, fault)
	check(t, other.Set(map[string]any{"volume": 33}))
	speaker, err := sonos.Start(sonos.Options{Host: contract.Loopback(t, sonos.DefaultPort), Name: "Den"})
	check(t, err)
	t.Cleanup(func() { check(t, speaker.Close()) })
	h.ConfigTOML(testProfile(name, tv.Host(), lg.DefaultMAC, ""))
	// This is the only fixture provisioning command, through the old
	// contract seal, in the verified network.
	result := h.Beam("tv", "pair")
	if result.Code != 0 {
		t.Fatalf("pairing the fake selected LG: %d %s", result.Code, result.Err)
	}
	check(t, tv.Set(map[string]any{"clear": true}))
	// The directed runner must copy only living even if the synthetic
	// saved profile had a linked speaker and another TV.
	h.ConfigTOML(testProfile(name, tv.Host(), lg.DefaultMAC, "den") + testTV("bedroom", other.Host(), "", "") + testSonos("den", speaker.Host()))
	intent, err := ParseIntent(lookup(fakeIntentEnv(tv.Host(), h.Path("install/bin/beam"))))
	check(t, err)
	configDir := h.Path("config/beam")
	configBytes, err := os.ReadFile(filepath.Join(configDir, "config.toml"))
	check(t, err)
	keyBytes, err := os.ReadFile(filepath.Join(configDir, "keys", name+".lg-client-key"))
	check(t, err)
	// Keep the real cast service's Unix control socket within the sockaddr
	// path limit, just as the manual runner chooses a short scratch parent.
	parent, err := os.MkdirTemp(filepath.Dir(h.Dir), "real-")
	check(t, err)
	t.Cleanup(func() { check(t, os.RemoveAll(parent)) })
	return &fakeSetup{name: name, h: h, tv: tv, other: other, otherBefore: other.State(), speaker: speaker, speakerBefore: speaker.State(), intent: intent,
		sources: Sources{configDir, h.Path("state/beam/learned")}, parent: parent, configBytes: configBytes, keyBytes: keyBytes}
}

func (f *fakeSetup) verify(t *testing.T, before lg.State) {
	t.Helper()
	got := f.tv.State()
	same(t, got.Power, before.Power)
	same(t, got.Volume, before.Volume)
	same(t, got.Muted, before.Muted)
	same(t, got.App, before.App)
	same(t, f.other.State(), f.otherBefore)
	same(t, f.speaker.State(), f.speakerBefore)
	gotConfig, err := os.ReadFile(filepath.Join(f.sources.ConfigDir, "config.toml"))
	check(t, err)
	same(t, gotConfig, f.configBytes)
	gotKey, err := os.ReadFile(filepath.Join(f.sources.ConfigDir, "keys", f.name+".lg-client-key"))
	check(t, err)
	same(t, gotKey, f.keyBytes)
	entries, err := os.ReadDir(f.parent)
	check(t, err)
	same(t, len(entries), 0)
}

func TestDirectedAcceptanceAllJourneysOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diagnostic bytes.Buffer
	err := RunDirected(context.Background(), f.intent, f.sources, f.parent, &out, &diagnostic)
	if err != nil {
		t.Fatalf("directed acceptance: %v\n%s\n%s", err, out.String(), diagnostic.String())
	}
	same(t, strings.Count(out.String(), "PASS "), 23)
	includes(t, out.String(), "PASS cast_a_queue_next_jump_and_prev")
	includes(t, out.String(), "summary: 22 passed, 0 failed, 0 skipped\n")
	if strings.Contains(out.String(), "SKIP ") {
		t.Fatalf("unexpected fake-device skip: %s", out.String())
	}
	includes(t, diagnostic.String(), "e2e: beam mute took ")
	includes(t, diagnostic.String(), "e2e: beam unmute took ")
	f.verify(t, before)
}

// A failed journey is put right, then the rest run, as go test does: the
// summary lists the failures and the run fails (#611).
func TestDirectedJourneyFailureRestoresAndGoesOn(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	failure := errors.New("fixture journey failed")
	later := false
	cases := []journey{
		{"fails", func(ctx context.Context, r *runner, _ io.Writer) error {
			if err := r.Run(ctx, "vol", "42"); err != nil {
				return err
			}
			if err := r.Run(ctx, "mute"); err != nil {
				return err
			}
			return failure
		}},
		{"runs_after_the_failure", func(ctx context.Context, r *runner, _ io.Writer) error {
			later = true
			// The failed journey's changes were put back before this one.
			tv, err := r.status(ctx)
			if err != nil {
				return err
			}
			return expect(*tv.Volume == before.Volume && *tv.Muted == before.Muted, "the failed journey's volume and mute weren't put back")
		}},
		{"skips", func(context.Context, *runner, io.Writer) error { return skipped{"fixture skip"} }},
		{"fails_too", func(context.Context, *runner, io.Writer) error { return errors.New("second fixture failure") }},
	}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases)
	if !errors.Is(err, failure) {
		t.Fatalf("expected the journey failure, after restoration: %v, %s", err, diag.String())
	}
	includes(t, err.Error(), "fails_too: second fixture failure")
	same(t, later, true)
	for _, line := range []string{"FAIL fails\n", "PASS runs_after_the_failure\n", "SKIP skips: fixture skip\n", "FAIL fails_too\n",
		"summary: 1 passed, 2 failed, 1 skipped\nfailed: fails, fails_too\n"} {
		includes(t, out.String(), line)
	}
	includes(t, diag.String(), "e2e: fails: fixture journey failed")
	f.verify(t, before)
}

// A journey whose clean-up fails, here by running the removed lgtv
// tool, stops the run: the TV may not be as it was.
func TestDirectedFailedCleanupStops(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	later := false
	cases := []journey{
		{"breaks_cleanup", func(_ context.Context, r *runner, _ io.Writer) error {
			return os.WriteFile(filepath.Join(r.root, "legacy-lgtv-ran"), nil, 0o600)
		}},
		{"must_not_run", func(context.Context, *runner, io.Writer) error { later = true; return nil }},
	}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases)
	if err == nil {
		t.Fatal("a failed clean-up didn't stop the run")
	}
	includes(t, err.Error(), "breaks_cleanup cleanup")
	same(t, later, false)
	includes(t, out.String(), "FAIL breaks_cleanup\n")
	includes(t, out.String(), "summary: 0 passed, 1 failed, 0 skipped, 1 not run: stopped, as the TV couldn't be checked or put back after breaks_cleanup\n")
	if strings.Contains(out.String(), "RUN must_not_run") {
		t.Fatal("a journey ran after a failed clean-up")
	}
	f.verify(t, before)
}

func TestDirectedProfileChangeRefusesOtherFakeTV(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	cases := []journey{{"changed_profile", func(ctx context.Context, r *runner, _ io.Writer) error {
		text := testProfile("living", f.other.Host(), lg.DefaultMAC, "")
		if err := config.WritePrivate(filepath.Join(r.root, "config", "beam", "config.toml"), []byte(text)); err != nil {
			return err
		}
		return r.Run(ctx, "vol", "42")
	}}}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases)
	if err == nil {
		t.Fatal("a changed scratch profile reached a device")
	}
	includes(t, err.Error(), "scratch config must point directly at the selected LG alone")
	f.verify(t, before)
}

func TestDirectedRestoresScreenOffAndInitiallyOff(t *testing.T) {
	for _, power := range []string{"Screen Off", "off", "Active Standby"} {
		t.Run(power, func(t *testing.T) {
			f := setupFake(t)
			if power == "Active Standby" {
				check(t, f.tv.Set(map[string]any{"quick_start": true}))
			}
			check(t, f.tv.Set(map[string]any{"power": power, "volume": 22, "muted": true}))
			before := f.tv.State()
			var out, diag bytes.Buffer
			err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{{"notify", notify}})
			if err != nil {
				t.Fatalf("directed state %s: %v, %s, %s", power, err, out.String(), diag.String())
			}
			f.verify(t, before)
		})
	}
}

func TestDirectedRefusesMissingSavedMACBeforeTouch(t *testing.T) {
	f := setupFake(t)
	f.h.ConfigTOML(testProfile("living", f.tv.Host(), "", ""))
	path := filepath.Join(f.sources.ConfigDir, "config.toml")
	var err error
	f.configBytes, err = os.ReadFile(path)
	check(t, err)
	before := f.tv.State()
	var out, diag bytes.Buffer
	err = RunDirected(context.Background(), f.intent, f.sources, f.parent, &out, &diag)
	if err == nil {
		t.Fatal("missing MAC accepted")
	}
	includes(t, err.Error(), "saved MAC")
	if strings.Contains(out.String(), "RUN ") {
		t.Fatal("a journey ran before the wake guard")
	}
	f.verify(t, before)
}

func TestDirectedCastPortBusyLeavesOtherListenerAlone(t *testing.T) {
	f := setupFake(t)
	listener, err := net.Listen("tcp4", "0.0.0.0:8765")
	check(t, err)
	defer listener.Close()
	before := f.tv.State()
	var out, diag bytes.Buffer
	err = runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{{"cast", castFile}})
	if err != nil {
		t.Fatal(err)
	}
	includes(t, out.String(), "SKIP cast: port 8765")
	conn, err := net.DialTimeout("tcp4", "127.0.0.1:8765", time.Second)
	check(t, err)
	conn.Close()
	f.verify(t, before)
}

// The child inherits the verified parent's private loopback network. The
// synthetic source, binary, and write marker must all be inside that
// parent's private test run. It cannot be used to direct a real TV.
func signalFixtureChild() int {
	own, err := os.Readlink("/proc/self/ns/net")
	if err != nil || own != os.Getenv("TEST_PARENT_NETNS") {
		return 10
	}
	links, err := net.Interfaces()
	if err != nil || len(links) != 1 || links[0].Flags&net.FlagLoopback == 0 {
		return 10
	}
	root := os.Getenv("TEST_FIXTURE_ROOT")
	host := os.Getenv("TEST_FAKE_HOST")
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() || !strings.Contains(filepath.Base(root), "beam-contract-") {
		return 10
	}
	beam, source, parent, marker := os.Getenv("TEST_FAKE_BEAM"), os.Getenv("TEST_FAKE_SOURCE"), os.Getenv("TEST_FAKE_PARENT"), os.Getenv("TEST_READY")
	for _, path := range []string{beam, source, parent, marker} {
		if !filepath.IsAbs(path) || !inside(root, path) {
			return 10
		}
	}
	env := fakeIntentEnv(host, beam)
	if speaker := os.Getenv("TEST_FAKE_SPEAKER"); speaker != "" {
		if speaker != "den" {
			return 10
		}
		env["RIMOKON_E2E_SPEAKER"] = speaker
		delete(env, "RIMOKON_E2E_WOL")
	}
	env["XDG_CONFIG_HOME"] = filepath.Join(source, "config")
	env["XDG_STATE_HOME"] = filepath.Join(source, "state")
	return mainWithRun([]string{"rimokon-e2e-real"}, lookup(env), os.Stdin, os.Stdout, os.Stderr,
		func(ctx context.Context, intent Intent, sources Sources, _ string, out, diagnostic io.Writer) error {
			caseList := []journey{{"interrupted", func(ctx context.Context, r *runner, _ io.Writer) error {
				volume := "42"
				if r.savedSpeaker != nil {
					volume = strconv.Itoa(nearSpeaker(r.savedSpeaker.Volume))
				}
				if err := r.Run(ctx, "vol", volume); err != nil {
					return err
				}
				if err := r.Run(ctx, "mute"); err != nil {
					return err
				}
				script := "touch " + py.ShellQuote(marker) + "\nsleep 4\nexec " + py.ShellQuote(r.beam) + " vol 99"
				p, err := r.procs.start(ctx, []string{"/bin/sh", "-c", script}, environment(r.env), childIO{})
				if err != nil {
					return err
				}
				_, err = p.wait(ctx)
				return err
			}}, {"must_not_run", func(context.Context, *runner, io.Writer) error {
				return errors.New("a later journey ran after the signal")
			}}}
			return runJourneys(ctx, intent, sources, parent, out, diagnostic, caseList)
		})
}

func TestDirectedSignalsStopInFlightAndRestore(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			f := setupFake(t)
			before := f.tv.State()
			root := filepath.Dir(f.h.Dir)
			marker := f.h.Path("ready-to-signal")
			netns, err := os.Readlink("/proc/self/ns/net")
			check(t, err)
			cmd := exec.Command(mustExecutable(t))
			cmd.Args[0] = signalChildName
			cmd.Env = []string{"HOME=" + f.h.Dir, "TMPDIR=" + f.h.Dir, "PATH=" + os.Getenv("PATH"),
				"TEST_PARENT_NETNS=" + netns, "TEST_FIXTURE_ROOT=" + root, "TEST_FAKE_HOST=" + f.tv.Host(),
				"TEST_FAKE_BEAM=" + f.intent.artifact, "TEST_FAKE_SOURCE=" + f.h.Dir, "TEST_FAKE_PARENT=" + f.parent,
				"TEST_READY=" + marker, "GORACE=atexit_sleep_ms=0"}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			check(t, cmd.Start())
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			check(t, waitFor(context.Background(), 20*time.Second, "the interrupted journey to start",
				func(context.Context) (bool, error) { _, err := os.Stat(marker); return err == nil, nil }))
			check(t, cmd.Process.Signal(sig))
			err = cmd.Wait()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != 128+int(sig) {
				t.Fatalf("signal child: %v: %s", err, out.String())
			}
			if strings.Contains(out.String(), "RUN must_not_run") {
				t.Fatal("a later journey ran after restoration")
			}
			includes(t, out.String(), "final restoration completed")
			timer := time.NewTimer(5 * time.Second)
			<-timer.C
			f.verify(t, before)
		})
	}
}

func TestDirectedAllowsExactPowerPipe(t *testing.T) {
	r := &runner{root: "/private/scratch"}
	r.selection.TV.Name = "living"
	if !allowedArgs(r, []string{"tv", "pipe"}) {
		t.Fatal("the directed power journey's exact pipe command is refused")
	}
	if allowedArgs(r, []string{"tv", "pipe", "unrelated"}) {
		t.Fatal("unrelated pipe arguments accepted")
	}
}

func TestDirectedReservedNameStatusArgv(t *testing.T) {
	r := &runner{root: "/private/scratch"}
	r.selection.TV.Name = "off"
	if allowedArgs(r, []string{"off", "status"}) {
		t.Fatal("reserved TV name could run the power command")
	}
	if !allowedArgs(r, []string{"-t", "off", "status"}) {
		t.Fatal("explicit selector for reserved TV name refused")
	}
}

func TestDirectedReservedNameJourney(t *testing.T) {
	f := setupFakeNamed(t, "off")
	before := f.tv.State()
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{{"device_first", deviceFirst}})
	if err != nil {
		t.Fatalf("reserved-name explicit selector failed: %v, %s", err, diag.String())
	}
	f.verify(t, before)
}

func TestDirectedAllowlistRefusesUnrelatedCommands(t *testing.T) {
	r := &runner{root: "/private/scratch"}
	r.selection.TV.Name = "living"
	for _, args := range [][]string{
		{"discover"}, {"setup"}, {"screen"}, {"firewall"}, {"sonos", "play"}, {"tv", "youtube", "video"},
		{"tv", "shot"}, {"devmode", "status"}, {"tv", "off", "--in", "10m"}, {"-t", "bedroom", "vol", "20"},
		{"tv", "app", "--host"}, {"cast", "https://example.com/video"}, {"cast", "/real/video.mp4"},
		{"web", "--host", "0.0.0.0", "--port", "8765"},
	} {
		if allowedArgs(r, args) {
			t.Fatalf("accepted unrelated command %q", args)
		}
	}
	for _, args := range [][]string{{"-t", "liv", "vol", "12"}, {"tv", "screen", "off"}, {"web", "--host", "127.0.0.1", "--port", "8765"}, {"cast", "http://127.0.0.1:54321/beam-e2e-clip.mp4"}} {
		if !allowedArgs(r, args) {
			t.Fatalf("refused directed command %q", args)
		}
	}
}

func TestDirectedCancellationResetsProfileBeforeRestore(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, diag bytes.Buffer
	cases := []journey{{"change_and_cancel", func(ctx context.Context, r *runner, _ io.Writer) error {
		if err := r.Run(ctx, "vol", "42"); err != nil {
			return err
		}
		text := testProfile("living", f.other.Host(), lg.DefaultMAC, "")
		if err := config.WritePrivate(filepath.Join(r.root, "config", "beam", "config.toml"), []byte(text)); err != nil {
			return err
		}
		cancel()
		return ctx.Err()
	}}}
	err := runJourneys(ctx, f.intent, f.sources, f.parent, &out, &diag, cases)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v, %s", err, diag.String())
	}
	includes(t, diag.String(), "final restoration completed")
	f.verify(t, before)
}

func TestDirectedResetRefusesLinkedProfile(t *testing.T) {
	for _, kind := range []string{"file symlink", "directory symlink", "hard link"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			private := filepath.Join(root, "scratch")
			configDir := filepath.Join(private, "config", "beam")
			outside := filepath.Join(root, "other")
			check(t, os.MkdirAll(configDir, 0o700))
			check(t, os.Mkdir(outside, 0o700))
			outsideFile := filepath.Join(outside, "config")
			check(t, os.WriteFile(outsideFile, []byte("unrelated fixture"), 0o600))
			path := filepath.Join(configDir, "config.toml")
			switch kind {
			case "file symlink":
				check(t, os.Symlink(outsideFile, path))
			case "directory symlink":
				check(t, os.Remove(configDir))
				check(t, os.Symlink(outside, configDir))
			case "hard link":
				check(t, os.Link(outsideFile, path))
			}
			r := &runner{root: private}
			r.selection.TV.Name = "living"
			r.selection.TV.Host = "127.80.1.20"
			if err := r.UnlinkSpeaker(); err == nil {
				t.Fatal("the reset accepted a linked profile")
			}
			got, err := os.ReadFile(outsideFile)
			check(t, err)
			same(t, string(got), "unrelated fixture")
		})
	}
}

func TestLinkInterpreterOnlyForEnvPython(t *testing.T) {
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	check(t, os.Mkdir(tools, 0o700))
	dir := filepath.Join(root, "real-tools")
	check(t, os.Mkdir(dir, 0o700))
	interpreter := filepath.Join(dir, "python3.14")
	check(t, os.WriteFile(interpreter, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700))
	check(t, os.Symlink(interpreter, filepath.Join(dir, "python3")))
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		name, header string
		needs        bool
		flags        []string
	}{
		{"native", "standalone executable", false, nil},
		{"opaque env shell wrapper", "#!/usr/bin/env sh\n", false, nil},
		{"opaque env split shell wrapper", "#!/usr/bin/env -S sh -e\n", false, nil},
		{"absolute interpreter", "#!/usr/bin/python3\n", false, nil},
		{"absolute protected isolated", "#!/usr/bin/python3 -IB\n", false, nil},
		{"env split absolute", "#!/usr/bin/env -S /usr/bin/python3\n", false, nil},
		{"env split absolute protected isolated", "#!/usr/bin/env -S /usr/bin/python3 -IB\n", false, nil},
		{"env split absolute protected grouped", "#!/usr/bin/env -S /usr/bin/python3 -IEB\n", false, nil},
		{"absolute warning option", "#!/usr/bin/python3 -Wignore::ImportWarning\n", false, nil},
		{"env interpreter", "#!/usr/bin/env python3\n", true, nil},
		{"env split isolated", "#!/usr/bin/env -S python3 -I\n", true, []string{"-I"}},
		{"env split ignores environment", "#!/usr/bin/env -S python3 -E\n", true, []string{"-E"}},
		{"env split grouped flags", "#!/usr/bin/env -S python3 -IE\n", true, []string{"-IE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &runner{root: root, strict: true, env: map[string]string{}}
			check(t, os.WriteFile(filepath.Join(tools, "yt-dlp"), []byte(tc.header), 0o700))
			link := filepath.Join(tools, "python3")
			if tc.name == "absolute interpreter" {
				r.env["PYTHONDONTWRITEBYTECODE"] = "fixture-prior"
			}
			prior, present := r.env["PYTHONDONTWRITEBYTECODE"]
			cleanup, err := r.linkInterpreter()
			check(t, err)
			cleaned := false
			t.Cleanup(func() {
				if !cleaned {
					check(t, cleanup())
				}
			})
			same(t, r.env["PYTHONDONTWRITEBYTECODE"], "1")
			if tc.needs {
				args := append(append([]string{}, tc.flags...), "fixture-script", "space arg", "--flag")
				output, err := exec.Command(link, args...).CombinedOutput()
				check(t, err)
				same(t, string(output), strings.Join(append([]string{"-B"}, args...), "\n")+"\n")
				info, err := os.Lstat(link)
				check(t, err)
				same(t, info.Mode().IsRegular(), true)
				same(t, info.Mode().Perm(), os.FileMode(0o700))
			} else if _, err = os.Lstat(link); !os.IsNotExist(err) {
				t.Fatal("an unneeded interpreter appeared")
			}
			err = cleanup()
			cleaned = true
			check(t, err)
			value, exists := r.env["PYTHONDONTWRITEBYTECODE"]
			same(t, exists, present)
			same(t, value, prior)
			if _, err = os.Lstat(link); !os.IsNotExist(err) {
				t.Fatal("the link interpreter remained installed")
			}
		})
	}
}

// The queue journey on a TV that loads each video as a real LG does, at its pace (lg.RealLoad):
// cast status follows its clock after each move, cast prev too (#606, #625, #629).
func TestDirectedCastQueueOnFakeDevices(t *testing.T) {
	f := setupFakeLoading(t, "living", lg.RealLoad())
	before := f.tv.State()
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{{"cast_a_queue_next_jump_and_prev", castQueue}})
	if err != nil {
		t.Fatalf("directed queue: %v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "PASS cast_a_queue_next_jump_and_prev\n")
	f.verify(t, before)
}

func TestDirectedCastLocalLinksOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, []journey{{"cast_link", castLink}, {"web_cast", webCast}})
	if err != nil {
		t.Fatalf("directed local links: %v\n%s\n%s", err, out.String(), diag.String())
	}
	same(t, strings.Count(out.String(), "PASS "), 3)
	f.verify(t, before)
}

func TestLinkInterpreterRefusesExecutableFIFO(t *testing.T) {
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	check(t, os.Mkdir(tools, 0o700))
	path := filepath.Join(tools, "yt-dlp")
	check(t, syscall.Mkfifo(path, 0o700))
	r := &runner{root: root, strict: true, env: map[string]string{}}
	done := make(chan error, 1)
	go func() {
		cleanup, err := r.linkInterpreter()
		if err == nil {
			err = cleanup()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("accepted a nonregular yt-dlp")
		}
	case <-time.After(time.Second):
		// Release the planted blocking open so the regression leaves no
		// goroutine or FIFO writer behind, even when the assertion fails.
		writer, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		check(t, err)
		check(t, writer.Close())
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("FIFO read did not unblock after writer cleanup")
		}
		t.Fatal("the yt-dlp header inspection blocked on a nonregular executable")
	}
}

func TestLinkInterpreterRefusesNonregularPython(t *testing.T) {
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	check(t, os.Mkdir(tools, 0o700))
	check(t, os.WriteFile(filepath.Join(tools, "yt-dlp"), []byte("#!/usr/bin/env python3\n"), 0o700))
	dir := filepath.Join(root, "real-tools")
	check(t, os.Mkdir(dir, 0o700))
	check(t, syscall.Mkfifo(filepath.Join(dir, "python3"), 0o700))
	t.Setenv("PATH", dir)
	r := &runner{root: root, strict: true, env: map[string]string{}}
	cleanup, err := r.linkInterpreter()
	if err == nil {
		check(t, cleanup())
		t.Fatal("accepted a nonregular Python interpreter")
	}
}

func TestLinkInterpreterSkipsVersionManagerShim(t *testing.T) {
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	shims := filepath.Join(root, "shims")
	realTools := filepath.Join(root, "bin")
	for _, dir := range []string{tools, shims, realTools} {
		check(t, os.Mkdir(dir, 0o700))
	}
	check(t, os.WriteFile(filepath.Join(tools, "yt-dlp"), []byte("#!/usr/bin/env python3\n"), 0o700))
	manager := filepath.Join(shims, "mise")
	check(t, os.WriteFile(manager, []byte("version manager fixture"), 0o700))
	check(t, os.Symlink(manager, filepath.Join(shims, "python3")))
	interpreter := filepath.Join(realTools, "python3.14")
	check(t, os.WriteFile(interpreter, []byte("python fixture"), 0o700))
	check(t, os.Symlink(interpreter, filepath.Join(realTools, "python3")))
	t.Setenv("PATH", shims+string(os.PathListSeparator)+realTools)
	r := &runner{root: root, strict: true, env: map[string]string{}}
	cleanup, err := r.linkInterpreter()
	check(t, err)
	defer func() { check(t, cleanup()) }()
	wrapper, err := os.ReadFile(filepath.Join(tools, "python3"))
	check(t, err)
	includes(t, string(wrapper), "exec "+py.ShellQuote(interpreter)+` -B "$@"`)
}

func TestLinkInterpreterSkipsInaccessibleExecutable(t *testing.T) {
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	denied := filepath.Join(root, "denied")
	usable := filepath.Join(root, "usable")
	for _, dir := range []string{tools, denied, usable} {
		check(t, os.Mkdir(dir, 0o700))
	}
	check(t, os.WriteFile(filepath.Join(tools, "yt-dlp"), []byte("#!/usr/bin/env python3\n"), 0o700))
	first := filepath.Join(denied, "python3")
	check(t, os.WriteFile(first, []byte("fixture"), 0o001))
	if _, err := exec.LookPath(first); err == nil {
		t.Skip("test user can execute a file with only other execute permission")
	}
	want := filepath.Join(usable, "python3")
	check(t, os.WriteFile(want, []byte("fixture"), 0o700))
	t.Setenv("PATH", denied+string(os.PathListSeparator)+usable)
	r := &runner{root: root, strict: true, env: map[string]string{}}
	cleanup, err := r.linkInterpreter()
	check(t, err)
	defer func() { check(t, cleanup()) }()
	wrapper, err := os.ReadFile(filepath.Join(tools, "python3"))
	check(t, err)
	includes(t, string(wrapper), "exec "+py.ShellQuote(want)+` -B "$@"`)
}

// Absolute Python shebangs that ignore the environment cannot receive
// the scratch interpreter wrapper. Refuse those without an explicit -B.
func TestLinkInterpreterRefusesAbsoluteEnvIgnoringPython(t *testing.T) {
	for _, tc := range []struct{ name, prefix string }{
		{"direct", "#!/usr/bin/python3 "},
		{"env split absolute", "#!/usr/bin/env -S /usr/bin/python3 "},
	} {
		for _, flag := range []string{"-I", "-E", "-IE", "-Es", "-sI"} {
			t.Run(tc.name+"/"+flag, func(t *testing.T) {
				root := t.TempDir()
				tools := filepath.Join(root, "tools")
				check(t, os.Mkdir(tools, 0o700))
				check(t, os.WriteFile(filepath.Join(tools, "yt-dlp"), []byte(tc.prefix+flag+"\n"), 0o700))
				r := &runner{root: root, strict: true, env: map[string]string{"PYTHONDONTWRITEBYTECODE": "prior"}}
				cleanup, err := r.linkInterpreter()
				if err == nil {
					check(t, cleanup())
					t.Fatal("absolute Python shebang that ignores bytecode protection was accepted")
				}
				includes(t, err.Error(), "absolute Python shebang")
				same(t, r.env["PYTHONDONTWRITEBYTECODE"], "prior")
			})
		}
	}
}

// The optional fixture accepts literal env split arguments. Quoting,
// expansion and env manipulation can bypass the scratch interpreter.
func TestLinkInterpreterRefusesUnsupportedEnvShebang(t *testing.T) {
	for _, tc := range []struct{ name, header string }{
		{"quoted absolute", `#!/usr/bin/env -S "/usr/bin/python3" -I` + "\n"},
		{"quoted flag", "#!/usr/bin/env -S /usr/bin/python3 '-I'\n"},
		{"escaped token", "#!/usr/bin/env -S /usr/bin/python\\3 -I\n"},
		{"expanded interpreter", "#!/usr/bin/env -S ${PYTHON} -I\n"},
		{"split comment", "#!/usr/bin/env -S python3 -I # comment\n"},
		{"env ignore", "#!/usr/bin/env -S -i /usr/bin/python3 -I\n"},
		{"env unset", "#!/usr/bin/env -S -u PYTHONDONTWRITEBYTECODE /usr/bin/python3\n"},
		{"env assignment", "#!/usr/bin/env -S PYTHONDONTWRITEBYTECODE=0 /usr/bin/python3\n"},
		{"unsplit env ignore", "#!/usr/bin/env -i\n"},
		{"alternative split option", "#!/usr/bin/env --split-string=/usr/bin/python3 -I\n"},
		{"unsplit env assignment", "#!/usr/bin/env PYTHONDONTWRITEBYTECODE=0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tools := filepath.Join(root, "tools")
			check(t, os.Mkdir(tools, 0o700))
			check(t, os.WriteFile(filepath.Join(tools, "yt-dlp"), []byte(tc.header), 0o700))
			r := &runner{root: root, strict: true, env: map[string]string{"PYTHONDONTWRITEBYTECODE": "prior"}}
			cleanup, err := r.linkInterpreter()
			if err == nil {
				check(t, cleanup())
				t.Fatal("unsupported env shebang was accepted")
			}
			includes(t, err.Error(), "unsupported env shebang")
			same(t, r.env["PYTHONDONTWRITEBYTECODE"], "prior")
			if _, err := os.Lstat(filepath.Join(tools, "python3")); !os.IsNotExist(err) {
				t.Fatal("unsupported shebang installed an interpreter")
			}
		})
	}
}

// A real run without RIMOKON_E2E_HOST tests the first saved LG, as the dry
// run does: the literal address in the saved profile, never a discovery.
func TestDirectedHostDefaultsToTheFirstSavedLG(t *testing.T) {
	values := fakeIntentEnv("", "/staged/beam")
	delete(values, "RIMOKON_E2E_HOST")
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	same(t, intent.host, "")
	same(t, intent.valid, true)
	profiles := func(hosts ...string) acceptance.Profiles {
		p := acceptance.Profiles{TVs: map[string]acceptance.Profile{}}
		for i, host := range hosts {
			name := fmt.Sprintf("tv%d", i)
			kind := "lg"
			if strings.HasPrefix(host, "samsung ") {
				kind, host = "samsung", strings.TrimPrefix(host, "samsung ")
			}
			p.TVs[name] = acceptance.Profile{Name: name, Kind: kind, Host: host}
			p.TVOrder = append(p.TVOrder, name)
		}
		return p
	}
	for _, tc := range []struct {
		name  string
		saved acceptance.Profiles
		wake  bool
		host  string
		error string
	}{
		{"first LG", profiles("samsung 192.0.2.9", "192.0.2.20", "192.0.2.22"), true, "192.0.2.20", ""},
		{"IPv6 without wake", profiles("2001:db8::20"), false, "2001:db8::20", ""},
		{"IPv6 with wake", profiles("2001:db8::20"), true, "", "IPv4"},
		{"host name", profiles("LGwebOSTV.local"), false, "", "literal"},
		{"no address", profiles(""), false, "", "literal"},
		{"broadcast", profiles("255.255.255.255"), false, "", "unicast"},
		{"no LG", profiles("samsung 192.0.2.9"), false, "", "no LG TV"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, err := firstLG(tc.saved, tc.wake)
			if tc.error == "" {
				check(t, err)
			} else if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Fatalf("got %q, %v; want a refusal with %q", host, err, tc.error)
			}
			same(t, host, tc.host)
		})
	}
}

func TestDirectedRunWithoutHostTestsTheFirstSavedLG(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	values := genericIntentEnv("", f.intent.artifact)
	delete(values, "RIMOKON_E2E_HOST")
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	var out, diag bytes.Buffer
	cases := []journey{{"selected", func(ctx context.Context, r *runner, _ io.Writer) error {
		return expect(r.selection.TV.Host == f.tv.Host() && r.intent.host == f.tv.Host(), "the run didn't select the first saved LG")
	}}}
	if err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, cases); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "PASS selected")
	// By its name: people paste this into issues.
	includes(t, diag.String(), "e2e: RIMOKON_E2E_HOST isn't set: testing the first LG TV in the config, called "+f.name+"\n")
	if strings.Contains(diag.String()+out.String(), f.tv.Host()) {
		t.Fatalf("the run printed the TV's address:\n%s%s", out.String(), diag.String())
	}
	f.verify(t, before)
}

func TestDirectedRunSelectsJourneysByName(t *testing.T) {
	values := fakeIntentEnv("192.0.2.20", "/staged/beam")
	values["RIMOKON_E2E_RUN"] = "cast|^mute_"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	var names []string
	for _, j := range selectJourneys(directedJourneys, intent.run) {
		names = append(names, j.name)
	}
	same(t, names, []string{"mute_and_unmute", "cast_a_file_and_stop", "cast_a_queue_next_jump_and_prev", "cast_a_link_and_stop", "cast_a_broadcast_and_stop", "web_cast_with_the_token", "cast_right_after_wake_on_lan"})
	same(t, len(selectJourneys(directedJourneys, nil)), len(directedJourneys))
	for _, bad := range []string{"(", "[a", `\`} {
		values["RIMOKON_E2E_RUN"] = bad
		if _, err := ParseIntent(lookup(values)); err == nil || !strings.Contains(err.Error(), "RIMOKON_E2E_RUN") {
			t.Fatalf("accepted the invalid RIMOKON_E2E_RUN %q: %v", bad, err)
		}
	}
	// A pattern that selects nothing stops before the run reads anything.
	values["RIMOKON_E2E_RUN"] = "no_such_journey"
	intent, err = ParseIntent(lookup(values))
	check(t, err)
	parent := t.TempDir()
	var out, diag bytes.Buffer
	err = runJourneys(context.Background(), intent, Sources{filepath.Join(parent, "missing"), filepath.Join(parent, "learned")}, parent, &out, &diag, directedJourneys)
	if err == nil || !strings.Contains(err.Error(), "RIMOKON_E2E_RUN matches none of the journeys") {
		t.Fatalf("an empty selection didn't stop the run: %v", err)
	}
	same(t, out.String(), "")
	entries, err := os.ReadDir(parent)
	check(t, err)
	same(t, len(entries), 0)
}

func TestDirectedRunSelectionOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	values := fakeIntentEnv(f.tv.Host(), f.intent.artifact)
	values["RIMOKON_E2E_RUN"] = "^b"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	var ran []string
	record := func(name string) journey {
		return journey{name, func(context.Context, *runner, io.Writer) error { ran = append(ran, name); return nil }}
	}
	var out, diag bytes.Buffer
	check(t, runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{record("a"), record("b1"), record("cb"), record("b2")}))
	same(t, ran, []string{"b1", "b2"})
	includes(t, out.String(), "summary: 2 passed, 0 failed, 0 skipped (RIMOKON_E2E_RUN chose 2 of 4)\n")
	f.verify(t, before)
}

// A failed clean-up of the caster stops the run: it may still be driving
// the TV, outside the journey processes the run can stop (#611's review).
func TestDirectedFailedCastQuitStops(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	later := false
	cases := []journey{
		{"caster_wont_quit", func(_ context.Context, r *runner, _ io.Writer) error {
			r.castQuit = func(context.Context) error {
				r.castQuit = nil // once: the final restore's goes through
				return errors.New("cast: fixture: quit failed")
			}
			return nil
		}},
		{"must_not_run", func(context.Context, *runner, io.Writer) error { later = true; return nil }},
	}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases)
	if err == nil {
		t.Fatal("a failed cast quit didn't stop the run")
	}
	includes(t, err.Error(), "caster_wont_quit cleanup")
	includes(t, err.Error(), "fixture: quit failed")
	same(t, later, false)
	includes(t, out.String(), "FAIL caster_wont_quit\n")
	includes(t, out.String(), "1 not run: stopped")
	f.verify(t, before)
}

// An interrupted run still says what it found before (#611's review).
func TestDirectedInterruptedRunSummarises(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := errors.New("fixture journey failed")
	cases := []journey{
		{"fails", func(context.Context, *runner, io.Writer) error { return failure }},
		{"interrupted", func(ctx context.Context, _ *runner, _ io.Writer) error { cancel(); return ctx.Err() }},
		{"must_not_run", func(context.Context, *runner, io.Writer) error {
			t.Error("a journey ran after the interruption")
			return nil
		}},
	}
	err := runJourneys(ctx, f.intent, f.sources, f.parent, &out, &diag, cases)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, failure) {
		t.Fatalf("got %v, want the interruption and the earlier failure", err)
	}
	includes(t, out.String(), "summary: 0 passed, 1 failed, 0 skipped, 2 not run: interrupted during interrupted\nfailed: fails\n")
	f.verify(t, before)
}

// Each journey's clean-up quits the caster a journey left playing, with
// the scratch environment: the next journey finds none running.
func TestEachJourneyQuitsTheCaster(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	var out, diag bytes.Buffer
	cases := []journey{
		{"leaves_a_cast_playing", func(ctx context.Context, r *runner, _ io.Writer) error {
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
			return expect(casterRuns(r), "a cast plays, and no caster answers")
		}},
		{"finds_no_caster", func(_ context.Context, r *runner, _ io.Writer) error {
			return expect(!casterRuns(r), "the caster from the journey before still runs")
		}},
	}
	if err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diag, cases); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "PASS leaves_a_cast_playing\nRUN finds_no_caster\nPASS finds_no_caster\n")
	f.verify(t, before)
}

// casterRuns is whether a caster answers in the run's own scratch. Not by cast status: with none running,
// that says what a new one would start with (#788).
func casterRuns(r *runner) bool {
	c, err := net.Dial("unix", filepath.Join(r.env["XDG_RUNTIME_DIR"], "cast", "control.sock"))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// The simulator tests shorten the waits a real TV needs (TestMain); the
// real run must keep them.
func TestRealRunWaits(t *testing.T) {
	same(t, realWaits, [2]time.Duration{60 * time.Second, 12 * time.Second})
}
