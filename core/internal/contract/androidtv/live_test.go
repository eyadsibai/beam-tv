//go:build linux || darwin

package androidtv

// The commands that keep going: beam tv pipe, which the bar's remote keeps open (commands in,
// JSON lines out), and beam remote, in a terminal.

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// What the pipe says first: it's ready, the TV is on, and shows its launcher.
const (
	ready      = `{"ready": true, "keyboard": true, "pad": "dpad"}`
	active     = `{"power": "Active"}`
	onLauncher = `{"app": "` + launcher + `", "grid": ""}`
)

// player is the stand-in adb's player (position=, step=): one session, com.example.player's.
var player = map[string]string{"dump_head": "  Sessions Stack - have 1 sessions:\n    Player com.example.player/Player (userId=0)\n"}

// pipe is beam with these arguments (a pipe), running: what it says is a JSON object a line.
type pipe struct {
	*contract.Process
	h      *home
	args   []string
	before int // beam-core's runs before it
	seen   int // the lines expect has looked at
}

func (h *home) pipe(args ...string) *pipe {
	h.t.Helper()
	if args == nil {
		args = []string{"tv", "pipe"}
	}
	return &pipe{h: h, args: args, before: len(h.coreRuns()), Process: h.Start(args...)}
}

// started is h.pipe() once it has said it's ready, and what the TV shows.
func (h *home) started() *pipe {
	h.t.Helper()
	p := h.pipe()
	p.expect(ready, active, onLauncher)
	return p
}

// lines are the whole lines it has written.
func (p *pipe) lines() []string {
	out := p.Out()
	return strings.Split(out[:strings.LastIndex(out, "\n")+1], "\n")[:strings.Count(out, "\n")]
}

// expect waits for the pipe to say these, as its next lines (JSON, compared as values).
func (p *pipe) expect(events ...string) { p.h.t.Helper(); p.expectWithin(20*time.Second, events...) }

func (p *pipe) expectWithin(limit time.Duration, events ...string) {
	p.h.t.Helper()
	p.h.Within(limit, strings.Join(events, ", "), func() bool { return len(p.lines()) >= p.seen+len(events) || p.Ended() })
	got := p.lines()[p.seen:]
	if len(got) < len(events) || !sameJSON(p.h.t, got[:len(events)], events) {
		p.h.t.Fatalf("%s said %q, want %q next; stderr %q", strings.Join(p.args, " "), got, events, p.Err())
	}
	p.seen += len(events)
}

func sameJSON(t *testing.T, got, want []string) bool {
	t.Helper()
	for i := range want {
		var g, w any
		if err := json.Unmarshal([]byte(got[i]), &g); err != nil {
			t.Fatalf("not a line of JSON: %q: %v", got[i], err)
		}
		must(t, json.Unmarshal([]byte(want[i]), &w))
		if !reflect.DeepEqual(g, w) {
			return false
		}
	}
	return true
}

// send writes these lines to it.
func (p *pipe) send(lines ...string) {
	for _, l := range lines {
		p.Write(l + "\n")
	}
}

// finish ends its input, and fails the test unless it then ended with exit 0, having said
// nothing expect didn't look at. What it said on stderr.
func (p *pipe) finish() string {
	p.h.t.Helper()
	p.CloseInput()
	r := p.Wait()
	if r.Code != 0 {
		p.h.t.Errorf("%s: exit %d; stderr %q", strings.Join(p.args, " "), r.Code, r.Err)
	}
	if more := p.lines()[p.seen:]; len(more) > 0 {
		p.h.t.Errorf("%s said what nobody expected: %q", strings.Join(p.args, " "), more)
	}
	p.h.wantCore(p.args, p.h.coreRuns()[p.before:])
	return r.Err
}

// wantTexts checks the text of each edit the TV got.
func (h *home) wantTexts(texts ...string) {
	h.t.Helper()
	got := []string{}
	for _, e := range h.state().Edits {
		got = append(got, e.Text)
	}
	if texts == nil {
		texts = []string{}
	}
	if !slices.Equal(got, texts) {
		h.t.Errorf("the TV was typed %q, want %q", got, texts)
	}
}

// ---------- the pipe ----------

