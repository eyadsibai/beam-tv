package caster

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

var errLoad = &notTaken{"HTTP 500, UPnP error 701"}

// An LG that says it's on isn't woken, nor given the moment a woken one gets; any other is, as
// ever (#690).
func TestFindingATVThatsOn(t *testing.T) {
	const host = "192.0.2.2"
	woken := []string{"tv on", "wait-tv 45"}
	for _, tc := range []struct {
		name, kind, via string
		first           error
		on              bool
		asked, late     bool
		runs            []string
		notes           []string
	}{
		{"on", "lg", "dlna", dlna.ErrDiscoveryTimeout, true, true, true, nil, []string{"Finding the TV…", "Waiting for the TV's player…"}},
		{"off, or unsure", "lg", "dlna", dlna.ErrDiscoveryTimeout, false, true, false, woken, []string{"Finding the TV…", "Waking the TV…"}},
		{"on, with another failure", "lg", "dlna", errors.New("a bad description"), true, true, false, woken, []string{"Finding the TV…", "Waking the TV…"}},
		{"another kind", "samsung", "dlna", dlna.ErrDiscoveryTimeout, true, false, false, woken, []string{"Finding the TV…", "Waking the TV…"}},
		{"over Google Cast", "lg", "chromecast", errors.New("no answer"), true, false, false, woken, []string{"Connecting to the Cast device…", "Waking the TV…"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTable(t)
			f := k.finder
			var asked bool
			var runs, notes []string
			opened := 0
			open := func() (screen, error) {
				if opened++; opened == 1 {
					return nil, tc.first
				}
				return k.tvs[host], nil
			}
			f.kind = func(string) string { return tc.kind }
			f.dlna = func(context.Context, string, int) (screen, error) { return open() }
			f.cast = func(context.Context, string) (screen, string, error) { s, err := open(); return s, "", err }
			answered := make(chan bool)
			f.on = func(_ context.Context, name, at string) bool {
				asked = name == "tv2" && at == host
				close(answered)
				return tc.on
			}
			f.beam = func(_ context.Context, _, _ string, _ time.Duration, args ...string) bool {
				runs = append(runs, strings.Join(args, " "))
				return true
			}
			f.settle = 100 * time.Millisecond
			start := time.Now()
			got, err := f.find(t.Context(), tv{name: "tv2", host: host, via: tc.via}, func(s string) { notes = append(notes, s) })
			took := time.Since(start)
			if err != nil || got.screen == nil {
				t.Fatal(got, err)
			}
			if tc.asked {
				<-answered
			}
			if asked != tc.asked || got.late != tc.late || !slices.Equal(runs, tc.runs) || !slices.Equal(notes, tc.notes) {
				t.Errorf("asked %v, late %v, ran %q, said %q", asked, got.late, runs, notes)
			}
			if settled := took >= f.settle; settled != (tc.runs != nil && tc.via == "dlna") {
				t.Errorf("it took %v", took)
			}
			// The same player, asked for again, isn't new any more
			if again, err := f.find(t.Context(), *got, func(string) {}); err != nil || again.late {
				t.Errorf("found again: %+v, %v", again, err)
			}
		})
	}
}

// One that answers the first request is neither asked nor new.
func TestFindingAPlayerThatAnswersAtOnce(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	k.finder.on = func(context.Context, string, string) bool { t.Error("it was asked whether it's on"); return true }
	k.finder.onAfter = time.Second
	got, err := k.finder.find(t.Context(), tv{name: "tv2", host: "192.0.2.2", via: "dlna"}, func(string) {})
	if err != nil || got.late {
		t.Errorf("%+v, %v", got, err)
	}
}

