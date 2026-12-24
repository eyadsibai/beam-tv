//go:build linux || darwin

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

const (
	drillEnv   = "RIMOKON_E2E_RESTORE_DRILL"
	recordEnv  = "RIMOKON_E2E_RESTORE_RECORD"
	invalidEnv = "RIMOKON_E2E_INVALID_NATIVE_FIXTURE"
)

// A native in-process simulator has no staged executable/banner. Its actual
// constructor and its readiness bind take the place of those two boundaries.
// Prove that a failed fixture fails its suite even without strict mode.
func TestInvalidExplicitSonosSimulatorDoesNotSkip(t *testing.T) {
	requireNetwork(t)
	if os.Getenv(invalidEnv) == "options" {
		bad := -1
		startSpeakerWithOptions(t, sonos.Options{Host: "127.0.0.1", Volume: &bad})
		t.Fatal("invalid simulator accepted")
	}
	said, err := contract.Alone("^TestInvalidExplicitSonosSimulatorDoesNotSkip$", invalidEnv+"=options", "RIMOKON_CONTRACT_STRICT=")
	if err == nil {
		t.Fatal("invalid native simulator was skipped or accepted")
	}
	contains(t, said, "the volume is 0-100")
	notContains(t, said, "--- SKIP:")
}

func TestWrongExplicitSonosSimulatorBannerDoesNotSkip(t *testing.T) {
	requireNetwork(t)
	if os.Getenv(invalidEnv) == "bind" {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		must(t, err)
		defer l.Close()
		port := l.Addr().(*net.TCPAddr).Port
		startSpeakerWithOptions(t, sonos.Options{Host: "127.0.0.1", Port: port})
		t.Fatal("simulator reported ready before binding")
	}
	said, err := contract.Alone("^TestWrongExplicitSonosSimulatorBannerDoesNotSkip$", invalidEnv+"=bind", "RIMOKON_CONTRACT_STRICT=")
	if err == nil {
		t.Fatal("unready native simulator was skipped or accepted")
	}
	contains(t, said, "address already in use")
	notContains(t, said, "--- SKIP:")
}

// drillControl directs restoration commands through the same packaged beam,
// with a separate saved speaker-only profile. The test-only touch after TV
// unmute demonstrates that restoring the speaker last really matters.
type drillControl struct {
	h           *journey
	selection   acceptance.Selection
	speakerHome *contract.Home
	inflight    *contract.Process
	touch       bool
}

func newDrillControl(t *testing.T) *drillControl {
	t.Helper()
	h := newSpeakerJourney(t)
	speaker := acceptance.Profile{Name: "den", Kind: "sonos", Host: h.den.Host()}
	c := &drillControl{h: h, selection: acceptance.Selection{
		TV: acceptance.Profile{Name: tvName, Kind: "lg", Host: h.tv.Host()}, Speaker: &speaker,
	}, speakerHome: contract.New(t)}
	c.speakerHome.ConfigTOML("[speaker.den]\nkind = 'sonos'\nhost = '" + (speaker.Host) + "'\n")
	c.setLink("")
	return c
}

func (c *drillControl) setLink(link string) {
	text, err := c.selection.ConfigText(link)
	must(c.h.t, err)
	c.h.File("config/beam/config.toml", text, 0o600)
}

func (c *drillControl) UnlinkSpeaker() error { c.setLink(""); return nil }

func (c *drillControl) Status(_ context.Context) (acceptance.TV, error) {
	r := c.h.Beam("status", "--json")
	if r.Code != 0 {
		return acceptance.TV{}, fmt.Errorf("status failed: %s", r.Err)
	}
	var status struct {
		TV acceptance.TV `json:"tv"`
	}
	err := json.Unmarshal([]byte(r.Out), &status)
	return status.TV, err
}

func (c *drillControl) Run(_ context.Context, args ...string) error {
	r := c.h.Beam(args...)
	if r.Code != 0 {
		return fmt.Errorf("beam %s: %d: %s", strings.Join(args, " "), r.Code, r.Err)
	}
	if c.touch && slices.Equal(args, []string{"unmute"}) {
		r = c.h.Beam("-s", "den", "vol", "77")
		if r.Code != 0 {
			return fmt.Errorf("drill touch: %d: %s", r.Code, r.Err)
		}
	}
	return nil
}