func TestPipe_CtrlCStopsAScriptToo(t *testing.T) {
	// A Ctrl-C in the terminal where a script runs beam pipe in a loop (its terminal is its
	// stdin: nothing is typed there but the Ctrl-C). Both beams
	h := newTV(t)
	for impl, h := range map[string]*home{"go": h.inGo(), "bash": h.inBash()} {
		tm := h.ScriptInTerminal(`for i in 1 2 3; do beam pipe; echo "went on: $?"; done`)
		tm.WaitFor(launcher)
		tm.Type("\x03")
		if r := tm.End(); r.Code != 0 {
			t.Errorf("%s: exit %d", impl, r.Code)
		}
		if s := tm.Screen(); strings.Contains(s, "went on") || !strings.Contains(s, "ended -2\r\n") {
			t.Errorf("%s: the terminal shows %q, want the script ended by SIGINT (ended -2)", impl, s)
		}
		logged := regexp.MustCompile(` ERROR \[\d+\] pipe: exit 130 in \S+ .*stopped by a signal\n\z`)
		if log := h.read("state/beam/beam.log"); !logged.MatchString(log) {
			t.Errorf("%s: beam.log ends %q", impl, log[max(0, len(log)-200):])
		}
	}
}

func TestPipe_AnIgnoredCtrlC(t *testing.T) {
	// as a script's `beam pipe &` ignores it
	h := newTV(t)
	p := &pipe{h: h, args: []string{"pipe"}, before: len(h.coreRuns()), Process: h.Script(`trap '' INT; exec beam pipe`)}
	p.expect(ready, active, onLauncher)
	p.CtrlC()
	time.Sleep(700 * time.Millisecond) // (what doesn't happen has no moment to wait for)
	if p.Ended() {
		t.Error("it ended by a signal ignored since its start")
	}
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
}

func TestPipe_KeysTextAndTheTouchpad(t *testing.T) {
	h := newTV(t)
	p := h.started()
	p.send("key UP", "text hi there", "enter", "del 2", "move 200 0", "move 0 -100", "click", "scroll 3")
	h.Until("the keys", func() bool { return len(h.state().Keys) == 11 })
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
	h.wantKeys("DPAD_UP", "DPAD_CENTER", "DEL", "DEL", "DPAD_RIGHT", "DPAD_RIGHT", "DPAD_UP", "DPAD_CENTER", "DPAD_DOWN",
		"DPAD_DOWN", "DPAD_DOWN")
	h.wantTexts("hi there")
}

func TestPipe_ABadLineDoesntEndIt(t *testing.T) {
	h := newTV(t)
	p := h.started()
	p.send("key nonsense", "move nan 1", "scroll x", "nothing", "key DOWN")
	h.Until("the key after the bad ones", func() bool { return len(h.state().Keys) > 0 })
	if e, want := p.finish(), "androidtv pipe: key: unknown key 'nonsense'\n"+
		"androidtv pipe: scroll: could not convert string to float: 'x'\n"; e != want {
		t.Errorf("stderr %q, want %q", e, want)
	}
	h.wantKeys("DPAD_DOWN")
}

func TestPipe_WhatTheTVSays(t *testing.T) {
	h := newTV(t)
	p := h.started()
	h.sim.Set(to{"power": "standby"})
	p.expect(`{"power": "Standby"}`)
	h.sim.Set(to{"power": "on"})
	p.expect(active)
	h.sim.Set(to{"app": "com.netflix.ninja"})
	p.expect(`{"app": "com.netflix.ninja", "grid": ""}`)
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
}

func TestPipe_WakePressesPowerOnce(t *testing.T) {
	// POWER toggles: a second wake before the TV says it's on would put it back to sleep
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	p := h.pipe()
	p.expect(ready, `{"power": "Standby"}`)
	p.send("wake", "wake")
	p.expect(active, onLauncher)
	p.send("wake") // on: nothing to do
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
	h.wantKeys("POWER")
}

func TestPipe_PlayingWithADB(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt")})
	p := h.started()
	p.expect(`{"playing": {"app": "Netflix", "package": "com.netflix.ninja", "id": "", "title": "Stranger Things, ` +
		`Chapter One: The Vanishing", "channel": "Season 1", "state": "paused", "position": 1834, "duration": 0}}`)
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
}

