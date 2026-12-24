//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestExplicitSonosIntentDoesNotAuthorizeWake(t *testing.T) {
	values := fakeIntentEnv("127.80.1.20", "/scratch/beam")
	delete(values, "RIMOKON_E2E_WOL")
	values["RIMOKON_E2E_SPEAKER"] = "den"
	intent, err := ParseIntent(lookup(values))
	check(t, err)
	same(t, intent.speaker, "den")
	same(t, intent.host, "127.80.1.20")
	for _, bad := range []struct{ field, value string }{
		{"RIMOKON_E2E_WOL", "1"}, {"RIMOKON_E2E_REAL", ""}, {"RIMOKON_E2E_SPEAKER", "../den"},
		{"RIMOKON_E2E_HOST", "living.local"}, {"RIMOKON_E2E_SIM", "1"}, {"GITHUB_ACTIONS", "true"},
	} {
		next := map[string]string{}
		for k, v := range values {
			next[k] = v
		}
		next[bad.field] = bad.value
		if _, err := ParseIntent(lookup(next)); err == nil {
			t.Errorf("accepted %s=%q in the Sonos intent", bad.field, bad.value)
		}
	}
}

func TestSelectedSpeakerAddressMustBeUnicast(t *testing.T) {
	for _, bad := range []string{"speaker.local", "0.0.0.0", "::", "224.0.0.1", "255.255.255.255", "::ffff:255.255.255.255"} {
		if _, ok := literalUnicast(bad); ok {
			t.Errorf("accepted non-unicast/nonliteral speaker address %q", bad)
		}
	}
}

func TestSpeakerJourneyAllowlistRefusesPowerAndLargeSteps(t *testing.T) {
	v, muted := 12, false
	r := &runner{
		selection: e2e.Selection{
			TV:      e2e.Profile{Name: "living", Kind: "lg", Host: "192.0.2.20"},
			Speaker: &e2e.Profile{Name: "den", Kind: "sonos", Host: "192.0.2.21"},
		},
		speakerLink:  "den",
		savedTV:      &e2e.SavedTV{On: true, App: "youtube.leanback.v4", Volume: &v, Muted: &muted},
		savedSpeaker: &e2e.SpeakerState{Volume: 25, Muted: false},
	}
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"vol", "27"}, true},
		{[]string{"vol", "25"}, true},
		{[]string{"vol", "up"}, false},
		{[]string{"vol", "28"}, false},
		{[]string{"sonos", "volume", "27"}, true},
		{[]string{"sonos", "relative_volume", "+2"}, true},
		{[]string{"sonos", "relative_volume", "-2"}, true},
		{[]string{"sonos", "relative_volume", "5"}, false},
		{[]string{"sonos", "playback"}, true},
		{[]string{"sonos", "play"}, false},
		{[]string{"sonos", "volume", "-5"}, true}, // exact existing invalid-usage witness
		{[]string{"sonos", "volume", "1000"}, false},
		{[]string{"-s", "den", "vol", "27"}, true},
		{[]string{"--speaker=den", "vol", "25"}, true},
		{[]string{"-s", "kitchen", "vol", "27"}, false},
		{[]string{"-s", "no-such-speaker", "vol", "27"}, true}, // exact missing-selector witness
		{[]string{"off"}, false},
		{[]string{"on"}, false},
		{[]string{"tv", "on"}, false},
		{[]string{"cast", "quit"}, false},
		{[]string{"tv", "screen", "on"}, false},
		{[]string{"tv", "app", "youtube.leanback.v4"}, false},
	} {
		if got := allowedArgs(r, tc.args); got != tc.want {
			t.Errorf("allowlist %v = %v, want %v", tc.args, got, tc.want)
		}
	}
	r.speakerLink = ""
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"vol", "12"}, true},
		{[]string{"cast", "quit"}, true},
		{[]string{"vol", "27"}, false},
		{[]string{"tv", "app", "youtube.leanback.v4"}, true},
		{[]string{"tv", "app", "unrelated"}, false},
		{[]string{"-s", "den", "vol", "27"}, true},
	} {
		if got := allowedArgs(r, tc.args); got != tc.want {
			t.Errorf("unlinked allowlist %v = %v, want %v", tc.args, got, tc.want)
		}
	}
	// The Home screen is put back with its key.
	home := []string{"tv", "key", "HOME"}
	same(t, allowedArgs(r, home), false)
	r.savedTV.App = "com.webos.app.home"
	same(t, allowedArgs(r, home), true)
	same(t, allowedArgs(r, []string{"tv", "app", "com.webos.app.home"}), false)
}

type fakeSpeakerSetup struct {
	*fakeSetup
	otherSonos *sonos.Sim
	otherSound sonos.State
}

