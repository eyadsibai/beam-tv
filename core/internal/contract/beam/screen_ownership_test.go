//go:build linux || darwin

package beam

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast"
	"github.com/eyadsibai/beam-tv/core/internal/shared/jsonv"
	castsim "github.com/eyadsibai/beam-tv/core/internal/sim/cast"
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
