package mpris

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubBeam is a beam that writes the words it's run with to a file, a line each run, and
// a function that waits for those lines.
func stubBeam(t *testing.T, b *bridge) func(want int) []string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	script := filepath.Join(dir, "beam")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$*\" >>\""+runs+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.o.Beam, b.o.Cast = script, script
	return func(want int) []string {
		t.Helper()
		var lines []string
		for range 100 {
			text, _ := os.ReadFile(runs)
			lines = strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(text)), " ", "_"))
			if len(lines) >= want {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond) // and nothing more after it
		text, _ := os.ReadFile(runs)
		return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(text)), " ", "_"))
	}
}

// onTV is a bridge whose TV has a media app in front, playing.
func onTV(t *testing.T) (*bridge, func(int) []string) {
	b, _ := onABus(t)
	b.o.Kind = "lg"
	runs := stubBeam(t, b)
	b.mu.Lock()
	b.tv = tvStatus{known: true, reachable: true, on: true, app: "netflix"}
	b.update()
	b.mu.Unlock()
	return b, runs
}

func status(b *bridge) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.view == nil {
		return ""
	}
	return b.view.status
}

// A call pauses the TV, and its end plays it again.
func TestOnCall_PausesAndResumes(t *testing.T) {
	b, runs := onTV(t)
	b.onCall("start")
	if got := runs(1); strings.Join(got, " ") != "tv_pause" || status(b) != "Paused" {
		t.Fatalf("at the start: ran %q, %s", got, status(b))
	}
	b.onCall("end")
	if got := runs(2); strings.Join(got, " ") != "tv_pause tv_play" || status(b) != "Playing" {
		t.Errorf("at the end: ran %q, %s", got, status(b))
	}
}

// What's cast is paused through the caster.
func TestOnCall_Cast(t *testing.T) {
	b, runs := onTV(t)
	b.mu.Lock()
	b.cast = castState{"state": "playing", "title": "Movie", "src": "/v/a.mkv"}
	b.update()
	b.mu.Unlock()
	b.onCall("start")
	if got := runs(1); strings.Join(got, " ") != "pause" {
		t.Fatalf("at the start: ran %q", got)
	}
	b.mu.Lock()
	b.cast = castState{"state": "paused", "title": "Movie", "src": "/v/a.mkv"} // as the caster says
	b.update()
	b.mu.Unlock()
	b.onCall("end")
	if got := runs(2); strings.Join(got, " ") != "pause resume" {
		t.Errorf("ran %q", got)
	}
}

// What was already paused stays paused, after the call too.
func TestOnCall_AlreadyPaused(t *testing.T) {
	b, runs := onTV(t)
	b.act("Pause")
	b.onCall("start")
	b.onCall("end")
	if got := runs(1); strings.Join(got, " ") != "tv_pause" {
		t.Errorf("ran %q", got)
	}
}

// A key pressed during the call is the last word: the call's end leaves it.
func TestOnCall_AKeyDuringTheCall(t *testing.T) {
	b, runs := onTV(t)
	b.onCall("start")
	runs(1)
	b.act("Play")
	runs(2)
	b.act("Pause")
	runs(3)
	b.onCall("end")
	if got := runs(3); strings.Join(got, " ") != "tv_pause tv_play tv_pause" {
		t.Errorf("ran %q", got)
	}
}

// Another app in front by the call's end isn't played: it wasn't what the call paused.
func TestOnCall_AnotherAppByTheEnd(t *testing.T) {
	b, runs := onTV(t)
	b.onCall("start")
	b.mu.Lock()
	b.tv.app = "youtube.leanback.v4"
	b.assumed = "Paused"
	b.update()
	b.mu.Unlock()
	b.onCall("end")
	if got := runs(1); strings.Join(got, " ") != "tv_pause" {
		t.Errorf("ran %q", got)
	}
}

// Nothing on the TV: a call does nothing.
func TestOnCall_NothingOn(t *testing.T) {
	b, _ := onABus(t)
	runs := stubBeam(t, b)
	b.onCall("start")
	b.onCall("end")
	if got := runs(0); len(got) != 0 {
		t.Errorf("ran %q", got)
	}
}

// The whole way, from pactl: an app on the microphone pauses the TV, and its going plays it.
func TestWatchCalls(t *testing.T) {
	old := micLook
	micLook = 20 * time.Millisecond
	t.Cleanup(func() { micLook = old })
	dir := t.TempDir()
	answer := filepath.Join(dir, "outputs")
	if err := os.WriteFile(filepath.Join(dir, "sources"), []byte(sources), 0o600); err != nil {
		t.Fatal(err)
	}
	pactl := "#!/bin/sh\ncase \"$4\" in source-outputs) cat \"" + answer + "\" ;; sources) cat \"" + filepath.Join(dir, "sources") + "\" ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "pactl"), []byte(pactl), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	say := func(text string) {
		if err := os.WriteFile(answer+".new", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(answer+".new", answer); err != nil {
			t.Fatal(err)
		}
	}
	say(`[]`)
	b, runs := onTV(t)
	b.work.Add(1)
	go b.watchCalls()
	t.Cleanup(func() { b.stop(); b.work.Wait() })

	say(`[{"index": 1, "source": 61, "properties": {"application.name": "Microsoft Teams", "application.process.binary": "teams"}}]`)
	if got := runs(1); strings.Join(got, " ") != "tv_pause" {
		t.Fatalf("on the call: ran %q", got)
	}
	say(`[]`)
	if got := runs(2); strings.Join(got, " ") != "tv_pause tv_play" {
		t.Errorf("after it: ran %q", got)
	}
}
