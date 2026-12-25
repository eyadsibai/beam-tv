//go:build linux

package linuxapp

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// looked is what a window shows: its texts, its buttons by their words, how long its seek bars are,
// how many switches and boxes to type in, and the remote's keys and groups of keys.
type looked struct {
	Texts, Buttons  []string
	Rights          []string // the texts that stand at the right
	Tips            []string // of the buttons, as many: one without words has only that
	Switches, Boxes int
	Bars            []float64
	Typing          bool // a box has the keyboard
	Keys, Groups    []lookedKey
	Power, Pad      lookedKey
	Launchers       map[string]lookedKey
}

// lookedKey is a key or a group of them: what it says of itself, and where it is in the window.
type lookedKey struct {
	Width, Height, Radius, X, Y float64
	Tip                         string
}

// controls is the app with both windows open, on a TV and a caster whose words the test gives: what
// `tv pipe` and `cast watch` say is a file for each line. Its controls are used as a click or a drag
// does, by their signals.
type controls struct {
	*smoke
	lines map[string]int
}

func newControls(t *testing.T, env ...string) *controls {
	t.Helper()
	return controlsWith(t, fakeStatus, func(cast string) string { return cast }, env...)
}

// controlsOn is newControls with another status of the devices.
func controlsOn(t *testing.T, status string, env ...string) *controls {
	t.Helper()
	return controlsWith(t, status, func(cast string) string { return cast }, env...)
}

// controlsWith is newControls with another status of the devices, and another caster.
func controlsWith(t *testing.T, status string, change func(cast string) string, env ...string) *controls {
	t.Helper()
	s := &controls{newSmoke(t), map[string]int{}}
	s.write("status.json", status, 0600)
	s.copyApp()
	says := func(who string) string {
		return `n=0; while kill -0 $$ 2>/dev/null; do if [ -e "$HOME/` + who + `-$n" ]; then cat "$HOME/` + who + `-$n"; n=$((n+1)); else sleep 0.05; fi; done`
	}
	replace := func(text, old, with string) string {
		t.Helper()
		if strings.Count(text, old) != 1 {
			t.Fatalf("not one %q", old)
		}
		return strings.Replace(text, old, with, 1)
	}
	s.write("bin/cast", change(replace(fakeCast, `echo '{"state":"idle","queue":[],"index":-1,"position":0,"duration":0}'; exec sleep 600`, says("cast"))), 0755)
	const volume = `    if [ -e "$HOME/volume-$tv" ]; then cat "$HOME/volume-$tv"; fi` + "\n"
	s.write("bin/beam", replace(fakeBeam, volume, volume+"    { "+says("tv")+"; } &\n"), 0755)
	s.withLook()
	s.says("cast", `{"state":"idle","queue":[],"index":-1,"position":0,"duration":0}`)
	s.start("remote", env...)
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	s.call("open", "cast")
	s.waitFor("caster", func(state appState) bool { return slices.Contains(state.Windows, "cast") })
	return s
}