func (c *drillControl) Speaker(_ context.Context, args ...string) (string, error) {
	if len(args) == 0 || args[0] != "volume" && args[0] != "mute" {
		return "", errors.New("only the saved speaker's volume and mute")
	}
	r := c.speakerHome.Beam(append([]string{"-s", "den", "sonos"}, args...)...)
	if r.Code != 0 {
		return "", fmt.Errorf("speaker %s: %d: %s", strings.Join(args, " "), r.Code, r.Err)
	}
	return strings.TrimSpace(r.Out), nil
}

func (c *drillControl) StopRuns() error {
	if c.inflight != nil && !c.inflight.Ended() {
		c.inflight.SignalGroup(syscall.SIGKILL)
		c.inflight.Wait()
	}
	return nil
}

type drillTV struct {
	Volume int    `json:"volume"`
	Muted  bool   `json:"muted"`
	App    string `json:"app"`
}

type drillRecord struct {
	Saved        *acceptance.SavedTV      `json:"saved"`
	SavedSpeaker *acceptance.SpeakerState `json:"saved_speaker"`
	TV           drillTV                  `json:"tv"`
	Den          acceptance.SpeakerState  `json:"den"`
	DenSets      [][2]string              `json:"den_sets"`
	Kitchen      acceptance.SpeakerState  `json:"kitchen"`
	Config       string                   `json:"config"`
	GroupAlive   bool                     `json:"group_alive"`
}

func speakerSets(s *sonos.Sim) [][2]string {
	var sets [][2]string
	for _, a := range s.State().Actions {
		if !strings.HasPrefix(a.Action, "Set") {
			continue
		}
		value := a.Args.Get("DesiredVolume")
		if value == "" {
			value = a.Args.Get("DesiredMute")
		}
		if value == "" {
			value = a.Args.Get("Adjustment")
		}
		sets = append(sets, [2]string{a.Action, value})
	}
	return sets
}

func (c *drillControl) record(restorer *acceptance.Restorer, path string) {
	h := c.h
	if c.inflight != nil {
		// The interrupted command would have touched the speaker after 4
		// seconds. Wait past that original delivery window to prove it can't
		// land after restoration.
		timer := time.NewTimer(6 * time.Second)
		<-timer.C
	}
	saved, savedSpeaker := restorer.Saved()
	tv, den, kitchen := h.tv.State(), h.den.State(), h.kitchen.State()
	record := drillRecord{Saved: saved, SavedSpeaker: savedSpeaker, TV: drillTV{tv.Volume, tv.Muted, tv.App},
		Den: acceptance.SpeakerState{Volume: den.Volume, Muted: den.Muted}, DenSets: speakerSets(h.den),
		Kitchen: acceptance.SpeakerState{Volume: kitchen.Volume, Muted: kitchen.Muted},
		Config:  string(readFile(h.t, h.Path("config/beam/config.toml")))}
	if c.inflight != nil {
		record.GroupAlive = syscall.Kill(-c.inflight.PID(), 0) == nil
	}
	b, err := json.Marshal(record)
	must(h.t, err)
	must(h.t, os.WriteFile(path, b, 0o600))
}