// A TV that's off says nothing at all to the question, which mustn't hold up its wake: with the
// real waits it's over with the search.
func TestATVThatDoesntSayItsOnIsWokenInTime(t *testing.T) {
	k := newTable(t)
	f := newFinder(nil, nil, false)
	if f.onAfter+onWait > 3*time.Second {
		t.Fatalf("the question may take %v, the search beside it 3 s", f.onAfter+onWait)
	}
	k.finder.kind = func(string) string { return "lg" }
	k.finder.onAfter = f.onAfter
	k.finder.on = func(ctx context.Context, _, _ string) bool { <-ctx.Done(); return false }
	k.finder.dlna = func(ctx context.Context, _ string, _ int) (screen, error) {
		pause(ctx, 3*time.Second)
		return nil, dlna.ErrDiscoveryTimeout
	}
	start := time.Now()
	var woken time.Duration
	ctx, cancel := context.WithCancel(t.Context())
	k.finder.beam = func(context.Context, string, string, time.Duration, ...string) bool {
		woken = time.Since(start)
		cancel()
		return true
	}
	k.finder.find(ctx, tv{name: "tv2", host: "192.0.2.2", via: "dlna"}, func(string) {})
	if woken == 0 || woken > 3300*time.Millisecond {
		t.Errorf("woken after %v", woken)
	}
}

// A cast that's stopped or replaced while the TV is asked ends at once, and wakes nothing.
func TestAStopWhileTheTVIsAskedWhetherItsOn(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	asked, left := make(chan bool), make(chan bool)
	k.finder.on = func(ctx context.Context, _, _ string) bool {
		close(asked)
		<-ctx.Done()
		close(left)
		return true
	}
	k.finder.dlna = func(context.Context, string, int) (screen, error) { return nil, dlna.ErrDiscoveryTimeout }
	k.finder.beam = func(context.Context, string, string, time.Duration, ...string) bool { t.Error("woken"); return true }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := k.finder.find(ctx, tv{name: "tv2", host: "192.0.2.2", via: "dlna"}, func(string) {})
		done <- err
	}()
	<-asked
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Fatal("it goes on")
	}
	<-left
}

// newPlayerOn has the table's LG at host just come up: found at the second request, it refuses
// its first video.
func newPlayerOn(k *table, host string) *stage {
	tv, opened := k.tvs[host], 0
	k.finder.kind = func(string) string { return "lg" }
	k.finder.on = func(context.Context, string, string) bool { return true }
	k.finder.dlna = func(context.Context, string, int) (screen, error) {
		if opened++; opened == 1 {
			return nil, dlna.ErrDiscoveryTimeout
		}
		return tv, nil
	}
	tv.refuse = errLoad
	return tv
}

// next does the next thing that's posted.
func (k *table) next() {
	k.t.Helper()
	select {
	case do := <-k.posted:
		do()
	case <-time.After(10 * time.Second):
		k.t.Fatal("nothing was posted")
	}
}

// Between the two loads the TV isn't followed: what it plays or says isn't about this video. What
// is asked for meanwhile holds for the second load, which is the only one.
func TestCommandsBeforeTheSecondLoad(t *testing.T) {
	const host = "192.0.2.2"
	for _, tc := range []struct {
		name, film string
		do         func(k *table)
		check      func(t *testing.T, k *table, tv *stage)
		told       []string
	}{
		{"nothing", "a.mp4", func(*table) {}, func(*testing.T, *table, *stage) {}, []string{"load", "load"}},
		{"a pause", "a.mp4", func(k *table) { k.do("pause", nil) }, func(t *testing.T, k *table, tv *stage) {
			tv.say = looked{state: "TRANSITIONING"}
			k.after(time.Second)
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second)
			k.is("paused", "")
		}, []string{"load", "load", "pause"}},
		{"a jump", "a.mp4", func(k *table) { k.do("seek", nil, "100") }, func(t *testing.T, k *table, tv *stage) {
			tv.say = looked{state: "TRANSITIONING"}
			k.after(time.Second)
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second)
		}, []string{"load", "load", "seek 100"}},
		{"a jump in a conversion", "old.mp4", func(k *table) { k.do("seek", nil, "100") }, func(t *testing.T, k *table, tv *stage) {
			if k.on.offset != 100 || !strings.Contains(tv.last.url, "100") {
				t.Errorf("it starts at %v: %s", k.on.offset, tv.last.url)
			}
		}, []string{"load", "load"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTable(t)
			tv := newPlayerOn(k, host)
			k.do("play", on(host), k.film(tc.film))
			k.settle()
			k.is("starting", "Starting on the TV…")
			tv.refuse = nil
			tv.say = looked{state: "PLAYING"} // the video before, say
			k.after(time.Second)
			k.is("starting", "Starting on the TV…")
			tc.do(k)
			k.is("starting", "Starting on the TV…")
			for k.attempt.again {
				k.next()
			}
			k.is("starting", "Starting on the TV…")
			tc.check(t, k, tv)
			k.told(tv, tc.told...)
			if !slices.ContainsFunc(k.lines, func(s string) bool { return strings.Contains(s, "didn't take the video ("+errLoad.why+")") }) {
				t.Errorf("logged %q", k.lines)
			}
		})
	}
}