// withLook adds what tells a test what a window shows, and presses its controls.
func (s *smoke) withLook() {
	s.t.Helper()
	path := filepath.Join(s.app, "shell.qml")
	shell, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	const state = "    function state(): string {"
	if strings.Count(string(shell), state) != 1 {
		s.t.Fatalf("not one %q", state)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(shell), state, `    function testAll(surface: string): var {
      let win = surface === "cast" ? casterLoader.item : remoteLoader.item
      if (!win) return []
      let all = [], add = function(item) {
        if (!item.visible) return
        all.push(item)
        for (let i = 0; i < item.children.length; i++) add(item.children[i])
      }
      add(win.contentItem)
      return all
    }
    function testSmallRemote(): void {
      let win = remoteLoader.item.contentItem.Window.window
      win.width = win.minimumWidth
      win.height = win.minimumHeight
    }
    function testLook(surface: string): string {
      let isKey = function(item) { return item.glyph !== undefined && item.keyName !== undefined && item.size !== undefined }
      let shape = function(item, round) {
        let at = item.mapToItem(null, 0, 0)
        return { width: item.width, height: item.height, radius: round.radius, x: at.x, y: at.y, tip: item.tip || "" }
      }
      let found = { texts: [], rights: [], buttons: [], tips: [], switches: 0, boxes: 0, bars: [], keys: [], groups: [], launchers: {}, typing: false }
      testAll(surface).forEach(function(item) {
        let children = Array.from(item.children)
        if (item.primed !== undefined && item.travelled !== undefined) found.pad = shape(item, item)
        if (item.mainAction === true && item.toggled !== undefined) found.power = shape(item, item)
        if (item.iconText !== undefined && item.modelData && (item.modelData.available || item.modelData.show))
          found.launchers[item.text] = shape(item, item)
        if (item.knobSize !== undefined) found.bars.push(item.maximum)
        else if (item.checked !== undefined && item.toggled !== undefined) found.switches++
        else if (item.placeholderText !== undefined) { found.boxes++; if (item.focus) found.typing = true }
        else if (item.iconText !== undefined) { found.buttons.push(item.text || ""); found.tips.push(item.tooltipText || "") }
        else if (isKey(item)) found.keys.push(shape(item, children.find(c => c.radius !== undefined)))
        else if (item.radius !== undefined && children.some(row => Array.from(row.children).some(isKey))) found.groups.push(shape(item, item))
        else if (typeof item.text === "string" && item.font !== undefined) {
          found.texts.push(item.text)
          if (item.effectiveHorizontalAlignment === Text.AlignRight) found.rights.push(item.text)
        }
      })
      return JSON.stringify(found)
    }
    // Out of the box to type in, so that the list has the cursor
    function testLeaveBox(surface: string): int {
      let boxes = testAll(surface).filter(item => item.placeholderText !== undefined)
      boxes.forEach(item => item.focus = false)
      return boxes.length
    }
    function testPress(surface: string, words: string): int {
      let named = testAll(surface).filter(item => item.iconText !== undefined && (item.text === words || !item.text && item.tooltipText === words)
        || item.glyph !== undefined && item.keyName !== undefined && item.tip === words)
      named.forEach(item => item.clicked())
      return named.length
    }
    function testRefreshApps(): void { media.refreshApps(true) }
    function testAsk(): void { media.refresh() }
    function testFill(surface: string, words: string): int {
      let boxes = testAll(surface).filter(item => item.placeholderText !== undefined)
      boxes.forEach(box => box.text = words)
      return boxes.length
    }
    function testDrag(surface: string, length: real, to: real, how: string): int {
      let bars = testAll(surface).filter(item => item.knobSize !== undefined && item.maximum === length)
      bars.forEach(function(bar) {
        if (how === "drag") bar.moved(to)
        else if (how === "cancel") bar.canceled()
        else bar.released(to)
      })
      return bars.length
    }
`+state, 1)), 0600); err != nil {
		s.t.Fatal(err)
	}
}

// says has the TV's pipe ("tv") or the caster ("cast") say this line next.
func (s *controls) says(who, line string) {
	s.t.Helper()
	name := fmt.Sprintf("%s-%d", who, s.lines[who])
	s.lines[who]++
	s.write("new", line+"\n", 0600)
	if err := os.Rename(filepath.Join(s.home, "new"), filepath.Join(s.home, name)); err != nil { // whole at once
		s.t.Fatal(err)
	}
}

// sees waits until the window shows what's wanted, and ends the test if it never does.
func (s *controls) sees(surface, what string, want func(looked) bool) looked {
	s.t.Helper()
	var last string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		out, err := s.ipc("testLook", surface)
		var l looked
		if last = out; err == nil && json.Unmarshal([]byte(out), &l) == nil && want(l) {
			return l
		}
	}
	s.t.Fatalf("the %s window never shows %s; it has %s\n%s", surface, what, last, s.log())
	return looked{}
}

// one is an IPC call that must have found one control.
func (s *controls) one(args ...string) {
	s.t.Helper()
	if out, err := s.ipc(args...); err != nil || out != "1" {
		s.t.Fatalf("%q found %q controls (%v)", args, out, err)
	}
}

func (l looked) text(want string) bool { return slices.Contains(l.Texts, want) }

