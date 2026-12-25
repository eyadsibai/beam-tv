//go:build linux || darwin

package scenes

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestActivityOnTVAndLinkedSpeaker(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	spk, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { spk.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", spk.Port()))
	h.ConfigTOML("default = 'den'\n[tv.den]\nspeaker = 'bar'\nkind = 'lg'\nhost = '" + tv.Host() + "'\n[speaker.bar]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	tv.Set(map[string]any{"clear": true})

	run := func(code int, args ...string) string {
		t.Helper()
		r := h.Beam(append([]string{"-t", "=den", "activity"}, args...)...)
		if r.Code != code {
			t.Fatalf("%v got %d: %s %s", args, r.Code, r.Out, r.Err)
		}
		return r.Out + r.Err
	}
	var state lg.State
	scene(t, h, "badmix", "vol 9\nkey enter\n")
	scene(t, h, "movie", "app netflix\nvol 20\n")
	run(1, "badmix")
	if out := run(0, "movie", "--plan"); !strings.Contains(out, "activity stop") || strings.Contains(out, "--best-effort") {
		t.Fatalf("missing preview or bad usage hint: %s", out)
	}
	tv.State(&state)
	if len(state.Launches) != 0 || len(spk.State().Actions) != 0 {
		t.Fatalf("preview mutated a device")
	}
	if reply := run(0, "movie"); !strings.Contains(reply, "activity stop") || strings.Contains(reply, "--restore") {
		t.Fatal("start should give a single, usable way back", reply)
	}
	tv.State(&state)
	if state.App != "netflix" || state.Volume != 12 || spk.State().Volume != 20 {
		t.Fatalf("wrong target: %s %d %d", state.App, state.Volume, spk.State().Volume)
	}
	if out := run(0, "status"); !strings.Contains(out, "movie") || !strings.Contains(out, "20") {
		t.Fatal(out)
	}
	run(1, "movie")
	must(t, spk.Set(map[string]any{"volume": 28, "clear": true}))
	if out := run(0, "stop"); !strings.Contains(out, "changed") {
		t.Fatal(out)
	}
	tv.State(&state)
	if state.App != "com.webos.app.livetv" || spk.State().Volume != 28 || slices.ContainsFunc(spk.State().Actions, func(a sonos.Action) bool { return a.Action != "GetVolume" }) {
		t.Fatalf("stop left %q, %d with %v", state.App, spk.State().Volume, spk.State().Actions)
	}
	run(0, "stop")
	scene(t, h, "console", "input 1\n")
	run(0, "console")
	tv.State(&state)
	if state.App != "com.webos.app.hdmi1" {
		t.Fatal(state.App)
	}
	run(0, "stop")
	tv.State(&state)
	if state.App != "com.webos.app.livetv" {
		t.Fatal(state.App)
	}
	// Change the app with a handheld and change the link in config. Neither
	// change gives consent to use the new output or to reopen an older app.
	scene(t, h, "apps_only", "app netflix\n")
	run(0, "apps_only")
	tv.Set(map[string]any{"app": "youtube", "clear": true})
	if out := run(0, "stop"); !strings.Contains(out, "changed") {
		t.Fatal(out)
	}
	tv.State(&state)
	if state.App != "youtube" || len(state.Launches) != 0 {
		t.Fatal("replaced user's app")
	}
	scene(t, h, "quiet", "vol 9\n")
	run(0, "quiet")
	if out := run(0, "stop", "--keep"); !strings.Contains(out, "kept") || spk.State().Volume != 9 {
		t.Fatal(out)
	}

	must(t, spk.Set(map[string]any{"volume": 28}))
	if out := run(0, "quiet"); !strings.Contains(out, "activity stop") {
		t.Fatal(out)
	}
	run(0, "stop")
	if spk.State().Volume != 28 {
		t.Fatal("ordinary stop lost previous level")
	}
}

func TestActivityRejectsUnsafeLinesBeforeIO(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("default='den'\n[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	h.Beam("activity", "status").Want(0, "no activity on den\n", "")
	for i, bad := range []string{"activity movie", "scene ; action", "text private", "cast play bad", "-t upstairs on", "-s other vol 4", "play", "key enter", "sleep 20", "vol up", "vol 543", "app netflix --url URL", "on\napp netflix\noff\napp netflix", "app web https://example.invalid/"} {
		name := fmt.Sprintf("unsafe%d", i)
		scene(t, h, name, bad+"\n")
		got := h.Beam("activity", name)
		if got.Code == 0 || !strings.Contains(got.Err, "activity") || strings.Contains(got.Err, "private") {
			t.Fatalf("unsafe line %d: %d %s", i, got.Code, got.Err)
		}
	}
	h.Beam("activity", "status").Want(0, "no activity on den\n", "")
}

func TestActivityRecoveryOnFailureAndTargetChanges(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	spk, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { spk.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", spk.Port()))
	h.ConfigTOML("default = 'den'\n[tv.den]\nspeaker = 'bar'\nkind = 'lg'\nhost = '" + tv.Host() + "'\n[speaker.bar]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	tv.Set(map[string]any{"clear": true})

	scene(t, h, "quiet", "vol 9\nwait 0.01\napp netflix\n")
	must(t, spk.Set(map[string]any{"volume": 28, "clear": true}))
	if r := h.Beam("activity", "quiet"); r.Code != 0 {
		t.Fatalf("start %d %s", r.Code, r.Err)
	}
	// Same address, different output binding. Detect this before opening a new session.
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind='lg'\nhost='" + tv.Host() + "'\n")
	if r := h.Beam("activity", "stop"); r.Code == 0 || !strings.Contains(r.Err, "changed") {
		t.Fatalf("changed target accepted: %d %s", r.Code, r.Err)
	}
	var saved lg.State
	tv.State(&saved)
	if saved.App != "netflix" || spk.State().Volume != 9 {
		t.Fatal("restore moved to a new output")
	}
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind='lg'\nhost='" + tv.Host() + "'\nspeaker='bar'\n[speaker.bar]\nkind='sonos'\nhost='127.0.0.1'\n")
	scene(t, h, "quiet", "app youtube\n")
	if r := h.Beam("activity", "stop"); r.Code != 0 || spk.State().Volume != 28 {
		t.Fatalf("edited scene used instead of recorded actions: %s %s", r.Out, r.Err)
	}
}

func TestActivityPreflightIdentityAndNewLimit(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	spk, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { spk.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", spk.Port()))
	h.ConfigTOML("default = 'den'\n[tv.den]\nspeaker = 'bar'\nkind = 'lg'\nhost = '" + tv.Host() + "'\n[speaker.bar]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	tv.Set(map[string]any{"clear": true})

	scene(t, h, "night", "mute\nvol 10\napp netflix\n")
	scene(t, h, "bad", "mute\napp not-installed\n")
	opts := []string{"activity", "night"}
	if r := h.Beam("activity", "bad"); r.Code == 0 || spk.State().Muted {
		t.Fatalf("partial plan applied %v", r)
	}
	if r := h.Beam(opts...); r.Code != 0 {
		t.Fatalf("movie: %s %s", r.Err, r.Out)
	}
	if spk.State().Volume != 10 || !spk.State().Muted {
		t.Fatalf("wrong speaker state: %v", spk.State().Volume)
	}
	// A more restrictive policy applies to a manual stop too.
	// The alias and route can stay the same even when another receiver answers.
	other, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { other.Close() })
	must(t, other.Set(map[string]any{"volume": 10, "muted": true, "clear": true}))
	substitute := h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", other.Port()))
	if attempt := substitute.Beam("activity", "stop"); attempt.Code == 0 || !strings.Contains(attempt.Err, "changed") || other.State().Volume != 10 {
		t.Fatalf("reassigned identity got the original level: %s %s", attempt.Out, attempt.Err)
	}
	h.ConfigTOML("default='den'\n[tv.den]\nkind='lg'\nhost='" + tv.Host() + "'\nspeaker='bar'\n[speaker.bar]\nkind='sonos'\nhost='127.0.0.1'\n[volume_limits.speaker.bar]\nquiet_hours=[{from='00:00',to='12:00',max=11},{from='12:00',to='00:00',max=11}]\n")
	if r := h.Beam("activity", "stop"); r.Code == 0 || spk.State().Volume != 10 || !strings.Contains(r.Err, "limit") {
		t.Fatalf("restored past a new limit: %s %s", r.Out, r.Err)
	}
}

func TestActivityPreviewWithNoNetwork(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("default='first'\n[tv.first]\nkind='lg'\nhost='127.0.0.1'\n[tv.alias]\nkind='lg'\nhost='127.0.0.1'\n")
	scene(t, h, "limit", "vol 25\n")
	h.Beam("-t", "=first", "activity", "limit", "--plan").Want(0, "plan for first\n  line 1  volume 25\nUse activity stop to put back settings that still match. Power stays as it is.\n", "")
}

func TestActivityPartialLaunchAndExternalOverride(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	spk, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { spk.Close() })
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", spk.Port()))
	h.ConfigTOML("default = 'den'\n[tv.den]\nspeaker = 'bar'\nkind = 'lg'\nhost = '" + tv.Host() + "'\n[speaker.bar]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	tv.Set(map[string]any{"clear": true})

	scene(t, h, "invalid", "mute\napp no-such-app-1234\n")

	scene(t, h, "remotepair", "tv vol 5\ntv mute\n")
	scene(t, h, "drift", "app netflix\nvol 13\n")
	scene(t, h, "mask", "vol 6\nvol 11\n")
	prior := spk.State()
	for _, n := range []string{"invalid", "mask"} {
		if got := h.Beam("activity", n); got.Code == 0 || !strings.Contains(got.Err, "activity") {
			t.Fatal("invalid action accepted")
		}
		if spk.State().Muted != prior.Muted || spk.State().Volume != prior.Volume {
			t.Fatal("a later invalid step reached speaker")
		}
	}
	if got := h.Beam("activity", "remotepair"); got.Code != 0 {
		t.Fatalf("room: %s %s", got.Err, got.Out)
	}
	var state lg.State
	tv.State(&state)
	if state.Volume != 5 || !state.Muted {
		t.Fatal("tv. audio did not go to the named TV")
	}
	if got := h.Beam("activity", "stop"); got.Code != 0 {
		t.Fatal(got.Err)
	}
	tv.State(&state)
	if state.Volume != 12 || state.Muted {
		t.Fatal("TV levels or mute were not restored")
	}
	if got := h.Beam("activity", "drift"); got.Code != 0 {
		t.Fatal(got.Err)
	}
	// If a pairing file is replaced in place, same route and alias,
	// neither the old screen nor its old audio output may be touched.
	var names []string
	_ = filepath.WalkDir(h.Path("."), func(path string, e fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".lg-client-key") {
			names = append(names, path)
		}
		return nil
	})
	if len(names) != 1 {
		t.Fatalf("got %d pairings", len(names))
	}
	if err := os.WriteFile(names[0], []byte("new-owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := h.Beam("activity", "stop"); got.Code == 0 || !strings.Contains(got.Err, "changed") || spk.State().Volume != 13 {
		t.Fatal(got.Err, got.Out)
	}
}

func TestActivityWaitLetsTheRemoteThrough(t *testing.T) {
	for _, step := range []string{"app netflix", "input 1"} {
		t.Run(step, func(t *testing.T) {
			h := contract.New(t)
			screen := contract.NewSim(t, func() (contract.Simulator, error) {
				return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
			})
			h.ConfigTOML("default='den'\n[tv.den]\nkind='lg'\nhost='" + screen.Host() + "'\n")
			if r := h.Beam("tv", "vol"); r.Code != 0 {
				t.Fatal(r.Err)
			}
			scene(t, h, "movie", step+"\ntv vol 21\nwait 45\n")
			runner := h.Start("activity", "movie")
			defer func() {
				if !runner.Ended() {
					runner.Signal(syscall.SIGTERM)
					runner.Wait()
				}
			}()
			var state lg.State
			deadline := time.Now().Add(7 * time.Second)
			for {
				screen.State(&state)
				if state.Volume == 21 {
					files, _ := filepath.Glob(h.Path("state/beam/activities/*.json"))
					if len(files) == 1 {
						bytes, _ := os.ReadFile(files[0])
						if strings.Count(string(bytes), `"confirmed"`) >= 2 {
							break
						}
					}
				}
				if runner.Ended() || time.Now().After(deadline) {
					t.Fatal("did not enter wait", runner.Err(), runner.Out())
				}
				time.Sleep(10 * time.Millisecond)
			}
			var failures []string
			check := func(args ...string) {
				t.Helper()
				p := h.Start(args...)
				p.CloseInput()
				until := time.Now().Add(3300 * time.Millisecond)
				for !p.Ended() && time.Now().Before(until) {
					time.Sleep(time.Millisecond * 10)
				}
				if !p.Ended() {
					p.Signal(syscall.SIGTERM)
					failures = append(failures, args[0]+" blocked")
				}
				if r := p.Wait(); r.Code != 0 {
					failures = append(failures, args[0]+": "+r.Err)
				}
			}
			check("key", "left")
			check("app", "youtube")
			check("input", "2")
			check("tv", "vol", "28")
			if runner.Ended() {
				t.Fatal("activity ended during the wait", runner.Err())
			}
			runner.Signal(syscall.SIGTERM)
			runner.Wait()
			if len(failures) > 0 {
				t.Fatal(failures)
			}
			if r := h.Beam("activity", "stop"); r.Code != 0 || !strings.Contains(r.Out, "changed") {
				t.Fatal("didn't notice the manual selection", r.Out, r.Err)
			}
			screen.State(&state)
			if state.App != "com.webos.app.hdmi2" || state.Volume != 28 {
				t.Fatalf("restored over the new selection: %q %d", state.App, state.Volume)
			}
		})
	}
}

func TestActivityTenPipeKeys(t *testing.T) {
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.ConfigTOML("default='den'\n[tv.den]\nkind='lg'\nhost='" + tv.Host() + "'\n")
	if r := h.Beam("tv", "vol"); r.Code != 0 {
		t.Fatal(r.Err)
	}
	tv.Set(map[string]any{"clear": true})
	start := time.Now()
	p := h.Start("pipe")
	p.Write(strings.Repeat("key left\n", 10))
	p.CloseInput()
	r := p.Wait()
	var st lg.State
	tv.State(&st)
	if r.Code != 0 || len(st.Keys) != 10 {
		t.Fatal("expected ten LG arrows", len(st.Keys), r.Err)
	}
	t.Logf("ten pipe keys including process start and connection: %s", time.Since(start))
}

// The guide's movie scene works as an activity too, with the TV off: it's woken as the plain scene wakes
// it, which the record leaves out, as stopping never turns a TV off.
func TestActivityWakesTheTVForTheGuidesScene(t *testing.T) {
	h := contract.New(t)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.ConfigTOML("default='den'\n[tv.den]\nkind='lg'\nhost='" + tv.Host() + "'\nmac='" + lg.DefaultMAC + "'\n")
	if r := h.Beam("tv", "vol"); r.Code != 0 {
		t.Fatal(r.Err)
	}
	scene(t, h, "movie", "tv on\nwait-tv\nvol 28\ntv app netflix\n")
	var state lg.State
	for _, off := range []bool{true, false} {
		if off {
			tv.Set(map[string]any{"power": "off"})
		}
		if r := h.Beam("activity", "movie", "--plan"); r.Code != 0 || !strings.Contains(r.Out, "wait-tv") {
			t.Fatalf("off %t, the plan: %d %s %s", off, r.Code, r.Out, r.Err)
		}
		if tv.State(&state); off != (state.Power == "off") {
			t.Fatal("the plan touched the power:", state.Power)
		}
		run := h.Start("activity", "movie")
		if off {
			h.Until("the activity to wait for the TV", func() bool { return run.Ended() || strings.Contains(run.Out(), "waiting for the TV") })
			tv.Set(map[string]any{"power": "on"})
		}
		if r := run.Wait(); r.Code != 0 {
			t.Fatalf("off %t: %d %s %s", off, r.Code, r.Out, r.Err)
		}
		if tv.State(&state); state.App != "netflix" || state.Volume != 28 {
			t.Fatalf("off %t: the TV has %s at %d", off, state.App, state.Volume)
		}
		if r := h.Beam("activity", "stop"); r.Code != 0 {
			t.Fatal(r.Out, r.Err)
		}
		if tv.State(&state); state.App == "netflix" || state.Volume != 12 || state.Power != "Active" {
			t.Fatalf("off %t: stopping left %s at %d, %s", off, state.App, state.Volume, state.Power)
		}
	}
}
