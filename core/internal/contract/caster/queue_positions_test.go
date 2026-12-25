//go:build linux || darwin

package caster

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func (f *fixture) three() []string {
	return []string{f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil), f.video("c.mp4", nil, nil)}
}

func TestQueueFolderOrdering(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"ep 10.mkv", "ep 2.mp4", "Ep 1.webm", ".hidden.mp4", "notes.txt", "ep 3.MOV"} {
		f.video("show/"+name, nil, nil)
	}
	must(t, os.Mkdir(f.Path("Videos/show/extras.mkv"), 0o700))
	order := []string{"Ep 1.webm", "ep 2.mp4", "ep 3.MOV", "ep 10.mkv"}
	show := f.Path("Videos/show")
	f.playWant(object{"index": 0}, show)
	equal(t, f.titles(), order)
	f.playWant(object{"index": 2, "title": "ep 3.MOV"}, "--folder", f.Path("Videos/show/ep 3.MOV"))
	equal(t, f.titles(), order)
	f.playWant(object{"index": 0}, f.Path("Videos/show/ep 3.MOV"))
	equal(t, f.titles(), []string{"ep 3.MOV"})
}

func TestQueueAdd(t *testing.T) {
	f := newFixture(t)
	v := f.three()
	f.ok("add", v[0])
	f.until(object{"state": "playing", "title": "a.mp4"})
	f.ok("add", v[1])
	equal(t, f.status()["title"], "a.mp4")
	equal(t, f.titles(), []string{"a.mp4", "b.mp4"})
	f.ok("stop")
	f.Input(v[2]+"\n").Run("cast", "add", "--stdin").Did("", "")
	f.until(object{"state": "playing", "title": "c.mp4", "index": 2})
	equal(t, f.titles(), []string{"a.mp4", "b.mp4", "c.mp4"})
	equal(t, count(f.actions(), "SetAVTransportURI"), 2)
}

func TestQueueNextPrevJump(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	f.play(f.three()...)
	for _, row := range []struct {
		args  []string
		title string
	}{
		{[]string{"next"}, "b.mp4"}, {[]string{"next"}, "c.mp4"}, {[]string{"next"}, "c.mp4"}, {[]string{"prev"}, "b.mp4"}, {[]string{"jump", "1"}, "a.mp4"}, {[]string{"prev"}, "a.mp4"}, {[]string{"jump", "3"}, "c.mp4"}, {[]string{"jump", "4"}, "c.mp4"}, {[]string{"jump", "0"}, "c.mp4"},
	} {
		f.ok(row.args...)
		f.until(object{"state": "playing", "title": row.title})
	}
	equal(t, count(f.actions(), "SetAVTransportURI"), 6)
	f.fails("can't read 'two' as a video's number; cast status lists them", "jump", "two")
}