func appWords(t *testing.T, lang string) map[string]any {
	t.Helper()
	var words map[string]any
	if err := json.Unmarshal([]byte(readSource(t, "apps", "linux", "i18n", lang+".json")), &words); err != nil {
		t.Fatal(err)
	}
	return words
}

// The remote's keys are round, whatever their size, and its groups of keys are pills.
func TestRemoteKeysAreRound(t *testing.T) {
	s := newControls(t)
	l := s.sees("remote", "its keys and groups", func(l looked) bool { return len(l.Keys) > 0 && len(l.Groups) > 0 && l.Keys[0].Width > 0 })
	sizes := map[float64]bool{}
	for _, key := range l.Keys {
		sizes[key.Width] = true
		if key.Width != key.Height || math.Abs(key.Radius-key.Width/2) > 0.5 {
			t.Errorf("a key of %vx%v has corners of %v: it isn't round", key.Width, key.Height, key.Radius)
		}
	}
	if len(sizes) < 3 { // the smaller ones, the arrows and OK
		t.Errorf("keys of the sizes %v, want three", sizes)
	}
	for _, group := range l.Groups {
		if group.Width <= group.Height || math.Abs(group.Radius-group.Height/2) > 0.5 {
			t.Errorf("a group of keys of %vx%v has corners of %v: it isn't a pill", group.Width, group.Height, group.Radius)
		}
	}
	s.quit()
}

// A broadcast's TVs are each shown with what they do, in the app's language: every state that the
// caster gives a TV has its words.
func TestBroadcastStatesHaveWords(t *testing.T) {
	states := []string{"connecting", "starting", "playing", "paused", "stopped", "finished", "error", "skipped"}
	en := appWords(t, "en")
	for _, lang := range []string{"en", "ar"} {
		t.Run(lang, func(t *testing.T) {
			words := appWords(t, lang)
			s := newControls(t, "LANGUAGE="+lang)
			var group, want []string
			for i, state := range states {
				group = append(group, fmt.Sprintf(`{"name":"tv_%d","kind":"dlna","state":%q,"message":"why"}`, i, state))
				word, ok := words["cast.tv."+state].(string)
				if !ok || word == "" || lang != "en" && word == en["cast.tv."+state] {
					t.Errorf("%s has no word for %q", lang, state)
				}
				line := fmt.Sprintf("tv %d · %s", i, word)
				if i >= 2 && state != "stopped" && state != "finished" { // the caster says why, or what the TV refused
					line += " · why"
				}
				want = append(want, line)
			}
			s.says("cast", `{"state":"playing","title":"a","src":"/v/a.mp4","index":0,"position":30,"duration":600,"queue":[{"title":"a","src":"/v/a.mp4"}],"group":[`+strings.Join(group, ",")+`]}`)
			l := s.sees("cast", "the broadcast's TVs", func(l looked) bool {
				return slices.ContainsFunc(l.Texts, func(x string) bool { return strings.HasPrefix(x, "tv 7 · ") })
			})
			for _, line := range want {
				if !l.text(line) {
					t.Errorf("it doesn't show %q; it has %q", line, l.Texts)
				}
			}
			s.quit()
		})
	}
}

// What the caster says of a video that plays or is paused (a jump the TV refused once it played, #782, or
// a film that couldn't go on after a message) is shown by both windows, and in a broadcast with the TV it's
// about, until the caster takes it back.
func TestTheWindowsShowWhatTheTVRefused(t *testing.T) {
	s := newControls(t)
	s.one("testPress", "remote", "Cast")
	const jump = "The TV didn't take the jump to 12:34"
	const stays = "couldn't resume the film; it is paused at its place. Try rimokon cast resume"
	for _, c := range []struct{ title, state, message, group, cast, remote string }{
		{"one", "playing", jump, "", "Playing on the TV · " + jump, "Playing on the TV · " + jump},
		{"two", "playing", "", "", "Playing on the TV", "Playing on the TV"},
		{"three", "paused", stays, "", "Paused · " + stays, "Paused · " + stays},
		{"four", "playing", "", jump, "den · playing · " + jump, "Playing on the TV"},
	} {
		group := ""
		if c.group != "" {
			group = fmt.Sprintf(`,"group":[{"name":"den","kind":"dlna","state":"playing","message":%q}]`, c.group)
		}
		s.says("cast", fmt.Sprintf(`{"state":%q,"message":%q,"title":%q,"src":"/v/a.mp4","index":0,"position":30,"duration":600,"queue":[{"title":"a","src":"/v/a.mp4"}]%s}`,
			c.state, c.message, c.title, group))
		for surface, want := range map[string]string{"cast": c.cast, "remote": c.remote} {
			s.sees(surface, fmt.Sprintf("%q of %q", want, c.title), func(l looked) bool { return l.text(c.title) && l.text(want) })
		}
	}
	s.quit()
}

