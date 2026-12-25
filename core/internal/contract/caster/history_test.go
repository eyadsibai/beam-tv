//go:build linux || darwin

package caster

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// A place outlives the queue: clear, remove, another video, and the service's end.
func TestPositionsOutliveTheQueue(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	for _, leave := range [][]string{{"clear"}, {"remove", "1"}, {"play", b}, {"quit"}} {
		f.play("--from-start", a)
		f.ok("seek", "200")
		f.ok(leave...)
		f.setTV(f.tv, object{"clear": true})
		st := f.play(a)
		if !inRange(st["resumed_from"], 200, 220) || !slices.Contains(f.actions(), "Seek") {
			t.Errorf("after %s: resumed from %v; the TV did %q", leave[0], st["resumed_from"], f.actions())
		}
	}
}

func TestFromStart(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	direct, converted := f.video("a.mp4", nil, nil), f.video("b.avi", nil, aviProbe())
	for _, film := range []string{direct, converted} {
		f.play(film)
		f.ok("seek", "200")
		f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 200 }})
		f.ok("stop")
		f.setTV(f.tv, object{"clear": true})
		st := f.play("--from-start", film)
		if num(st["resumed_from"]) != 0 || slices.Contains(f.actions(), "Seek") || strings.Contains(f.tv.State().URI, "?t=") && !strings.Contains(f.tv.State().URI, "?t=0&") {
			t.Errorf("%s: resumed from %v; the TV did %q with %s", film, st["resumed_from"], f.actions(), f.tv.State().URI)
		}
		f.Within(30*time.Second, "its new place", func() bool { return num(obj(f.saved("positions.json")[film])["pos"]) < 30 })
	}
	// Once: after that it goes on from where it was stopped
	f.ok("seek", "300")
	f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 300 }})
	f.ok("stop")
	f.ok("resume")
	f.until(object{"state": "playing", "resumed_from": func(v any) bool { return num(v) >= 300 }})
	f.fails("unknown option --from-begin", "play", "--from-begin", direct)
}

// Queued to play from its start, it does when its turn comes, also in another service.
func TestFromStartWaitsForItsTurn(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.play(b)
	f.ok("seek", "200")
	f.ok("stop")
	f.play(a)
	f.ok("add", "--from-start", b)
	f.ok("quit")
	f.ok("jump", "2")
	equal(t, num(f.until(object{"state": "playing", "title": "b.mp4"})["resumed_from"]), 0)
}

func TestAnotherFileInItsPlace(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	film := f.video("a.mp4", nil, nil)
	f.play(film)
	f.ok("seek", "200")
	f.ok("stop")
	later := time.Now().Add(time.Hour)
	must(t, os.Chtimes(film, later, later))
	f.setTV(f.tv, object{"clear": true})
	st := f.play(film)
	equal(t, num(st["resumed_from"]), 0)
	equal(t, st["message"], "The file isn't the one that was stopped at 3:20: it plays from its start")
	if slices.Contains(f.actions(), "Seek") {
		t.Error("the TV was taken to the other file's place")
	}
}

// The history needs no settings, TV or service, and starts none.
func TestHistory(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	film := f.video("private folder/a.mp4", nil, nil)
	f.play(film)
	f.ok("seek", "200")
	f.ok("quit")
	f.setTV(f.tv, object{"clear": true})
	config := f.Path("config/beam/config.toml")
	was, err := os.ReadFile(config)
	must(t, err)
	must(t, os.WriteFile(config, []byte("not = = toml"), 0o600))
	line := regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d  3:2\d of 10:00  a\.mp4\n$`)
	for name, got := range map[string]*contract.Result{"cast": f.cast("history"), "beam": f.beamCast("history")} {
		if got.Code != 0 || got.Err != "" || !line.MatchString(got.Out) {
			t.Errorf("%s: %d %q %q", name, got.Code, got.Out, got.Err)
		}
	}
	f.beamCast("history", "--all").Want(1, "", "beam: usage: rimokon cast history [--clear]\n")
	if got := f.beamCast("history", "--clear"); got.Code != 0 || !strings.Contains(got.Out, "The history is empty") {
		t.Errorf("%d %q %q", got.Code, got.Out, got.Err)
	}
	f.beamCast("history").Want(0, "Nothing has been cast yet.\n", "")
	equal(t, f.tv.State().Actions, []string{})
	if socks, _ := filepath.Glob(f.Path("run/*/cast*/*.sock")); len(socks) != 0 {
		t.Error("it started a service:", socks)
	}
	must(t, os.WriteFile(config, was, 0o600))
	equal(t, num(f.play(film)["resumed_from"]), 0)
	// Nothing of it goes in the log
	filepath.Walk(f.Path("state"), func(path string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(path, ".log") {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "private folder") {
				t.Errorf("%s has the folder's name", path)
			}
		}
		return nil
	})
}

// Music has the same places as video, and is told the same way when they don't count.
func TestMusicGoesOnTheSameWay(t *testing.T) {
	for _, tc := range []struct{ name, codec string }{{"song.mp3", "mp3"}, {"song.flac", "flac"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.clockStands()
			song := f.video(tc.name, nil, musicProbe(tc.codec, tc.codec))
			seek := func() {
				t.Helper()
				f.ok("seek", "100")
				f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 100 }})
			}
			f.play(song)
			seek()
			f.ok("stop")
			equal(t, num(f.play(song)["resumed_from"]), 100)
			f.ok("stop")
			equal(t, num(f.play("--from-start", song)["resumed_from"]), 0)
			seek()
			f.ok("stop")
			later := time.Now().Add(time.Hour)
			must(t, os.Chtimes(song, later, later))
			st := f.play(song)
			equal(t, num(st["resumed_from"]), 0)
			equal(t, st["message"], "The file isn't the one that was stopped at 1:40: it plays from its start")
		})
	}
}