func TestQueuePrevClockFollowsForTwelveSeconds(t *testing.T) {
	f := newFixture(t)
	f.play(f.three()...)
	f.ok("next")
	f.ok("prev")
	f.until(object{"state": "playing", "title": "a.mp4", "index": 0})
	// The TV can report that it is transitioning while it is already playing.
	// Its real position and reported RelTime continue to advance.
	f.tv.ReportTransitionBetween(5, 10)
	end := time.Now().Add(12 * time.Second)
	for time.Now().Before(end) {
		state := f.status()
		actual := float64(f.tv.State().Position)
		if state["title"] != "a.mp4" || state["state"] != "playing" || math.Abs(float64(num(state["position"]))-actual) > 2 {
			t.Errorf("prev: title %v, state %v, position %v; TV position %.0f", state["title"], state["state"], state["position"], actual)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestQueuePrevGoesToStartFirst(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	f.play(f.three()...)
	f.ok("next")
	f.until(object{"state": "playing", "index": 1})
	f.ok("seek", "100")
	f.ok("prev")
	st := f.status()
	if !inRange(st["position"], 0, 20) {
		t.Errorf("prev position %v", st["position"])
	}
	equal(t, st["index"], 1)
	f.ok("prev")
	f.until(object{"state": "playing", "index": 0})
}

func TestQueueRemoveAndMove(t *testing.T) {
	f := newFixture(t)
	f.play(f.three()...)
	f.ok("move", "1", "3")
	equal(t, f.titles(), []string{"b.mp4", "c.mp4", "a.mp4"})
	equal(t, f.status()["index"], 2)
	f.ok("remove", "1")
	equal(t, f.titles(), []string{"c.mp4", "a.mp4"})
	equal(t, f.status()["index"], 1)
	f.ok("move", "1", "9")
	f.ok("remove", "9")
	equal(t, f.titles(), []string{"c.mp4", "a.mp4"})
	equal(t, f.actions(), []string{"Stop", "SetAVTransportURI", "Play"})
	f.ok("jump", "1")
	f.until(object{"state": "playing", "title": "c.mp4"})
	f.ok("remove", "1")
	f.until(object{"state": "playing", "title": "a.mp4", "index": 0})
	f.ok("remove", "1")
	st := f.status()
	equal(t, []any{st["state"], st["index"], st["queue"]}, []any{"idle", -1, []any{}})
	equal(t, f.tv.State().State, "STOPPED")
}

// Moving the others past the one that plays: it goes on playing, under its new number, and
// the saved queue says so too.
func TestQueueMoveAroundTheOnePlaying(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	v := append(f.three(), f.video("d.mp4", nil, nil))
	f.play(v...)
	f.ok("jump", "2")
	f.until(object{"state": "playing", "title": "b.mp4", "index": 1})
	for _, step := range []struct {
		from, to string
		titles   []string
		index    int
	}{
		{"1", "3", []string{"b.mp4", "c.mp4", "a.mp4", "d.mp4"}, 0}, // from before it to after it
		{"4", "1", []string{"d.mp4", "b.mp4", "c.mp4", "a.mp4"}, 1}, // from after it to before it
		{"3", "4", []string{"d.mp4", "b.mp4", "a.mp4", "c.mp4"}, 1}, // both after it
		{"1", "2", []string{"b.mp4", "d.mp4", "a.mp4", "c.mp4"}, 0}, // onto its place, from before
		{"3", "1", []string{"a.mp4", "b.mp4", "d.mp4", "c.mp4"}, 1}, // onto the first, from after
	} {
		f.ok("move", step.from, step.to)
		st := f.status()
		equal(t, []any{f.titles(), st["index"], st["title"], st["state"]}, []any{step.titles, step.index, "b.mp4", "playing"})
		saved := f.saved("queue.json")
		equal(t, saved["index"], step.index)
	}
	equal(t, count(f.actions(), "SetAVTransportURI"), 2) // the moves load nothing
}

func TestQueueClear(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	f.play(f.three()...)
	f.ok("clear")
	equal(t, idleFields(f.status()), idle)
	equal(t, f.tv.State().State, "STOPPED")
	f.cast("status").Want(0, "nothing queued\n", "")
	equal(t, f.saved("queue.json"), object{"items": []any{}, "index": -1})
}

func TestQueueCommandsWithNothingQueued(t *testing.T) {
	f := newFixture(t)
	for _, word := range []string{"pause", "next"} {
		f.fails("nothing is playing", word)
		equal(t, f.status()["state"], "idle")
	}
	for _, word := range []string{"resume", "toggle", "prev", "restart", "stop", "clear"} {
		f.ok(word)
		equal(t, f.status()["state"], "idle")
	}
	f.ok("jump", "1")
	f.ok("remove", "1")
	f.fails("nothing is being broadcast; start with: cast play <file|link> --to A,B (or --all)", "resync")
	equal(t, f.tv.State().Actions, []string{})
}

func (f *fixture) stoppedAt(film, at string) object {
	f.ok("seek", at)
	f.ok("stop")
	return obj(f.saved("positions.json")[film])
}

func TestPositionsResumeAndRestart(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	f.play(film)
	p := f.stoppedAt(film, "200")
	if !inRange(p["pos"], 200, 220) {
		t.Errorf("position %v", p)
	}
	if p["t"] == nil || p["watched"] != false || p["title"] != "a.mp4" || num(p["size"]) == 0 || p["mtime"] == nil {
		t.Errorf("position fields %v", p)
	}
	equal(t, p["dur"], 600)
	st := f.playWant(object{"position": func(v any) bool { return num(v) >= 200 }}, film)
	equal(t, st["resumed_from"], p["pos"])
	if !inRange(f.tv.State().Position, 200, 230) {
		t.Errorf("TV did not seek: %v", f.tv.State().Position)
	}
	if !slices.Contains(f.actions(), "Seek") {
		t.Error("TV not sought")
	}
	f.setTV(f.tv, object{"clear": true})
	f.ok("restart")
	st = f.until(object{"state": "playing"})
	equal(t, st["resumed_from"], 0)
	if slices.Contains(f.actions(), "Seek") {
		t.Error("restart sought to old position")
	}
}

func TestPositionsNearStartOrEnd(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	f.play(film)
	if p := f.stoppedAt(film, "15"); !inRange(p["pos"], 15, 30) {
		t.Errorf("saved early position %v", p)
	}
	equal(t, f.play(film)["resumed_from"], 0)
	if p := f.stoppedAt(film, "590"); p["watched"] != true || num(p["pos"]) != 0 {
		t.Errorf("not watched near its end: %v", p)
	}
	equal(t, f.play(film)["resumed_from"], 0)
}

func TestPositionsConvertedVideo(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.avi", nil, aviProbe())
	f.play(film)
	f.ok("seek", "200")
	f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 200 }})
	f.ok("stop")
	pos := obj(f.saved("positions.json")[film])["pos"]
	f.playWant(object{"resumed_from": pos}, film)
	if !strings.Contains(f.tv.State().URI, fmt.Sprintf("?t=%d&", num(pos))) {
		t.Errorf("stream URI %s, position %v", f.tv.State().URI, pos)
	}
}