// The subtitle buttons ask for what they say: half a second earlier or later, or none at all.
// They're there for a cast with subtitles on one TV.
func TestSubtitleButtonsMoveTheSubtitles(t *testing.T) {
	s := newControls(t)
	en := appWords(t, "en")
	word := func(key string) string { return en["cast."+key].(string) }
	casting := func(more string) string {
		return `{"state":"playing","title":"a","src":"/v/a.mp4","index":0,"position":30,"duration":600,"queue":[{"title":"a","src":"/v/a.mp4"}]` + more + `}`
	}
	offset := func(key, by string) string { return strings.Replace(word(key), "%1", by, 1) }
	has := func(l looked) bool {
		return slices.Contains(l.Buttons, word("earlier")) || slices.Contains(l.Buttons, word("later")) || slices.Contains(l.Buttons, word("resetOffset"))
	}
	s.says("cast", casting(`,"subtitles":true,"subtitle_offset_ms":500,"subtitle_offset_pending":false`))
	s.sees("cast", "the subtitles half a second later", func(l looked) bool { return l.text(offset("offset", "+0.500")) })
	for _, c := range []struct {
		button string
		by     float64 // seconds; 0 is back to none
	}{{"earlier", -0.5}, {"later", 0.5}, {"resetOffset", 0}} {
		before := len(offsets(s.calls()))
		s.one("testPress", "cast", word(c.button))
		var asked []string
		for end := time.Now().Add(20 * time.Second); len(asked) <= before && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			asked = offsets(s.calls())
		}
		if len(asked) != before+1 {
			t.Fatalf("%q asked for %q", word(c.button), asked[min(before, len(asked)):])
		}
		got := asked[before]
		by, err := strconv.ParseFloat(got, 64) // the caster takes a number with its sign, or reset
		signed := err == nil && by == c.by && strings.ContainsAny(got[:1], "+-")
		if c.by == 0 && got != "reset" || c.by != 0 && !signed {
			t.Errorf("%q asked for %q", word(c.button), got)
		}
	}
	s.says("cast", casting(`,"subtitles":true,"subtitle_offset_ms":-1000,"subtitle_offset_pending":true`))
	s.sees("cast", "that the change waits", func(l looked) bool { return l.text(offset("offsetPending", "-1.000")) && has(l) })
	for what, more := range map[string]string{
		"no subtitles": `,"subtitles":false,"subtitle_offset_ms":0,"resumed_from":61`,
		"a broadcast":  `,"subtitles":true,"subtitle_offset_ms":0,"resumed_from":62,"group":[{"name":"den","kind":"dlna","state":"playing","message":""}]`,
	} {
		s.says("cast", casting(more))
		from := map[string]string{"no subtitles": "1:01", "a broadcast": "1:02"}[what]
		l := s.sees("cast", what, func(l looked) bool { return l.text(strings.Replace(word("continuedFrom"), "%1", from, 1)) })
		if has(l) {
			t.Errorf("with %s it still has the subtitles' buttons: %q", what, l.Buttons)
		}
	}
	s.quit()
}

// offsets is what the caster was asked for with sub-offset, in order.
func offsets(calls string) []string {
	var asked []string
	for _, line := range strings.Split(calls, "\n") {
		if _, word, ok := strings.Cut(line, "cast sub-offset "); ok {
			asked = append(asked, word)
		}
	}
	return asked
}

