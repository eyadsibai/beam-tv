//go:build linux || darwin

package caster

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// A check that ends while a pattern still loads, by a Ctrl-C or as the pattern never starts, stops it
// and puts back the app from before, once; but not over an app that has come on since (#769).
func TestAScreenCheckThatEndsAsAPatternLoads(t *testing.T) {
	const before, player, users = "com.webos.app.hdmi1", "the.player", "youtube.leanback.v4"
	const leftIt = "The TV shows another app now, so the one before wasn't put back.\n"
	for _, c := range []struct {
		name     string
		next     bool   // it's the second pattern, the first having shown in an app of the TV's player
		opened   string // the app that's on by then
		restores int
	}{
		{name: "nothing else on", restores: 1},
		{name: "another app opened", opened: users},
		{name: "the next one, in the player's app", next: true, opened: player, restores: 1},
		{name: "the next one, back in the app before", next: true, opened: before, restores: 1},
		{name: "the next one, another app opened", next: true, opened: users},
	} {
		for _, interrupt := range []bool{true, false} {
			t.Run(c.name+map[bool]string{true: ", Ctrl-C", false: ", it never starts"}[interrupt], func(t *testing.T) {
				simtest.Alone(t)
				h := newHome(t)
				t.Setenv("XDG_RUNTIME_DIR", filepath.Dir(h.run))
				t.Setenv("DLNA_PORT", "0")
				t.Setenv("PATH", filepath.Join(h.dir, "bin"))
				script(t, filepath.Join(h.dir, "bin"), "ffmpeg", "for path do :; done; printf 'a pattern' >\"$path\"")
				was := patternWait
				patternWait = 3 * time.Second
				t.Cleanup(func() { patternWait = was })
				load := lg.Load{Held: 500 * time.Millisecond, Unknown: time.Hour}
				if c.next { // one it has played before doesn't load: so the first is, and comes back by its name
					load = lg.Load{Again: 100 * time.Millisecond, Unknown: time.Hour}
				}
				tv, err := lg.Start(lg.Options{DLNA: true, LoadTransition: load})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { tv.Close() })
				if c.next {
					p, err := dlna.FindPlayer(t.Context(), tv.Host(), 0)
					if err != nil {
						t.Fatal(err)
					}
					p.Load(t.Context(), dlna.Video{URL: "http://" + tv.Host() + ":9/file/t/" + screenPatterns[0].file, MIME: "video/mp4"})
					p.Play(t.Context(), time.Second)
				}
				show := func(app string) {
					if err := tv.Set(map[string]any{"app": app}); err != nil {
						t.Error(err)
					}
				}
				show(before)
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				quiet, write := io.Pipe()
				defer write.Close()
				in := io.Reader(quiet)
				if c.next {
					in = io.MultiReader(strings.NewReader("n\n"), quiet)
				}
				var out bytes.Buffer
				restores := 0
				done := make(chan error, 1)
				go func() {
					done <- ScreenCheck(ctx, tv.Host(), false, true, in, &out, func(context.Context) ScreenForeground {
						if c.next {
							show(player)
						}
						return ScreenForeground{App: before,
							Current: func(context.Context) (string, error) { return tv.State().App, nil },
							Restore: func(context.Context) error { restores++; show(before); return nil }}
					})
				}()
				loads := func(file string) {
					t.Helper()
					for end := time.Now().Add(20 * time.Second); !strings.HasSuffix(tv.State().DLNA.URI, file) || tv.State().DLNA.State != "PLAYING"; time.Sleep(5 * time.Millisecond) {
						if time.Now().After(end) || len(done) > 0 {
							cancel()
							t.Fatalf("%s doesn't load: %v; it said %q", file, <-done, out.String())
						}
					}
				}
				if c.next {
					loads(screenPatterns[1].file)
				} else {
					loads(screenPatterns[0].file)
				}
				if c.opened != "" {
					show(c.opened)
				}
				want := "the TV didn't start showing the screen pattern"
				if interrupt {
					want = context.Canceled.Error()
					cancel()
				}
				if err := <-done; err == nil || err.Error() != want {
					t.Errorf("it ended with %q, want %q", err, want)
				}
				st := tv.State()
				if st.DLNA.State != "STOPPED" || restores != c.restores {
					t.Errorf("the pattern is %s, and the app was put back %d times, want %d", st.DLNA.State, restores, c.restores)
				}
				if app := map[bool]string{true: before, false: c.opened}[c.restores > 0]; st.App != app {
					t.Errorf("the TV shows %s, want %s", st.App, app)
				}
				if got := strings.HasSuffix(out.String(), leftIt); got != (c.restores == 0) {
					t.Errorf("it said %q", out.String())
				}
				if left, _ := filepath.Glob(filepath.Join(h.run, "screencheck-*")); len(left) != 0 {
					t.Errorf("left behind: %q", left)
				}
			})
		}
	}
}