func setupFakeSpeaker(t *testing.T) *fakeSpeakerSetup {
	t.Helper()
	f := setupFake(t)
	other, err := sonos.Start(sonos.Options{Host: contract.Loopback(t, sonos.DefaultPort), Name: "Kitchen"})
	check(t, err)
	t.Cleanup(func() { check(t, other.Close()) })
	check(t, other.Set(map[string]any{"volume": 40, "muted": true}))
	f.h.ConfigTOML(testProfile(f.name, f.tv.Host(), lg.DefaultMAC, "den") + testTV("bedroom", f.other.Host(), "", "") + testSonos("den", f.speaker.Host()) + testSonos("kitchen", other.Host()))
	f.configBytes, err = os.ReadFile(filepath.Join(f.sources.ConfigDir, "config.toml"))
	check(t, err)
	values := fakeIntentEnv(f.tv.Host(), f.h.Path("install/bin/beam"))
	values["RIMOKON_E2E_SPEAKER"] = "den"
	delete(values, "RIMOKON_E2E_WOL")
	f.intent, err = ParseIntent(lookup(values))
	check(t, err)
	return &fakeSpeakerSetup{fakeSetup: f, otherSonos: other, otherSound: other.State()}
}

func (f *fakeSpeakerSetup) verifyRestored(t *testing.T, before lg.State) {
	t.Helper()
	got := f.tv.State()
	same(t, got.Power, before.Power)
	same(t, got.Volume, before.Volume)
	same(t, got.Muted, before.Muted)
	same(t, got.App, before.App)
	same(t, f.other.State(), f.otherBefore)
	same(t, f.otherSonos.State(), f.otherSound)
	sp := f.speaker.State()
	same(t, sp.Volume, f.speakerBefore.Volume)
	same(t, sp.Muted, f.speakerBefore.Muted)
	same(t, sp.Playback, f.speakerBefore.Playback)
	same(t, sp.Unknown, f.speakerBefore.Unknown)
	volume := f.speakerBefore.Volume
	near := nearSpeaker(volume)
	for _, a := range sp.Actions {
		switch a.Action {
		case "SetVolume":
			v, err := strconv.Atoi(a.Args.Get("DesiredVolume"))
			check(t, err)
			volume = v
		case "SetRelativeVolume":
			step, err := strconv.Atoi(a.Args.Get("Adjustment"))
			check(t, err)
			volume += step
		case "Play", "Pause", "Stop":
			t.Fatal("speaker playback was changed")
		}
		if volume != near && volume != f.speakerBefore.Volume {
			t.Errorf("speaker volume moved beyond its authorized test range: %d", volume)
		}
	}
	same(t, volume, f.speakerBefore.Volume)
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

// The actual native speaker acceptance runs against the selected fake LG
// and Sonos. Verify the unrelated LG and second Sonos are never contacted.
func TestDirectedSpeakerModeOnFakeDevices(t *testing.T) {
	for _, name := range []string{"normal", "muted near max with dark TV screen"} {
		t.Run(name, func(t *testing.T) {
			f := setupFakeSpeaker(t)
			if name != "normal" {
				check(t, f.tv.Set(map[string]any{"power": "Screen Off"}))
				check(t, f.speaker.Set(map[string]any{"volume": 99, "muted": true, "playback": "STOPPED", "clear": true}))
				f.speakerBefore = f.speaker.State()
			}
			before := f.tv.State()
			var out, diagnostic strings.Builder
			check(t, RunDirected(context.Background(), f.intent, f.sources, f.parent, &out, &diagnostic))
			same(t, strings.Count(out.String(), "PASS "), 7) // six journeys and mode marker
			same(t, strings.Count(out.String(), "SKIP "), 2)
			same(t, strings.Count(diagnostic.String(), "SKIP simulator-only part:"), 2)
			includes(t, out.String(), "PASS real_sonos_mode")
			includes(t, out.String(), "PASS vol_set_goes_to_the_speaker")
			f.verifyRestored(t, before)
		})
	}
}

func TestDirectedSpeakerRefusesUnapprovedSavedProfiles(t *testing.T) {
	for _, tc := range []struct{ name, link, host string }{
		{"another linked Sonos", "kitchen", ""},
		{"nonliteral address", "den", "speaker.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupFakeSpeaker(t)
			host := tc.host
			if host == "" {
				host = f.speaker.Host()
			}
			f.h.ConfigTOML(testProfile("living", f.tv.Host(), lg.DefaultMAC, tc.link) + testSonos("den", host) + testSonos("kitchen", f.otherSonos.Host()))
			before := f.tv.State()
			var err error
			f.configBytes, err = os.ReadFile(filepath.Join(f.sources.ConfigDir, "config.toml"))
			check(t, err)
			var out, diagnostic strings.Builder
			err = RunDirected(context.Background(), f.intent, f.sources, f.parent, &out, &diagnostic)
			if err == nil || strings.Contains(out.String(), "RUN ") {
				t.Fatalf("unapproved saved profile accepted: %v %s", err, out.String())
			}
			same(t, f.speaker.State(), f.speakerBefore)
			f.verifyRestored(t, before)
		})
	}
}