// Another video, or another failure, isn't tried again; and nothing of ours is on the TV to stop.
func TestNoSecondLoad(t *testing.T) {
	const host = "192.0.2.2"
	t.Run("another failure", func(t *testing.T) {
		k := newTable(t)
		tv := newPlayerOn(k, host)
		tv.refuse = errReplaced
		k.do("play", on(host), k.film("a.mp4"))
		k.settle()
		k.is("error", errReplaced.Error())
		k.told(tv, "load")
	})
	t.Run("a third", func(t *testing.T) {
		k := newTable(t)
		tv := newPlayerOn(k, host)
		k.do("play", on(host), k.film("a.mp4"))
		k.settle()
		for k.state == "starting" {
			k.next()
		}
		k.is("error", "The TV refused the video")
		k.told(tv, "load", "load")
	})
	t.Run("replaced meanwhile", func(t *testing.T) {
		k := newTable(t)
		tv := newPlayerOn(k, host)
		k.finder.settle = time.Hour
		k.do("play", on(host), k.film("a.mp4"))
		k.settle()
		k.is("starting", "Starting on the TV…")
		tv.refuse = nil
		k.do("play", on(host), k.film("b.mp4")) // its player is no longer new, nor the wait waited for
		k.settle()
		k.is("starting", "Starting on the TV…")
		if tv.last.title != "b.mp4" {
			t.Errorf("it was given %q", tv.last.title)
		}
		k.told(tv, "load", "load")
	})
}

// A jump while a broadcast's TV waits for its second load is where that starts; it isn't one more.
func TestABroadcastsSecondLoad(t *testing.T) {
	for _, tc := range []struct {
		name  string
		third bool
	}{{"taken", false}, {"refused again", true}} {
		t.Run(tc.name, func(t *testing.T) {
			w, to := newWall(t, "a chromecast cast", "b lg")
			find, opened := w.finder.dlna, 0
			w.finder.kind = func(name string) string { return map[string]string{"a": "chromecast", "b": "lg"}[name] }
			w.finder.on = func(context.Context, string, string) bool { return true }
			w.finder.settle = 300 * time.Millisecond
			w.finder.dlna = func(ctx context.Context, host string, port int) (screen, error) {
				if opened++; opened == 1 {
					return nil, dlna.ErrDiscoveryTimeout
				}
				return find(ctx, host, port)
			}
			b := w.tvs["b"]
			if b.refuses = errLoad; tc.third {
				b.refuse = errLoad
			}
			w.do("play", to, w.film("a.mp4"))
			w.states("a playing", "b starting")
			w.do("seek", nil, "100")
			if tc.third {
				w.states("a playing", "b error")
				if m := text(w.row("b").Get("message")); m != "The TV refused the video" {
					t.Errorf("b says %q", m)
				}
			} else {
				w.states("a playing", "b playing")
			}
			loads := 0
			w.put(func() {
				for _, s := range b.told {
					if s == "load" {
						loads++
					}
				}
			})
			if loads != 2 {
				t.Errorf("b was given it %d times", loads)
			}
			w.do("stop", nil)
		})
	}
}

// A search that ends at once, as with discovery switched off, isn't made over and over.
func TestSearchesForAPlayerKeepTheirDistance(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	k.finder.on = func(context.Context, string, string) bool { return true }
	k.finder.wakeWait = 1500 * time.Millisecond
	searches := 0
	k.finder.dlna = func(context.Context, string, int) (screen, error) { searches++; return nil, dlna.ErrDiscoveryTimeout }
	_, err := k.finder.find(t.Context(), tv{name: "tv2", host: "192.0.2.2", via: "dlna"}, func(string) {})
	if !errors.Is(err, dlna.ErrDiscoveryTimeout) || searches > 4 {
		t.Errorf("%d searches, %v", searches, err)
	}
}
