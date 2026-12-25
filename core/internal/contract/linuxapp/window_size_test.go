//go:build linux

package linuxapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The remote's height: a TV's controls fill 780, and a speaker's few get a window that fits them.
// Offscreen, Qt gives the window the size it asks for, as a desktop does with a floating one; a
// tiling desktop's own size is another height given to it.

type sized struct {
	Height, Least, Most, Width float64
	Heights                    []float64 // every height it had since the last look
	Top, Bottom, Wide          float64   // the speaker's controls: where they begin and end, and how wide they are
	Picker                     float64   // where the choice of a device begins
	Keys                       float64   // the height that the keys' help needs, while it's shown
}

const noLimit = 16777215

func newSized(t *testing.T) *controls {
	t.Helper()
	s := newSpeakerRemote(t)
	edit := func(file, old, with string) {
		t.Helper()
		path := filepath.Join(s.app, file)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(b), old) != 1 {
			t.Fatalf("not one %q in %s", old, file)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(b), old, with, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("RemoteWindow.qml", "  function key(name) {", `  property var testHeights: []
  Connections { target: win; function onHeightChanged() { win.testHeights = win.testHeights.concat([win.height]) } }
  function testSize() {
    let volume = volumeSlider.parent, top = volume.mapToItem(scope, 0, 0).y
    let picker = Array.from(card.children).find(item => item.visible && item.flow !== undefined && item.move !== undefined)
    let is = { picker: picker ? picker.mapToItem(scope, 0, 0).y : 0, height: height, width: width, least: minimumSize.height, most: maximumSize.height, heights: testHeights,
               top: top, bottom: top + volume.height, wide: volume.width, keys: helpShown ? helpCard.implicitHeight + 2 * helpCard.anchors.margins : 0 }
    testHeights = []
    return JSON.stringify(is)
  }
  function testGiven(size) { scope.Window.window.height = size }
  function key(name) {`)
	edit("shell.qml", "    function testHoldPad(): void {", `    function testSize(): string { return remoteLoader.item.testSize() }
    function testGiven(size: int): void { remoteLoader.item.testGiven(size) }
    function testHelp(): int { remoteLoader.item.toggleHelp(); return 1 }
    function testHoldPad(): void {`)
	return s
}

func (s *controls) size() sized {
	s.t.Helper()
	out, err := s.ipc("testSize")
	var is sized
	if err == nil {
		err = json.Unmarshal([]byte(out), &is)
	}
	if err != nil {
		s.t.Fatalf("size: %q (%v)", out, err)
	}
	return is
}

// settles waits for this height, and gives it time to go on changing.
func (s *controls) settles(what string, ok func(sized) bool) (is sized, heights []float64) {
	s.t.Helper()
	s.until(what, func() bool { is = s.size(); heights = append(heights, is.Heights...); return ok(is) })
	time.Sleep(600 * time.Millisecond)
	is = s.size()
	return is, append(heights, is.Heights...)
}

func (s *controls) speakers(on, playback string, den bool) {
	s.t.Helper()
	text := speakerStatus(on, playback, den, "kitchen", "office")
	s.write("speaker-"+on+".json", text, 0600)
}

func (s *controls) picks(name string) {
	s.t.Helper()
	s.one("testPress", "remote", name)
	s.sees("remote", "the question", func(l looked) bool { return slices.Contains(l.Buttons, "Switch to "+name) })
	s.one("testPress", "remote", "Switch to "+name)
}

func (is sized) isATVs() bool { return is.Height == 780 && is.Least == 680 && is.Most >= noLimit }
func (is sized) fits() bool   { return is.Height > 100 && is.Height < 400 && is.Bottom < is.Height }

func TestTheRemoteOpensAsBigAsASpeakerNeeds(t *testing.T) {
	t.Parallel()
	s := newSized(t)
	s.write("status.json", speakerStatus("kitchen", "PLAYING", false, "kitchen", "office"), 0600)
	s.speakers("kitchen", "PLAYING", false)
	s.start("remote", "BEAM_TV=")
	s.onSpeaker("kitchen", "Speaker")
	is, heights := s.settles("a small window", sized.fits)
	if slices.ContainsFunc(heights, func(h float64) bool { return h > 400 }) {
		t.Errorf("it opened with a TV's size first: %v", heights)
	}
	if is.Least != is.Height {
		t.Errorf("it can be made too small for its controls: %+v", is)
	}
	s.quit()
}

// A speaker that takes long to answer doesn't keep the window waiting; it grows once it's known that
// the speaker can play and pause.
func TestTheRemoteOpensForASlowSpeaker(t *testing.T) {
	t.Parallel()
	s := newSized(t)
	s.write("status.json", speakerStatus("", "", true, "kitchen", "office"), 0600)
	s.speakers("kitchen", "PLAYING", true)
	s.write("hold-status-den", "", 0600)
	s.start("remote", "BEAM_TV=den", "BEAM_WINDOW_SPEAKER=kitchen")
	s.until("beam is asked", func() bool { return s.exists("status-started-den") })
	s.sees("remote", "that it's asking", func(l looked) bool { return l.text("Checking…") })
	before, _ := s.settles("a small window", sized.fits)
	s.write("release-status-den", "", 0600)
	s.sees("remote", "Pause", func(l looked) bool { return slices.Contains(l.Buttons, "Pause") })
	if after, heights := s.settles("room for Pause", func(is sized) bool { return is.Height > before.Height+20 }); len(heights) != 1 || !after.fits() {
		t.Errorf("from %v it went %v: %+v", before.Height, heights, after)
	}
	s.quit()
}

func TestTheRemotesSizeFollowsThePicker(t *testing.T) {
	t.Parallel()
	s := newSized(t)
	s.write("status.json", speakerStatus("", "", true, "kitchen", "office"), 0600)
	s.speakers("kitchen", "PLAYING", true)
	s.speakers("office", "", true)
	s.start("remote", "BEAM_TV=den")
	s.waitFor("den", func(state appState) bool { return state.Connected })
	if is, _ := s.settles("a TV's size", sized.isATVs); len(is.Heights) != 0 {
		t.Errorf("a TV's remote: %+v", is)
	}
	s.picks("kitchen")
	fit, heights := s.settles("a speaker's size", sized.fits)
	if len(heights) != 1 {
		t.Errorf("from the TV to the speaker its height went %v", heights)
	}
	if fit.Least != fit.Height || fit.Most != fit.Height {
		t.Errorf("a desktop that goes by the limits (Hyprland) wouldn't shrink it: %+v", fit)
	}

	// What the speaker does changes its controls, not the window
	for _, status := range []string{
		speakerStatus("kitchen", "PAUSED_PLAYBACK", true, "kitchen", "office"),
		strings.NewReplacer(`"reachable":true,"volume":25`, `"reachable":false,"volume":null`, `"can_play_pause":true`, `"can_play_pause":false`).Replace(speakerStatus("kitchen", "", true, "kitchen", "office")),
		speakerStatus("kitchen", "PLAYING", true, "kitchen", "office"),
	} {
		s.write("speaker-kitchen.json", status, 0600)
		want := "Pause"
		if strings.Contains(status, "PAUSED") {
			want = "Play"
		} else if strings.Contains(status, `"can_play_pause":false`) {
			want = ""
		}
		s.sees("remote", "the next status", func(l looked) bool {
			return slices.Contains(l.Buttons, "Play") == (want == "Play") && slices.Contains(l.Buttons, "Pause") == (want == "Pause")
		})
	}
	if is, heights := s.settles("the same size", sized.fits); len(heights) != 0 || is.Height != fit.Height {
		t.Errorf("a status changed its height: %v, now %v, it was %v", heights, is.Height, fit.Height)
	}

	// The question has its own room, for as long as it's asked
	s.one("testPress", "remote", "office")
	asked, _ := s.settles("room for the question", func(is sized) bool { return is.Height > fit.Height+50 })
	if asked.Bottom >= asked.Height {
		t.Errorf("asked, the volume is outside the window: %+v", asked)
	}
	s.one("testPress", "remote", "Stay on kitchen")
	s.settles("the size before the question", func(is sized) bool { return is.Height == fit.Height })
	// So have the keys
	s.one("testHelp")
	if is, _ := s.settles("the keys", func(is sized) bool { return is.Keys > 0 }); is.Keys > is.Height {
		t.Errorf("the keys are cut off: %+v", is)
	}
	s.one("testHelp")
	s.settles("the size before the keys", func(is sized) bool { return is.Height == fit.Height })

	s.picks("den")
	s.waitFor("den again", func(state appState) bool { return state.Connected })
	if is, _ := s.settles("a TV's size again", sized.isATVs); !is.isATVs() {
		t.Errorf("back on the TV: %+v", is)
	}
	s.quit()
}

// A tiled window, or one the user made another size, keeps its height; the speaker's controls are
// together in the middle of it, no wider than a hand's reach.
func TestTheRemoteKeepsAHeightItWasGiven(t *testing.T) {
	t.Parallel()
	s := newSized(t)
	s.write("status.json", speakerStatus("", "", true, "kitchen", "office"), 0600)
	s.speakers("kitchen", "PLAYING", true)
	s.start("remote", "BEAM_TV=den")
	s.waitFor("den", func(state appState) bool { return state.Connected })
	s.call("testGiven", "1000")
	s.settles("the given size", func(is sized) bool { return is.Height == 1000 })
	s.picks("kitchen")
	s.onSpeaker("kitchen", "Speaker")
	is, heights := s.settles("the speaker", func(is sized) bool { return is.Top > 0 })
	if is.Height != 1000 || len(heights) != 0 || is.Most < noLimit {
		t.Errorf("a window given 1000 went %v: %+v", heights, is)
	}
	if is.Top < 300 || is.Bottom > 700 || is.Wide > 500 {
		t.Errorf("the controls aren't in the middle: %+v", is)
	}
	s.one("testPress", "remote", "office")
	asked := s.sees("remote", "the question", func(l looked) bool { return slices.Contains(l.Buttons, "Stay on kitchen") })
	if !slices.Contains(asked.Buttons, "Pause") {
		t.Errorf("asked, it shows %q", asked.Buttons)
	}
	// The pointer is on the picker: that stays where it is, and the volume makes room below it
	if after, _ := s.settles("the question", func(sized) bool { return true }); after.Picker != is.Picker || after.Top <= is.Top {
		t.Errorf("the question moved the picker from %v to %v", is.Picker, after.Picker)
	}
	s.one("testPress", "remote", "Stay on kitchen")
	s.picks("den")
	s.waitFor("den again", func(state appState) bool { return state.Connected })
	if is, heights := s.settles("the TV", func(is sized) bool { return true }); is.Height != 1000 || len(heights) != 0 {
		t.Errorf("back on the TV a window given 1000 went %v: %+v", heights, is)
	}
	s.quit()
}
