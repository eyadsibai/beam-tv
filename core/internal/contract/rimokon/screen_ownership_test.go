//go:build linux || darwin

package rimokon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/drivers/chromecast"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
)

type castOwnershipState struct {
	Media struct {
		State   string
		Session int
	}
	Messages []struct{ NS, Type string }
}

func (s castOwnershipState) count(command string) int {
	n := 0
	for _, m := range s.Messages {
		if m.NS == "media" && m.Type == command {
			n++
		}
	}
	return n
}

// The replacement is deliberately delivered between the successful ownership
// observation and the action. Wait for the unsolicited notification to reach
// the real client, rather than trying to win a scheduler race.
func TestScreenCheckOwnedCastControlsDoNotRetarget(t *testing.T) {
	for _, action := range []string{"pause", "stop"} {
		t.Run(action, func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("fixture")) }))
			t.Cleanup(local.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			session, err := chromecast.Connect(ctx, device.Host())
			must(t, err)
			t.Cleanup(session.Close)
			expected := local.URL + "/white.mp4"
			owned, err := session.LoadOwnedVideo(ctx, expected, "White")
			must(t, err)
			must(t, owned.Check(ctx))
			must(t, owned.Control(ctx, "pause"))
			var paused castOwnershipState
			device.State(&paused)
			if paused.Media.State != "PAUSED" {
				t.Fatalf("owned pause didn't work: %s", paused.Media.State)
			}
			must(t, owned.Check(ctx))
			device.Set(map[string]any{"foreign": "load"})
			h.Within(3*time.Second, "replacement observed in Cast client", func() bool {
				st, err := session.Do(3*time.Second, jsonv.NewObject().Set("cmd", "status"))
				return err == nil && st.Get("content") != expected && st.Get("other_app") == true
			})
			var before castOwnershipState
			device.State(&before)
			if before.Media.State != "PLAYING" || before.Media.Session == paused.Media.Session {
				t.Fatalf("foreign fixture not playing a replacement: %+v", before.Media)
			}
			err = owned.Control(ctx, action)
			var after castOwnershipState
			device.State(&after)
			if after.Media.State != "PLAYING" || after.Media.Session != before.Media.Session {
				t.Fatalf("foreign session changed after %s: %+v -> %+v", action, before.Media, after.Media)
			}
			if !errors.Is(err, chromecast.ErrOwnedMediaReplaced) {
				t.Fatalf("expected replacement refusal, got %v", err)
			}
			if before.count("PAUSE") != after.count("PAUSE") || before.count("STOP") != after.count("STOP") {
				t.Fatal("sent an owned media command after the replacement was already observed")
			}
			// Deliberate ordinary commands still address the current user's choice.
			_, err = session.Do(3*time.Second, jsonv.NewObject().Set("cmd", "pause"))
			must(t, err)
			device.State(&after)
			if after.Media.State != "PAUSED" {
				t.Fatal("ordinary pause no longer controls the current media")
			}
			_, err = session.Do(3*time.Second, jsonv.NewObject().Set("cmd", "play"))
			must(t, err)
			owned, err = session.LoadOwnedVideo(ctx, expected, "White")
			must(t, err)
			must(t, owned.Check(ctx))
			must(t, owned.Control(ctx, "stop"))
			var ended castOwnershipState
			device.State(&ended)
			if ended.Media.State != "" {
				t.Fatal("owned stop did not end the pattern")
			}
		})
	}
}

func TestScreenCheckOwnedCastRefusesSameContentAndNewApp(t *testing.T) {
	h := contract.New(t)
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("fixture")) }))
	t.Cleanup(local.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	session, err := chromecast.Connect(ctx, device.Host())
	must(t, err)
	t.Cleanup(session.Close)
	expected := local.URL + "/white.mp4"
	owned, err := session.LoadOwnedVideo(ctx, expected, "White")
	must(t, err)
	must(t, owned.Check(ctx))
	device.Set(map[string]any{"playing": map[string]any{"url": expected, "state": "PLAYING"}})
	var before castOwnershipState
	device.State(&before)
	if err := owned.Control(ctx, "stop"); !errors.Is(err, chromecast.ErrOwnedMediaReplaced) {
		t.Fatalf("same content replaced its session: %v", err)
	}
	var after castOwnershipState
	device.State(&after)
	if after.Media.State != "PLAYING" || after.Media.Session != before.Media.Session || after.count("STOP") != before.count("STOP") {
		t.Fatal("same-content replacement was stopped")
	}
	owned, err = session.LoadOwnedVideo(ctx, expected, "White")
	must(t, err)
	must(t, owned.Check(ctx))
	device.Set(map[string]any{"foreign": "app"})
	h.Within(3*time.Second, "new app notification", func() bool {
		st, err := session.Do(3*time.Second, jsonv.NewObject().Set("cmd", "status"))
		return err == nil && st.Get("other_app") == true
	})
	device.State(&before)
	if err := owned.Control(ctx, "pause"); !errors.Is(err, chromecast.ErrOwnedMediaReplaced) {
		t.Fatalf("app replaced: %v", err)
	}
	device.State(&after)
	if after.count("PAUSE") != before.count("PAUSE") {
		t.Fatal("sent pause to another app")
	}
}