func TestDirectedSpeakerOffRefusesBeforeAnySpeakerContact(t *testing.T) {
	f := setupFakeSpeaker(t)
	check(t, f.tv.Set(map[string]any{"power": "off", "clear": true}))
	before := f.tv.State()
	var out, diagnostic strings.Builder
	err := RunDirected(context.Background(), f.intent, f.sources, f.parent, &out, &diagnostic)
	if err == nil {
		t.Fatal("off LG accepted for the Sonos journeys")
	}
	includes(t, err.Error(), "turn it on first")
	if strings.Contains(out.String(), "RUN ") {
		t.Fatal("a Sonos journey ran despite the off LG")
	}
	same(t, f.speaker.State(), f.speakerBefore)
	f.verifyRestored(t, before)
}

func TestDirectedSpeakerFailureRestoresAndRefusesChangedTarget(t *testing.T) {
	f := setupFakeSpeaker(t)
	before := f.tv.State()
	failure := errors.New("fixture speaker journey failed")
	var out, diagnostic strings.Builder
	cases := []journey{{"tampered_profile", func(ctx context.Context, r *runner, _ io.Writer) error {
		sp := r.savedSpeaker
		v := nearSpeaker(sp.Volume)
		if err := r.Run(ctx, "sonos", "relative_volume", strconv.Itoa(v-sp.Volume)); err != nil {
			return err
		}
		// A repeated step of the same sign cannot move four points.
		if err := r.Run(ctx, "sonos", "relative_volume", strconv.Itoa(v-sp.Volume)); err == nil {
			return errors.New("repeated relative step exceeded the authorized speaker range")
		}
		if err := r.Run(ctx, "mute"); err != nil {
			return err
		}
		if err := r.UnlinkSpeaker(); err != nil {
			return err
		}
		// A selector override must not turn an authorized TV restoration
		// volume into an unauthorized speaker volume.
		if _, err := r.beamResult(ctx, 30*time.Second, map[string]string{"BEAM_SPEAKER": "den"},
			"vol", strconv.Itoa(*r.savedTV.Volume)); err == nil {
			return errors.New("unlinked speaker override bypassed the speaker volume bound")
		}
		if err := r.setSpeakerLink("den"); err != nil {
			return err
		}
		path := filepath.Join(r.root, "config", "beam", "config.toml")
		text := testProfile("living", f.tv.Host(), lg.DefaultMAC, "den") + testSonos("den", f.otherSonos.Host())
		if err := config.WritePrivate(path, []byte(text)); err != nil {
			return err
		}
		if err := r.Run(ctx, "vol", strconv.Itoa(sp.Volume)); err == nil {
			return errors.New("changed scratch speaker address was accepted")
		}
		// The speaker's independent profile remains usable even while
		// the main journey configuration points to the wrong speaker.
		got, err := r.speakerSound(ctx)
		if err != nil || got.Volume != v || !got.Muted {
			return errors.New("the separate speaker profile did not read the saved Sonos")
		}
		return failure
	}}}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diagnostic, cases)
	if !errors.Is(err, failure) {
		t.Fatalf("expected speaker failure followed by restoration: %v, %s", err, diagnostic.String())
	}
	f.verifyRestored(t, before)
}

// A successful SetVolume/SetMute reply is not enough if the selected
// Sonos no longer reports its state. The runner must fail restoration rather
// than claim that the saved sound was verified.
func TestDirectedSpeakerRestorationRejectsUnavailableReadback(t *testing.T) {
	f := setupFakeSpeaker(t)
	before := f.tv.State()
	var out, diagnostic strings.Builder
	cases := []journey{{"readback_unavailable", func(ctx context.Context, r *runner, _ io.Writer) error {
		if err := r.Run(ctx, "vol", strconv.Itoa(nearSpeaker(r.savedSpeaker.Volume))); err != nil {
			return err
		}
		return f.speaker.Set(map[string]any{"errors": map[string]any{"GetVolume": 501}})
	}}}
	err := runJourneys(context.Background(), f.intent, f.sources, f.parent, &out, &diagnostic, cases)
	check(t, f.speaker.Set(map[string]any{"errors": map[string]any{}}))
	if err == nil || !strings.Contains(err.Error(), "the selected Sonos's saved sound wasn't read back") {
		t.Fatalf("restoration claimed success without the speaker's readback: %v; %s", err, diagnostic.String())
	}
	f.verifyRestored(t, before)
}

func TestDirectedSpeakerSignalsRestoreSavedSound(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			f := setupFakeSpeaker(t)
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
				"TEST_FAKE_SPEAKER=den", "TEST_READY=" + marker, "GORACE=atexit_sleep_ms=0"}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			check(t, cmd.Start())
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			check(t, waitFor(context.Background(), 20*time.Second, "the interrupted speaker journey to start",
				func(context.Context) (bool, error) { _, err := os.Stat(marker); return err == nil, nil }))
			check(t, cmd.Process.Signal(sig))
			err = cmd.Wait()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != 128+int(sig) {
				t.Fatalf("signal child: %v: %s", err, out.String())
			}
			if strings.Contains(out.String(), "RUN must_not_run") {
				t.Fatal("a later speaker journey ran after restoration")
			}
			includes(t, out.String(), "final restoration completed")
			// The in-flight command would have applied a late change if
			// the runner only stopped its immediate leader.
			time.Sleep(5 * time.Second)
			f.verifyRestored(t, before)
		})
	}
}