func runDrillChild(t *testing.T, how string) {
	t.Helper()
	requireNetwork(t)
	c := newDrillControl(t)
	h := c.h
	ctx := context.Background()
	restorer := acceptance.NewRestorer(c, acceptance.RestoreOptions{HasSpeaker: true, Poll: 20 * time.Millisecond, Wait: 20 * time.Second})
	if how == "off" {
		h.setTV(map[string]any{"power": "off"})
		err := restorer.Save(ctx)
		if err == nil {
			t.Fatal("save went on with the TV off")
		}
		var actions []string
		for _, a := range speakerSets(h.den) {
			actions = append(actions, a[0])
		}
		fmt.Printf("REFUSED %s %v: %v\n", h.tv.State().Power, actions, err)
		os.Exit(3)
	}
	must(t, restorer.Save(ctx))
	c.touch = true
	saved, speaker := restorer.Saved()
	if saved == nil || speaker == nil {
		t.Fatal("missing saved state")
	}
	// Mid-journey the TV's volume is linked to den, and both devices
	// have been changed independently.
	midJourney := func() {
		c.setLink("den")
		h.ok("vol", strconv.Itoa(speaker.Volume+2))
		h.ok("mute")
		want(t, h.den.State().Volume, speaker.Volume+2)
		want(t, h.den.State().Muted, true)
		h.setTV(map[string]any{"volume": 45, "muted": true})
	}
	switch how {
	case "fail":
		// Model a failed journey's cleanup (unlink, restore some), then
		// the session's final restore. The record is after the cleanup.
		failure := errors.New("a speaker journey that fails mid-way")
		var cleanupErr error
		failed := func() error {
			defer func() {
				c.setLink("")
				cleanupErr = restorer.RestoreSome(ctx)
			}()
			midJourney()
			return failure
		}()
		if !errors.Is(failed, failure) {
			t.Fatal("the failing journey did not fail")
		}
		must(t, cleanupErr)
		c.record(restorer, os.Getenv(recordEnv))
		must(t, restorer.Restore(ctx))
		return
	case "inflight":
		midJourney()
		h.Stub("slow-beam", `touch "$HOME/slow-speaker-started"
sleep 4
exec "$HOME/install/bin/beam" vol `+strconv.Itoa(speaker.Volume+7))
		c.inflight = h.Program("slow-beam")
		h.Until("the slow rimokon run to start", func() bool { _, err := os.Stat(h.Path("slow-speaker-started")); return err == nil })
	default:
		midJourney()
	}
	sig := syscall.SIGTERM
	if how == "sigint" {
		sig = syscall.SIGINT
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	must(t, syscall.Kill(os.Getpid(), sig))
	got := <-signals
	signal.Stop(signals)
	signal.Ignore(syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	must(t, restorer.Restore(ctx))
	c.record(restorer, os.Getenv(recordEnv))
	os.Exit(128 + int(got.(syscall.Signal)))
}

func restoreDrill(t *testing.T, how string, status int) drillRecord {
	t.Helper()
	requireNetwork(t)
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	if os.Getenv(drillEnv) == how {
		runDrillChild(t, how)
		return drillRecord{}
	}
	dir := t.TempDir()
	path := dir + "/after.json"
	said, err := contract.Alone("^"+t.Name()+"$", drillEnv+"="+how, recordEnv+"="+path)
	if status == 0 {
		if err != nil {
			t.Fatalf("child: %v: %s", err, said)
		}
	} else {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("child: %v: %s", err, said)
		}
		if exit.ExitCode() != status {
			t.Fatalf("child exited %d, want %d: %s", exit.ExitCode(), status, said)
		}
	}
	if how == "off" {
		contains(t, said, "REFUSED off []: real-Sonos mode stopped before any test: the TV is off")
		contains(t, said, "HDMI-CEC")
		return drillRecord{}
	}
	got := decode[drillRecord](t, string(readFile(t, path)))
	if got.Saved == nil || got.Saved.Volume == nil || got.SavedSpeaker == nil {
		t.Fatal("the drill did not record saved state")
	}
	want(t, *got.SavedSpeaker, acceptance.SpeakerState{Volume: 25, Muted: false})
	want(t, *got.Saved.Volume, 12)
	touch := [2]string{"SetVolume", "77"}
	if !slices.Contains(got.DenSets, touch) {
		t.Fatal("the drill's TV restore didn't reach the speaker")
	}
	want(t, got.Den, *got.SavedSpeaker)
	if len(got.DenSets) < 2 {
		t.Fatal("missing speaker restoration actions")
	}
	want(t, got.DenSets[len(got.DenSets)-2:], [][2]string{{"SetVolume", "25"}, {"SetMute", "0"}})
	want(t, got.TV, drillTV{12, false, got.Saved.App})
	want(t, got.Kitchen, acceptance.SpeakerState{Volume: 40, Muted: false})
	notContains(t, got.Config, "\nspeaker = ")
	return got
}

func TestSigtermMidSpeakerJourney(t *testing.T) { restoreDrill(t, "sigterm", 128+int(syscall.SIGTERM)) }
func TestSigintMidSpeakerJourney(t *testing.T)  { restoreDrill(t, "sigint", 128+int(syscall.SIGINT)) }
func TestSigtermWithABeamRunInFlight(t *testing.T) {
	got := restoreDrill(t, "inflight", 128+int(syscall.SIGTERM))
	if os.Getenv(drillEnv) != "" {
		return
	}
	want(t, got.GroupAlive, false)
	if slices.Contains(got.DenSets, [2]string{"SetVolume", "32"}) {
		t.Fatal("the cut-short run reached the speaker")
	}
}
func TestASpeakerJourneyThatFails(t *testing.T) { restoreDrill(t, "fail", 0) }
func TestATVThatsOffIsRefused(t *testing.T)     { restoreDrill(t, "off", 3) }

func TestRealSonosMode(t *testing.T) {
	t.Skip("real-Sonos mode is off: it runs only with RIMOKON_E2E_REAL=1, RIMOKON_E2E_HOST=<the TV's address> and RIMOKON_E2E_SPEAKER=<the Sonos's name in your config> (never in CI); these runs used the Sonos simulator")
}