func TestScreenCheckOwnedCastRequiresFreshStatus(t *testing.T) {
	for _, action := range []string{"pause", "stop"} {
		t.Run(action, func(t *testing.T) {
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("fixture")) }))
			t.Cleanup(local.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			session, err := chromecast.Connect(ctx, device.Host())
			must(t, err)
			t.Cleanup(session.Close)
			expected := local.URL + "/white.mp4"
			owned, err := session.LoadOwnedVideo(ctx, expected, "White")
			must(t, err)
			must(t, owned.Check(ctx))
			// No unsolicited announcement. The current media must be learned from
			// the fresh synchronous GET_STATUS rather than the client's old cache.
			device.Set(map[string]any{"foreign": "load", "delay_foreign_announcement": true})
			var before castOwnershipState
			device.State(&before)
			if err := owned.Control(ctx, action); !errors.Is(err, chromecast.ErrOwnedMediaReplaced) {
				t.Fatalf("unannounced replacement: %v", err)
			}
			var after castOwnershipState
			device.State(&after)
			if after.Media.State != "PLAYING" || after.Media.Session != before.Media.Session || after.count("GET_STATUS") <= before.count("GET_STATUS") || after.count("PAUSE") != before.count("PAUSE") || after.count("STOP") != before.count("STOP") {
				t.Fatal("unannounced replacement was not confirmed before control")
			}

		})
	}
}

func TestScreenCheckOwnedCastMissingStatus(t *testing.T) {
	for _, action := range []string{"pause", "stop"} {
		t.Run(action, func(t *testing.T) {
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("fixture")) }))
			t.Cleanup(local.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			session, err := chromecast.Connect(ctx, device.Host())
			must(t, err)
			t.Cleanup(session.Close)
			owned, err := session.LoadOwnedVideo(ctx, local.URL+"/white.mp4", "White")
			must(t, err)
			must(t, owned.Check(ctx))
			var before, after castOwnershipState
			// The device still accepts media control, but withholds GET_STATUS.
			device.Set(map[string]any{"ignore_media_status": true})
			device.State(&before)
			checking, end := context.WithTimeout(ctx, time.Second)
			defer end()
			err = owned.Control(checking, action)
			if !errors.Is(err, chromecast.ErrOwnedMediaUnconfirmed) {
				t.Fatalf("missing status: %v", err)
			}
			device.State(&after)
			if after.Media.State != "PLAYING" || after.Media.Session != before.Media.Session || after.count("GET_STATUS") <= before.count("GET_STATUS") || after.count("PAUSE") != before.count("PAUSE") || after.count("STOP") != before.count("STOP") {
				t.Fatal("media control was issued without a status answer")
			}
			device.Set(map[string]any{"ignore_media_status": false})
			must(t, owned.Control(ctx, "stop"))
		})
	}
}

func TestScreenCheckDoesNotStopUnannouncedReplacementCast(t *testing.T) {
	h := contract.New(t)
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
	h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
	p := h.Start("test-screen")
	waitScreen(t, h, p, "White")
	device.Set(map[string]any{"foreign": "load", "delay_foreign_announcement": true})
	var before castOwnershipState
	device.State(&before)
	p.Write("stop\n")
	p.CloseInput()
	result := p.Wait()
	if result.Code != 0 || !strings.Contains(result.Out, "Another video or app replaced the pattern; ending the check.") {
		t.Fatalf("screen check did not end on the replacement: %+v", result)
	}
	var after castOwnershipState
	device.State(&after)
	if after.Media.State != "PLAYING" || after.Media.Session != before.Media.Session || after.count("STOP") != before.count("STOP") {
		t.Fatal("screen check affected unannounced replacement")
	}
	noScreenResidue(t, h)
}