func TestPipe_SeekWithADB(t *testing.T) {
	h := newTV(t)
	h.withADB(withPlayer("100", "10"))
	p := h.started()
	film := func(at int) string {
		return `{"playing": {"app": "Player", "package": "com.example.player", "id": "", "title": "A Film", ` +
			`"channel": "", "state": "paused", "duration": 0, "position": ` + itoa(at) + `}}`
	}
	p.expect(film(100))
	p.send("seek 130")
	p.expectWithin(30*time.Second, film(130))
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
	if !hasCall(h.adbCalls(), h.shell("cmd media_session dispatch fast-forward")) {
		t.Errorf("adb was run with %q, and never to fast-forward", h.adbCalls())
	}
}

func TestPipe_AConnectionLost(t *testing.T) {
	// The pipe ends, said, so the bar opens another. androidtv's went on, its keys going
	// nowhere, until its input ended
	h := newTV(t)
	p := h.started()
	h.sim.Set(to{"forget_client": true})
	p.Wait().Want(1, p.Out(), errf("the connection to the TV closed"))
	h.wantKeys()
}

func TestPipe_Unreachable(t *testing.T) {
	h := newTV(t)
	h.tv(line{host: nowhere})
	h.Beam("tv", "pipe").WantMatch(1, "", notReachable(nowhere))
}

// ---------- the remote ----------

const remoteHelp = "remote: arrows move · Enter OK · Backspace back · h home · u menu · i info · s source\r\n" +
	"        + / - volume · m mute · space play/pause · t type text · q quit\r\n"

// remote is beam remote in a terminal, ready for keys.
func (h *home) remote() *contract.Terminal {
	h.t.Helper()
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	return tm
}

func TestRemote_NeedsATerminal(t *testing.T) {
	newTV(t).Beam("remote").Want(1, "", errf("remote needs a terminal"))
}

func TestRemote_KeysAndALineOfText(t *testing.T) {
	h := newTV(t)
	tm := h.remote()
	for n, k := range []string{"\x1b[A", "h", "+", " "} {
		tm.Type(k)
		h.Until("the key", func() bool { return len(h.state().Keys) == n+1 })
	}
	tm.Type("t")
	tm.WaitFor("type (Enter sends, Esc cancels): ")
	// one at a time, as typed: each is echoed once it's read
	tm.Type("h")
	tm.WaitFor("): h")
	tm.Type("i")
	tm.WaitFor("): hi")
	tm.Type("\r")
	h.Until("the text", func() bool { return len(h.state().Edits) > 0 })
	tm.Type("q")
	tm.WantEnd(0)
	h.wantKeys("DPAD_UP", "HOME", "VOLUME_UP", "MEDIA_PLAY_PAUSE")
	h.wantTexts("hi")
	if !strings.HasPrefix(tm.Screen(), remoteHelp) {
		t.Errorf("the terminal shows %q", tm.Screen())
	}
}

func TestRemote_ATerminalNobodyReads(t *testing.T) {
	// Neither raw mode nor the end of the remote waits for its output to be read: on macOS a
	// terminal's settings changed with TCSADRAIN do (Linux never waits)
	h := newTV(t)
	tm := h.UnreadTerminal("remote")
	tm.WaitRaw()
	tm.Type("h")
	h.Until("the key", func() bool { return len(h.state().Keys) == 1 })
	tm.Type("q")
	tm.WantEnd(0)
	h.wantKeys("HOME")
}

func TestRemote_CtrlCThereIsAKey(t *testing.T) {
	// It quits the remote, as q does: exit 0, and a script that ran it goes on
	h := newTV(t)
	tm := h.ScriptInTerminal(`beam remote; echo "went on: $?"`)
	tm.WaitFor("q quit")
	tm.WaitRaw()
	tm.Type("\x03")
	if r := tm.End(); r.Code != 0 {
		t.Errorf("exit %d", r.Code)
	}
	if !strings.Contains(tm.Screen(), "went on: 0\r\n") {
		t.Errorf("the terminal shows %q", tm.Screen())
	}
}

func TestRemote_ASignalPutsTheTerminalBack(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			tm := newTV(t).remote()
			tm.Signal(s)
			tm.WantEnd(-int(s))
		})
	}
}

// withPlayer is the stand-in adb's player at this position, jumping step seconds at a time.
func withPlayer(position, step string) map[string]string {
	files := map[string]string{"position": position, "step": step}
	for k, v := range player {
		files[k] = v
	}
	return files
}

func itoa(n int) string { return strconv.Itoa(n) }

// hasCall is whether adb was run with call.
func hasCall(calls [][]string, call []string) bool {
	return slices.ContainsFunc(calls, func(c []string) bool { return slices.Equal(c, call) })
}