func TestPositionsSavedWhilePlaying(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	f.play(film)
	f.ok("seek", "300")
	f.Within(45*time.Second, "position saved", func() bool { return num(obj(f.saved("positions.json")[film])["pos"]) >= 300 })
	info, err := os.Stat(f.Path("state/cast/positions.json"))
	must(t, err)
	equal(t, info.Mode().Perm(), os.FileMode(0o600))
}

func TestPositionsNextRemembers(t *testing.T) {
	f := newFixture(t)
	f.clockStands()
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.play(a, b)
	f.ok("seek", "100")
	f.ok("next")
	if p := obj(f.saved("positions.json")[a])["pos"]; !inRange(p, 100, 120) {
		t.Errorf("saved position %v", p)
	}
	f.until(object{"state": "playing", "title": "b.mp4"})
	f.ok("prev")
	f.until(object{"state": "playing", "title": "a.mp4", "resumed_from": func(v any) bool { return num(v) >= 100 }})
}

func TestPositionsThousandNewest(t *testing.T) {
	f := newFixture(t)
	film := f.video("a.mp4", nil, nil)
	must(t, os.MkdirAll(f.Path("state/cast"), 0o700))
	old := object{}
	for i := range 1000 {
		old[fmt.Sprintf("/v/%d.mp4", i)] = object{"pos": 100, "dur": 600, "t": 1000 + i}
	}
	b, err := json.Marshal(old)
	must(t, err)
	f.File("state/cast/positions.json", string(b), 0o600)
	f.play(film)
	f.stoppedAt(film, "200")
	kept := f.saved("positions.json")
	equal(t, len(kept), 1000)
	if kept["/v/0.mp4"] != nil || kept["/v/1.mp4"] == nil || kept[film] == nil {
		t.Error("wrong retained positions")
	}
}

func TestSeveralTVsPlayOnAnother(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	living, bedroom := f.tvs["living"], f.tvs["bedroom"]
	a, b := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)
	f.play(a)
	f.With("BEAM_TV=bedroom").Run("cast", "play", a, b).Did("", "")
	f.until(object{"state": "playing"})
	equal(t, bedroom.State().State, "PLAYING")
	acts := f.actions(living)
	if len(acts) == 0 {
		t.Fatal("first TV received no commands")
	}
	equal(t, []string{living.State().State, acts[len(acts)-1]}, []string{"STOPPED", "Stop"})
	f.With("BEAM_TV=living").Run("cast", "next").Did("", "")
	f.until(object{"state": "playing", "title": "b.mp4"})
	equal(t, []string{bedroom.State().State, living.State().State}, []string{"PLAYING", "STOPPED"})
	f.ok("stop")
	f.ok("resume")
	f.until(object{"state": "playing"})
	equal(t, []string{bedroom.State().State, living.State().State}, []string{"STOPPED", "PLAYING"})
}

func TestSeveralTVsCastHost(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	f.With("CAST_HOST="+f.tvs["bedroom"].Host()).Run("cast", "play", f.video("a.mp4", nil, nil)).Did("", "")
	f.until(object{"state": "playing"})
	equal(t, f.tvs["bedroom"].State().State, "PLAYING")
	equal(t, f.tv.State().Actions, []string{})
}