func TestScreenCheckOwnedCastFinishesLoadOnCancel(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replacement=%t", replace), func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("fixture")) }))
			t.Cleanup(local.Close)
			ctx, end := context.WithTimeout(context.Background(), 20*time.Second)
			defer end()
			session, err := chromecast.Connect(ctx, device.Host())
			must(t, err)
			t.Cleanup(session.Close)
			device.Set(map[string]any{"hold_load_reply": true})
			loading, cancel := context.WithCancel(ctx)
			defer cancel()
			type result struct {
				owner *chromecast.OwnedVideo
				err   error
			}
			done := make(chan result, 1)
			go func() {
				owner, err := session.LoadOwnedVideo(loading, local.URL+"/white.mp4", "White")
				done <- result{owner, err}
			}()
			h.Within(5*time.Second, "pattern loaded without reply", func() bool { var state castOwnershipState; device.State(&state); return state.Media.State == "PLAYING" })
			cancel()
			// No reply has been sent yet. The canceled caller must retain the
			// bounded in-flight LOAD until it learns which media it started.
			select {
			case got := <-done:
				t.Fatalf("lost LOAD identity before reply: %v", got.err)
			case <-time.After(250 * time.Millisecond):
			}
			if replace {
				device.Set(map[string]any{"foreign": "load"})
			}
			var before castOwnershipState
			device.State(&before)
			device.Set(map[string]any{"hold_load_reply": false})
			got := <-done
			if got.owner == nil || !errors.Is(got.err, context.Canceled) {
				t.Fatalf("canceled load did not return its proven identity: %v", got.err)
			}
			stopErr := got.owner.Control(ctx, "stop")
			var after castOwnershipState
			device.State(&after)
			if replace {
				if !errors.Is(stopErr, chromecast.ErrOwnedMediaReplaced) || after.Media.State != "PLAYING" || after.Media.Session != before.Media.Session || after.count("STOP") != before.count("STOP") {
					t.Fatal("cleanup stopped replacement after canceled LOAD")
				}
			} else if stopErr != nil || after.Media.State != "" || after.count("STOP") != before.count("STOP")+1 {
				t.Fatalf("cleanup failed to stop proven pattern: %v", stopErr)
			}
		})
	}
}

func TestScreenCheckCastFinishedPatternCanContinueOrStop(t *testing.T) {
	for _, action := range []string{"next", "stop"} {
		t.Run(action, func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
			h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
			h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
			p := h.Start("test-screen")
			waitScreen(t, h, p, "White")
			p.Write("prev\n")
			waitScreen(t, h, p, "Moving gradient")
			device.Set(map[string]any{"finish": true})
			var before castOwnershipState
			device.State(&before)
			if before.Media.State != "" {
				t.Fatal("moving pattern did not finish in simulator")
			}
			p.Write(action + "\n")
			if action == "next" {
				h.Within(10*time.Second, "white pattern after finished gradient", func() bool { return p.Ended() || strings.Count(p.Out(), "1/9: White") == 2 })
				if p.Ended() {
					t.Fatalf("next after finished pattern ended the check: %s / %s", p.Out(), p.Err())
				}
				// Another sender did not replace the media: next should load
				// the new pattern without issuing STOP for the finished one.
				var advanced castOwnershipState
				device.State(&advanced)
				if advanced.Media.State != "PAUSED" || advanced.count("STOP") != before.count("STOP") {
					t.Fatal("next failed to show the new pattern without stopping finished media")
				}
				device.Set(map[string]any{"finish": true})
				p.Write("stop\n")
			}
			p.CloseInput()
			if result := p.Wait(); result.Code != 0 || result.Err != "" {
				t.Fatalf("finished pattern stop: %+v", result)
			}
			var after castOwnershipState
			device.State(&after)
			if after.count("STOP") != before.count("STOP") {
				t.Fatal("sent STOP to a finished Cast session")
			}
			noScreenResidue(t, h)
		})
	}
}