// The time beside a seek bar is where the bar is dragged to while it's dragged. Once it's let go, or
// the drag is taken away, it's where the video is, and goes on with it.
func TestSeekBarsTimeFollowsTheVideoAgain(t *testing.T) {
	for _, c := range []struct {
		window, who string
		at          func(position int) string
		asked       string
	}{
		{"cast", "cast", func(p int) string {
			return fmt.Sprintf(`{"state":"playing","title":"a","src":"/v/a.mp4","index":0,"position":%d,"duration":601,"queue":[{"title":"a","src":"/v/a.mp4"}]}`, p)
		}, "cast seek 300"},
		{"remote", "tv", func(p int) string {
			return fmt.Sprintf(`{"playing":{"title":"a","state":"playing","position":%d,"duration":601}}`, p)
		}, "pipe< seek 300"},
	} {
		t.Run(c.window, func(t *testing.T) {
			s := newControls(t)
			shows := func(what, time string) {
				t.Helper()
				s.sees(c.window, what+", "+time, func(l looked) bool { return slices.Contains(l.Bars, 601) && l.text(time) })
			}
			bar := func(how string) { t.Helper(); s.one("testDrag", c.window, "601", "300", how) }
			s.says(c.who, c.at(30))
			shows("where the video is", "0:30")
			bar("drag")
			shows("where the bar is dragged to", "5:00")
			bar("cancel")
			shows("where the video is, after a drag that was taken away", "0:30")
			if strings.Contains(s.calls(), c.asked) {
				t.Error("a drag that was taken away moved the video")
			}
			bar("drag")
			shows("where the bar is dragged to", "5:00")
			bar("release")
			for end := time.Now().Add(20 * time.Second); !strings.Contains(s.calls(), c.asked); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("it didn't ask for the new place: %s", s.calls())
				}
			}
			s.says(c.who, c.at(302))
			shows("where the video goes on", "5:02")
			s.quit()
		})
	}
}

// A video that would go on from a place can be started over instead (#681); one that wouldn't has no
// such button.
func TestAVideoCanBeStartedOver(t *testing.T) {
	en := appWords(t, "en")
	word := func(key string) string { return en["cast.tip."+key].(string) }
	resume := strings.Replace(word("resumeAt"), "%1", "41:10", 1)
	for _, c := range []struct {
		position int
		has, not []string
		press    string
		asked    string
	}{
		{0, []string{word("play")}, []string{resume, word("playFromStart")}, word("play"), "cast play --stdin"},
		{2470, []string{resume, word("playFromStart")}, []string{word("play")}, resume, "cast play --stdin"},
		{2470, []string{resume, word("playFromStart")}, []string{word("play")}, word("playFromStart"), "cast play --from-start --stdin"},
	} {
		t.Run(fmt.Sprint(c.position, " ", c.press), func(t *testing.T) {
			s := controlsWith(t, fakeStatus, func(cast string) string {
				const videos = `"size":1048576,"mtime":0}]`
				if strings.Count(cast, videos) != 1 {
					t.Fatal("not one list of videos")
				}
				return strings.Replace(cast, videos, fmt.Sprintf(`"size":1048576,"mtime":0,"position":%d,"duration":5525}]`, c.position), 1)
			})
			s.sees("cast", "the video", func(l looked) bool { return l.text("Holiday") })
			s.one("testLeaveBox", "cast")
			l := s.sees("cast", "the video's buttons", func(l looked) bool { return slices.Contains(l.Tips, c.has[0]) })
			for _, b := range c.has {
				if !slices.Contains(l.Tips, b) {
					t.Errorf("no button %q; it has %q", b, l.Tips)
				}
			}
			for _, b := range c.not {
				if slices.Contains(l.Tips, b) {
					t.Errorf("it has the button %q", b)
				}
			}
			if strings.Contains(s.calls(), "cast play") {
				t.Error("looking played it")
			}
			s.one("testPress", "cast", c.press)
			for end := time.Now().Add(20 * time.Second); !strings.Contains(s.calls(), c.asked); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("it didn't ask for %q: %s", c.asked, s.calls())
				}
			}
			s.quit()
		})
	}
}
