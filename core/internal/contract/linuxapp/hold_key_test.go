//go:build linux

package linuxapp

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Holding a key in the remote (#189): as on the Mac, a TV that takes a long press gets one, and on
// the others an arrow or a volume key repeats. The keyboard and the mouse are Qt's own events in the
// real window; the fixture beam writes down what the TV's pipe is sent.

// longPresses is what an Android TV's pipe says when it's ready.
const longPresses = `{"ready":true,"keyboard":true,"pad":"dpad","hold_keys":["UP","DOWN","LEFT","RIGHT","ENTER","HOME","BACK"]}`

type hand struct {
	*smoke
	marks int
	read  int // how many of the pipe's lines were looked at
}

// newHand is the remote's copy with a hand on its keys and buttons, on a TV whose pipe says this
// when it's ready ("" is an LG's).
func newHand(t *testing.T, ready string) *hand {
	t.Helper()
	s := &hand{smoke: newSmoke(t)}
	s.withProbes()
	edit := func(file string, pairs ...string) {
		t.Helper()
		path := filepath.Join(s.app, file)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		for i := 0; i < len(pairs); i += 2 {
			if strings.Count(text, pairs[i]) != 1 {
				t.Fatalf("not one %q in %s", pairs[i], file)
			}
			text = strings.Replace(text, pairs[i], pairs[i+1], 1)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("RemoteWindow.qml", "import QtQuick\n", "import QtQuick\nimport QtTest\n",
		"      id: scope\n", "      id: scope\n      TestEvent { id: testEvent }\n",
		"  function key(name) {", `  readonly property bool testActive: scope.Window.active
  function testButton(item, name) {
    if (item.keyName === name && item.glyph !== undefined) return item
    for (let i = 0; i < item.children.length; i++) {
      let found = testButton(item.children[i], name)
      if (found) return found
    }
    return null
  }
  // One thing after the other, with no time in between: "down RIGHT;up RIGHT" is a tap
  function testHand(moves) {
    let keys = { UP: Qt.Key_Up, DOWN: Qt.Key_Down, LEFT: Qt.Key_Left, RIGHT: Qt.Key_Right, ENTER: Qt.Key_Return, BACK: Qt.Key_Backspace,
                 HOME: Qt.Key_Home, H: Qt.Key_H, M: Qt.Key_M, P: Qt.Key_P, C: Qt.Key_C, I: Qt.Key_I, SPACE: Qt.Key_Space, PLUS: Qt.Key_Plus }
    let texts = { SPACE: " ", PLUS: "+", ENTER: "\r", H: "h", M: "m", P: "p", C: "c", I: "i" }
    moves.split(";").forEach(function(move) {
      let what = move.split(" ")[0], name = move.split(" ")[1], button = testButton(scope, name), left = Qt.LeftButton
      if (what === "down") testEvent.keyPress(keys[name], Qt.NoModifier, 0)
      else if (what === "up") testEvent.keyRelease(keys[name], Qt.NoModifier, 0)
      else if (what === "again") scope.keyDown({ key: keys[name], text: texts[name] || "", modifiers: 0, isAutoRepeat: true, accepted: false })
      else if (what === "press") testEvent.mousePress(button, button.width / 2, button.height / 2, left, Qt.NoModifier, 0)
      else if (what === "off") testEvent.mouseMove(button, button.width / 2, -3 * button.height, 0, left, Qt.NoModifier)
      else if (what === "lift") testEvent.mouseRelease(button, button.width / 2, button.height / 2, left, Qt.NoModifier, 0)
      else if (what === "liftoff") testEvent.mouseRelease(button, button.width / 2, -3 * button.height, left, Qt.NoModifier, 0)
      else if (what === "type") typeBox.forceActiveFocus()
      else if (what === "leave") leaveTextBox()
      else if (what === "help") toggleHelp()
      else if (what === "older") pressing.since -= 30000
      else if (what === "stuck") { pressing.since -= 1100; pressing.last -= 1100 }
      else if (what === "front") scope.Window.window.requestActivate()
      else if (what === "tab") tab = name.toLowerCase()
      else if (what === "send") send("click")
      else if (what === "mark") pipe.write("mark " + name + "\n")
      else throw Error("no " + what)
    })
  }
  function key(name) {`)
	edit("shell.qml", "    function testHoldPad(): void {", `    function testHand(moves: string): string { remoteLoader.item.testHand(moves); return "done" }
    function testActive(): string { return String(remoteLoader.item.testActive) }
    function testHoldPad(): void {`)
	const says, begins = `    echo '{"ready":true,"pad":"pointer"}'` + "\n", `  "tv pipe")` + "\n"
	beam := strings.Replace(fakeBeam, begins, begins+`    echo $$ > "$HOME/pipe-$tv"`+"\n", 1)
	if ready != "" {
		beam = strings.Replace(beam, says, "    echo '"+ready+"'\n", 1)
	}
	if ready != "" && !strings.Contains(beam, ready) || !strings.Contains(beam, "pipe-$tv") {
		t.Fatal("the fixture's pipe is another")
	}
	s.write("bin/beam", beam, 0755)
	return s
}

func (s *hand) open() {
	s.t.Helper()
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	s.until("the window has the keyboard", s.active)
}

func (s *hand) active() bool { out, err := s.ipc("testActive"); return err == nil && out == "true" }

func (s *hand) does(moves string) {
	s.t.Helper()
	if out, err := s.ipc("testHand", moves); err != nil || out != "done" {
		s.t.Fatalf("%s: %q (%v)\n%s", moves, out, err, s.log())
	}
}

func (s *hand) sent() []string {
	b, _ := os.ReadFile(filepath.Join(s.home, "keys-living_room"))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// holds waits until the TV was sent this line at least so often since the last look.
func (s *hand) holds(line string, times int) {
	s.t.Helper()
	s.until(fmt.Sprintf("%d times %q", times, line), func() bool {
		n := 0
		for _, l := range s.sent()[min(s.read, len(s.sent())):] {
			if l == line {
				n++
			}
		}
		return n >= times
	})
}

// got is what the TV was sent since the last look, and nothing may follow it: a hold is over.
func (s *hand) got() []string {
	s.t.Helper()
	s.marks++
	mark := "mark " + strconv.Itoa(s.marks)
	s.does(mark)
	s.until(mark, func() bool { return slices.Contains(s.sent(), mark) })
	time.Sleep(700 * time.Millisecond)
	lines := s.sent()
	at := slices.Index(lines, mark)
	if more := lines[at+1:]; len(more) > 0 {
		s.t.Errorf("after it was over the TV was still sent %q", more)
	}
	lines, s.read = lines[s.read:at], len(lines)
	return lines
}

func (s *hand) wants(what string, want ...string) {
	s.t.Helper()
	if got := s.got(); !slices.Equal(got, want) {
		s.t.Errorf("%s: the TV was sent %q, want %q", what, got, want)
	}
}

// repeated is a hold that went as single presses, however many it was time for.
func (s *hand) repeated(what, line string) {
	s.t.Helper()
	if got := s.got(); len(got) < 3 || slices.ContainsFunc(got, func(l string) bool { return l != line }) {
		s.t.Errorf("%s: the TV was sent %q, want %q over and over", what, got, line)
	}
}

func TestAHeldKeyRepeatsOnATVWithoutLongPresses(t *testing.T) {
	t.Parallel()
	s := newHand(t, "")
	s.open()
	s.does("down UP;up UP")
	s.wants("an arrow tapped", "key UP")
	s.does("press UP;lift UP")
	s.wants("an arrow clicked", "key UP")
	s.does("type;down DOWN;up DOWN")
	s.wants("out of the box to type in", "key DOWN")
	for _, name := range []string{"UP", "DOWN", "LEFT", "RIGHT"} {
		s.does("down " + name)
		s.holds("key "+name, 3)
		s.does("up " + name)
		s.repeated(name+" held on the keyboard", "key "+name)
	}
	for _, name := range []string{"RIGHT", "VOLUMEUP", "VOLUMEDOWN"} {
		s.does("press " + name)
		s.holds("key "+name, 3)
		s.does("lift " + name)
		s.repeated(name+" held with the mouse", "key "+name)
	}
	// The rest go once, however long they're held
	for _, name := range []string{"ENTER", "BACK", "HOME"} {
		for _, how := range [][2]string{{"down ", "up "}, {"press ", "lift "}} {
			s.does(how[0] + name)
			time.Sleep(700 * time.Millisecond)
			s.does(how[1] + name)
			s.wants(how[0]+name+" for a while", "key "+name)
		}
	}
	s.does("down H;up H")
	s.wants("h", "key HOME")
	for _, name := range []string{"MENU", "MUTE"} {
		s.does("press " + name + ";lift " + name)
		s.wants(name+" clicked", "key "+name)
		s.does("press " + name + ";off " + name + ";liftoff " + name)
		s.wants(name + " slipped off")
	}
	s.quit()
}

func TestAHeldKeyIsALongPressWhereTheTVTakesOne(t *testing.T) {
	t.Parallel()
	s := newHand(t, longPresses)
	s.open()
	s.does("down ENTER;up ENTER")
	s.wants("OK tapped", "key ENTER")
	s.does("press RIGHT;lift RIGHT")
	s.wants("an arrow clicked", "key RIGHT")
	s.does("type;down DOWN;up DOWN")
	s.wants("out of the box to type in", "key DOWN")
	for _, name := range []string{"ENTER", "HOME", "BACK", "RIGHT"} {
		for _, how := range [][2]string{{"down ", "up "}, {"press ", "lift "}} {
			s.does(how[0] + name)
			s.holds("hold "+name, 1)
			time.Sleep(400 * time.Millisecond) // it's held, not pressed again
			s.does(how[1] + name)
			s.wants(how[0]+name+" for a while", "hold "+name, "release "+name)
		}
	}
	s.does("press VOLUMEUP") // each step within the volume limits
	s.holds("key VOLUMEUP", 3)
	s.does("lift VOLUMEUP")
	s.repeated("volume up held", "key VOLUMEUP")
	s.quit()
}

// Whatever ends a hold ends it at once, and letting go later presses nothing.
func TestWhatEndsAHeldKey(t *testing.T) {
	t.Parallel()
	for _, tv := range []struct{ name, ready string }{{"long presses", longPresses}, {"none", ""}} {
		t.Run(tv.name, func(t *testing.T) {
			t.Parallel()
			s := newHand(t, tv.ready)
			s.open()
			long := tv.ready != ""
			begins := func(how string) {
				t.Helper()
				s.does(how + " RIGHT")
				if long {
					s.holds("hold RIGHT", 1)
				} else {
					s.holds("key RIGHT", 2)
				}
			}
			over := func(what string, after ...string) {
				t.Helper()
				got := s.got()
				if len(got) < len(after) || !slices.Equal(got[len(got)-len(after):], after) {
					t.Errorf("%s: the TV was sent %q, want %q last", what, got, after)
					return
				}
				got = got[:len(got)-len(after)]
				if long && !slices.Equal(got, []string{"hold RIGHT", "release RIGHT"}) ||
					!long && (len(got) < 2 || slices.ContainsFunc(got, func(l string) bool { return l != "key RIGHT" })) {
					t.Errorf("%s: the TV was sent %q", what, got)
				}
			}
			begins("press")
			s.does("off RIGHT")
			over("dragged off the button")
			s.does("liftoff RIGHT")
			s.wants("let go beside it")

			for _, c := range []struct {
				what, does, after string
				sends             []string
			}{
				{"the box to type in", "type", "leave", nil},
				{"the keys' help", "help", "help", nil},
				{"the Cast tab", "tab CAST", "tab REMOTE", nil},
				{"a click on the touchpad", "send", "leave", []string{"click"}},
				{"another key", "down BACK;up BACK", "leave", []string{"key BACK"}},
				{"30 seconds", "older", "leave", nil},
			} {
				begins("down")
				s.does(c.does)
				if c.does == "older" && long { // at the timer's next turn
					s.holds("release RIGHT", 1)
				}
				over(c.what, c.sends...)
				s.does(c.after + ";up RIGHT")
				s.wants("let go after " + c.what)
			}

			begins("down")
			s.call("open", "cast")
			s.until("the caster has the keyboard", func() bool { return !s.active() })
			over("another window")
			s.does("up RIGHT")
			s.wants("let go in another window")
			s.call("toggle", "cast")
			s.does("front")
			s.until("the remote has the keyboard again", s.active)

			// The connection goes, and there's another before the key is let go
			begins("down")
			pid, err := os.ReadFile(filepath.Join(s.home, "pipe-living_room"))
			if err != nil {
				t.Fatal(err)
			}
			n, err := strconv.Atoi(strings.TrimSpace(string(pid)))
			if err != nil {
				t.Fatal(err)
			}
			if err := syscall.Kill(n, syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			s.waitFor("no connection", func(state appState) bool { return !state.Connected })
			s.read = len(s.sent())
			s.waitFor("another connection", func(state appState) bool { return state.Connected })
			time.Sleep(700 * time.Millisecond)
			s.wants("the key still held after a lost connection")
			s.does("up RIGHT")
			s.wants("let go after a lost connection")
			s.does("down UP;up UP")
			s.wants("a new press", "key UP")

			// The window closes, and opens again
			s.call("open", "cast") // the app goes on without the remote
			s.waitFor("the caster", func(state appState) bool { return slices.Contains(state.Windows, "cast") })
			s.does("front")
			s.until("the remote has the keyboard", s.active)
			begins("press")
			s.call("toggle", "remote")
			s.waitFor("closed", func(state appState) bool { return !slices.Contains(state.Windows, "remote") })
			time.Sleep(500 * time.Millisecond)
			s.read = len(s.sent())
			s.call("open", "remote")
			s.waitFor("open again", func(state appState) bool { return state.Connected })
			s.wants("open again")
			s.quit()
		})
	}
}

// A button slipped off at once was no press, and a window that stood still presses nothing late.
func TestAKeyThatWasNoPress(t *testing.T) {
	t.Parallel()
	s := newHand(t, longPresses)
	s.open()
	s.does("press ENTER;off ENTER;liftoff ENTER")
	s.wants("OK slipped off")
	s.does("down ENTER;stuck;up ENTER")
	s.wants("OK let go too late to be a tap")
	s.does("down ENTER;stuck")
	time.Sleep(700 * time.Millisecond)
	s.does("up ENTER")
	s.wants("OK held while the window stood still")
	s.quit()
}

// The keyboard's own repeats: only the volume follows them.
func TestTheKeyboardsRepeatsPressNothing(t *testing.T) {
	t.Parallel()
	s := newHand(t, "")
	s.open()
	for _, name := range []string{"RIGHT", "ENTER", "BACK", "HOME", "H", "I", "SPACE", "M", "P", "C"} {
		s.does("again " + name + ";again " + name + ";again " + name)
	}
	s.wants("a key's repeats")
	for _, call := range s.callsSince(0) {
		if strings.Contains(call, "mute") || strings.HasSuffix(call, "tv off") || strings.HasSuffix(call, "tv on") {
			t.Errorf("a key's repeats ran %q", call)
		}
	}
	s.does("again PLUS;again PLUS")
	s.until("the volume, once", func() bool { return strings.Contains(s.calls(), "vol 22") })
	if strings.Contains(s.calls(), "vol 17") {
		t.Errorf("each repeat of + is a command of its own:\n%s", s.calls())
	}
	s.quit()
}

// A key held on one TV is nothing to the next.
func TestAKeyHeldWhileTheTVChanges(t *testing.T) {
	t.Parallel()
	s := newHand(t, longPresses)
	s.write("status-den.json", twoTVStatus("den"), 0600)
	s.write("status-bedroom.json", twoTVStatus("bedroom"), 0600)
	s.write("status.json", twoTVStatus("den"), 0600)
	s.start("remote", "BEAM_TV=den")
	s.waitFor("den", func(state appState) bool { return state.Connected && state.Target == "den" })
	s.until("the window has the keyboard", s.active)
	s.does("down RIGHT")
	s.until("the hold on den", func() bool { return slices.Contains(s.keysFor("den"), "hold") })
	s.call("request", `{"v":1,"id":"held","window":"remote","device":{"type":"tv","name":"bedroom"}}`)
	id := s.waitFor("the question", func(state appState) bool { return state.PendingID != "" }).PendingID
	s.call("testAccept", id)
	s.waitFor("bedroom", func(state appState) bool { return state.Connected && state.Target == "bedroom" })
	time.Sleep(700 * time.Millisecond)
	s.does("up RIGHT")
	s.does("down UP;up UP")
	s.until("a new press", func() bool { return len(s.keysFor("bedroom")) > 0 })
	if got := s.keysFor("bedroom"); !slices.Equal(got, []string{"UP"}) {
		t.Errorf("bedroom was sent %q for a key held on den", got)
	}
	s.quit()
}