func TestScreenCheckCastInterruptDuringLoad(t *testing.T) {
	h := contract.New(t)
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
	h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
	device.Set(map[string]any{"hold_load_reply": true})
	p := h.Start("test-screen")
	h.Within(15*time.Second, "pattern playing before LOAD response", func() bool { var state castOwnershipState; device.State(&state); return state.Media.State == "PLAYING" })
	p.Signal(syscall.SIGINT)
	// Deliberately keep the reply pending through the interrupt, as on a
	// receiver which takes a moment to acknowledge LOAD. The direct
	// canceled-context test above covers the exact ordering as well.
	time.Sleep(time.Second)
	if p.Ended() {
		t.Fatalf("screen check exited before delayed reply: %s", p.Err())
	}
	device.Set(map[string]any{"hold_load_reply": false})
	if result := p.Wait(); result.Code != -int(syscall.SIGINT) || strings.Contains(result.Err, "couldn't confirm the TV's current video") {
		t.Fatalf("canceled screen check: %+v", result)
	}
	var after castOwnershipState
	device.State(&after)
	if after.Media.State != "" || after.count("STOP") != 1 {
		t.Fatal("interrupt didn't stop the confirmed pattern")
	}
	noScreenResidue(t, h)
}

func TestScreenCheckOwnedCastLoadTimeoutDoesNotStopUnconfirmedMedia(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupt=%t", interrupt), func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("fixture")) }))
			t.Cleanup(local.Close)
			ctx, end := context.WithTimeout(context.Background(), 15*time.Second)
			defer end()
			// The connection copies the protocol timeout at Dial. Reduce it in
			// this test only so an unanswered LOAD remains a bounded witness.
			old := castv2.RequestTimeout
			castv2.RequestTimeout = 2 * time.Second
			session, err := chromecast.Connect(ctx, device.Host())
			castv2.RequestTimeout = old
			must(t, err)
			t.Cleanup(session.Close)
			device.Set(map[string]any{"hold_load_reply": true})
			loading, cancel := context.WithCancel(ctx)
			defer cancel()
			type result struct {
				owner *chromecast.OwnedVideo
				err   error
			}
			done := make(chan result, 1)
			go func() {
				owner, err := session.LoadOwnedVideo(loading, local.URL+"/white.mp4", "White")
				done <- result{owner, err}
			}()
			h.Within(time.Second, "pattern loaded without reply", func() bool { var state castOwnershipState; device.State(&state); return state.Media.State == "PLAYING" })
			if interrupt {
				cancel()
			}
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("unanswered LOAD outlived its protocol timeout")
			}
			want := chromecast.ErrOwnedMediaUnconfirmed
			if interrupt {
				want = context.Canceled
			}
			if got.owner != nil || !errors.Is(got.err, want) {
				t.Fatalf("unanswered LOAD returned unproved ownership or wrong error: %v", got.err)
			}
			if err := got.owner.Control(ctx, "stop"); !errors.Is(err, chromecast.ErrOwnedMediaUnconfirmed) {
				t.Fatalf("unproved cleanup: %v", err)
			}
			var after castOwnershipState
			device.State(&after)
			if after.Media.State != "PLAYING" || after.count("STOP") != 0 {
				t.Fatal("unanswered LOAD triggered a STOP")
			}
		})
	}
}

func TestScreenCheckCastForeignControlReplyDoesNotRestoreForeground(t *testing.T) {
	for _, collision := range []bool{true, false} {
		t.Run(fmt.Sprintf("foreign=%t", collision), func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h.ConfigTOML("[cast]\ndlna_port = 0\n")
			h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
			// Run the production foreground check in-process so the restoration
			// callback is observable, using only this test's settings and tools.
			for key, value := range map[string]string{"HOME": h.Dir, "PATH": h.Path("bin"), "TMPDIR": h.Path("tmp"), "XDG_CONFIG_HOME": h.Path("config"), "XDG_STATE_HOME": h.Path("state"), "XDG_CACHE_HOME": h.Path("cache"), "XDG_RUNTIME_DIR": h.Path("run"), "BEAM_NO_DISCOVERY": "1", "DLNA_PORT": "0", "NO_PROXY": device.Host(), "no_proxy": device.Host()} {
				t.Setenv(key, value)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			in, write := io.Pipe()
			defer in.Close()
			defer write.Close()
			var output bytes.Buffer
			restored := false
			done := make(chan error, 1)
			go func() {
				done <- caster.ScreenCheck(ctx, device.Host(), true, false, in, &output, func(context.Context) caster.ScreenForeground {
					return caster.ScreenForeground{Current: func(context.Context) (string, error) { return "cast-foreground", nil }, Restore: func(context.Context) error { restored = true; return nil }}
				})
			}()
			h.Within(10*time.Second, "screen pattern paused", func() bool { var state castOwnershipState; device.State(&state); return state.Media.State == "PAUSED" })
			if collision {
				device.Set(map[string]any{"foreign_control_reply": "STOP"})
			}
			_, err := write.Write([]byte("stop\n"))
			must(t, err)
			write.Close()
			must(t, <-done)
			var after castOwnershipState
			device.State(&after)
			if collision {
				if restored {
					t.Fatal("foreign broadcast caused restoration over another sender's video")
				}
				if after.Media.State != "PLAYING" || !strings.Contains(output.String(), "Another video or app replaced the pattern") {
					t.Fatalf("foreign session was not preserved: %s, %s", after.Media.State, output.String())
				}
			} else if !restored || after.Media.State != "" || after.count("STOP") != 1 {
				t.Fatal("a confirmed owned stop did not restore the foreground")
			}
			noScreenResidue(t, h)
		})
	}
}

// A TV that takes PAUSE or STOP, and says for a while that it plays on, is waited for. When it goes
// on for good, the check says so and ends with 1. (#751)
func TestScreenCheckCastSlowToPauseOrStop(t *testing.T) {
	for _, row := range []struct {
		name  string
		slow  map[string]any
		fails string
	}{
		{"pause, 0.1 s", map[string]any{"slow_pause": 0.1}, ""},
		{"pause, 1 s", map[string]any{"slow_pause": 1}, ""},
		{"pause, for good", map[string]any{"slow_pause": 600}, "the TV couldn't hold the solid pattern"},
		{"stop, 0.1 s", map[string]any{"slow_stop": 0.1}, ""},
		{"stop, 1 s", map[string]any{"slow_stop": 1}, ""},
		{"stop, for good", map[string]any{"slow_stop": 600}, "couldn't stop the screen pattern on the TV"},
	} {
		t.Run(row.name, func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
			h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
			h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
			device.Set(row.slow)
			p := h.Start("test-screen")
			var shown castOwnershipState
			if row.name != "pause, for good" {
				waitScreen(t, h, p, "White")
				device.State(&shown)
				if shown.Media.State != "PAUSED" || shown.count("PAUSE") != 1 {
					t.Errorf("shown with the TV at %s, told to pause %d times", shown.Media.State, shown.count("PAUSE"))
				}
				p.Write("stop\n")
			}
			result := p.Wait()
			p.CloseInput()
			if row.fails == "" && (result.Code != 0 || result.Err != "") {
				t.Errorf("%+v", result)
			}
			if row.fails != "" && (result.Code != 1 || !strings.Contains(result.Err, row.fails) || strings.Contains(result.Err, "couldn't confirm")) {
				t.Errorf("%+v", result)
			}
			var after castOwnershipState
			device.State(&after)
			if left := after.Media.State != ""; left != (row.name == "stop, for good") || after.count("STOP") != 1 {
				t.Errorf("the TV is at %q, told to stop %d times", after.Media.State, after.count("STOP"))
			}
			noScreenResidue(t, h)
		})
	}
}

// Another sender's video that starts while the TV is waited for is left alone.
func TestScreenCheckCastReplacedWhileItWaits(t *testing.T) {
	for _, action := range []string{"PAUSE", "STOP"} {
		t.Run(action, func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
			h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
			h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
			device.Set(map[string]any{"slow_" + strings.ToLower(action): 600})
			p := h.Start("test-screen")
			if action == "STOP" {
				waitScreen(t, h, p, "White")
				p.Write("stop\n")
			}
			var state castOwnershipState
			h.Within(20*time.Second, action, func() bool { device.State(&state); return state.count(action) == 1 })
			device.Set(map[string]any{"foreign": "load"})
			result := p.Wait()
			p.CloseInput()
			if result.Code != 0 || !strings.Contains(result.Out, "Another video or app replaced the pattern") {
				t.Errorf("%+v", result)
			}
			var after castOwnershipState
			device.State(&after)
			if after.Media.State != "PLAYING" || after.count(action) != 1 || action == "PAUSE" && after.count("STOP") != 0 {
				t.Errorf("their video is at %q; %d %s, %d STOP", after.Media.State, after.count(action), action, after.count("STOP"))
			}
			noScreenResidue(t, h)
		})
	}
}

// Ctrl-C while the TV is waited for stops the pattern, and blames nothing.
func TestScreenCheckCastInterruptWhileItWaits(t *testing.T) {
	h := contract.New(t)
	device := contract.NewSim(t, func() (contract.Simulator, error) {
		return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
	})
	h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
	h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
	device.Set(map[string]any{"slow_pause": 600})
	p := h.Start("test-screen")
	var state castOwnershipState
	h.Within(20*time.Second, "PAUSE", func() bool { device.State(&state); return state.count("PAUSE") == 1 })
	p.Signal(syscall.SIGINT)
	if result := p.Wait(); result.Code != -int(syscall.SIGINT) || strings.Contains(result.Err, "couldn't") {
		t.Errorf("%+v", result)
	}
	var after castOwnershipState // no media leaves an old one's as it was
	device.State(&after)
	if after.Media.State != "" || after.count("STOP") != 1 {
		t.Errorf("the TV is at %q, told to stop %d times", after.Media.State, after.count("STOP"))
	}
	noScreenResidue(t, h)
}

// When the pattern can't be stopped after a Ctrl-C, it says so by the name it was run as.
func TestScreenCheckSaysWhichProgramLeftThePattern(t *testing.T) {
	for _, name := range []string{"beam", "rimokon"} {
		t.Run(name, func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h = h.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
			h.ConfigTOML("default = 'casttv'\n[cast]\ndlna_port = 0\n[tv.casttv]\nkind = 'chromecast'\nhost = " + contract.TOMLString(device.Host()) + "\n")
			h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
			device.Set(map[string]any{"slow_stop": 600})
			p := h.Script("exec " + name + " test-screen")
			waitScreen(t, h, p, "White")
			p.Signal(syscall.SIGINT)
			if result := p.Wait(); !strings.HasPrefix(result.Err, name+": ") || !strings.Contains(result.Err, "couldn't stop the screen pattern on the TV") {
				t.Errorf("%+v", result)
			}
		})
	}
}

// A TV whose previous app is known gets it back when the check ends while the pattern is still to be
// paused: at a Ctrl-C, and when the TV never pauses. (#751)
func TestScreenCheckCastRestoresTheAppWhenPauseDoesntCome(t *testing.T) {
	for _, interrupt := range []bool{true, false} {
		t.Run(fmt.Sprintf("interrupt=%t", interrupt), func(t *testing.T) {
			h := contract.New(t)
			device := contract.NewSim(t, func() (contract.Simulator, error) {
				return castsim.Start(castsim.Options{Host: contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)})
			})
			h.ConfigTOML("[cast]\ndlna_port = 0\n")
			h.Stub("ffmpeg", `for path do :; done; printf 'simulated pattern' > "$path"`)
			for key, value := range map[string]string{"HOME": h.Dir, "PATH": h.Path("bin"), "TMPDIR": h.Path("tmp"), "XDG_CONFIG_HOME": h.Path("config"), "XDG_STATE_HOME": h.Path("state"), "XDG_CACHE_HOME": h.Path("cache"), "XDG_RUNTIME_DIR": h.Path("run"), "BEAM_NO_DISCOVERY": "1", "DLNA_PORT": "0", "NO_PROXY": device.Host(), "no_proxy": device.Host()} {
				t.Setenv(key, value)
			}
			device.Set(map[string]any{"slow_pause": 600})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			in, write := io.Pipe()
			defer in.Close()
			defer write.Close()
			var output bytes.Buffer
			restored := 0
			done := make(chan error, 1)
			go func() {
				done <- caster.ScreenCheck(ctx, device.Host(), true, false, in, &output, func(context.Context) caster.ScreenForeground {
					return caster.ScreenForeground{Current: func(context.Context) (string, error) { return "cast-foreground", nil }, Restore: func(context.Context) error { restored++; return nil }}
				})
			}()
			if interrupt {
				h.Within(20*time.Second, "PAUSE", func() bool { var state castOwnershipState; device.State(&state); return state.count("PAUSE") == 1 })
				cancel()
			}
			want := "the TV couldn't hold the solid pattern"
			if interrupt {
				want = context.Canceled.Error()
			}
			if err := <-done; err == nil || err.Error() != want {
				t.Errorf("it ended with %q, want %q", err, want)
			}
			if restored != 1 {
				t.Errorf("the app was put back %d times", restored)
			}
			var after castOwnershipState
			device.State(&after)
			if after.Media.State != "" || after.count("STOP") != 1 {
				t.Errorf("the TV is at %q, told to stop %d times", after.Media.State, after.count("STOP"))
			}
			noScreenResidue(t, h)
		})
	}
}
