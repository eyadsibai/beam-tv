//go:build linux

package linuxapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The running app and beam's -t: two TVs of the same kind, each a simulated receiver (the
// fixture beam writes what each TV's pipe is sent to keys-<tv>). A remote that runs for
// den is asked for bedroom; the next key must reach the TV the app says it controls, and
// beam must say which that is.

func twoTVStatus(name string) string {
	return `{"tv":{"id":"` + name + `","backend":"lg","reachable":true,"on":true,"volume":12},"speaker":{},"screen":{},"setup":{"configured":true},"scenes":[],` +
		`"tvs":[{"id":"den","kind":"lg","host":"127.250.250.250","default":true},{"id":"bedroom","kind":"lg","host":"127.250.250.251","default":false}]}`
}

func newHandoff(t *testing.T, old bool) (*smoke, string) {
	t.Helper()
	s := newSmoke(t)
	s.withProbes()
	s.withFixtureCommands()
	t.Cleanup(s.stopDetached)
	s.write("config/beam/config.toml", "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.250.250.250'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.251'\n", 0600)
	s.write("status-den.json", twoTVStatus("den"), 0600)
	s.write("status-bedroom.json", twoTVStatus("bedroom"), 0600)
	if old {
		// An app from before beam named the TV: it has no request function
		path := filepath.Join(s.app, "shell.qml")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		start := strings.Index(text, "    function request(text: string): string {")
		end := strings.Index(text[start:], "\n    }\n")
		if start < 0 || end < 0 {
			t.Fatal("no request function to take out")
		}
		if err := os.WriteFile(path, []byte(text[:start]+text[start+end+len("\n    }\n"):]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return s, contract.New(t).Path("install/bin/beam")
}

type beamRun struct {
	stdout, stderr string
	code           int
}

func (s *smoke) runBeam(beam string, args ...string) beamRun {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, beam, args...)
	cmd.Env = append(append([]string{}, s.env...), "BEAM_APP_DIR="+s.app)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	run := beamRun{stdout.String(), stderr.String(), 0}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		run.code = exit.ExitCode()
	} else if err != nil {
		s.t.Fatalf("beam %v: %v", args, err)
	}
	return run
}

func (s *smoke) wantBeam(beam string, args []string, code int, stdout, stderr string) {
	s.t.Helper()
	if got := s.runBeam(beam, args...); got.code != code || got.stdout != stdout || got.stderr != stderr {
		s.t.Fatalf("beam %v: exit %d, stdout %q, stderr %q; want exit %d, stdout %q, stderr %q\n%s", args, got.code, got.stdout, got.stderr, code, stdout, stderr, s.log())
	}
}

func (s *smoke) keysFor(tv string) []string {
	b, _ := os.ReadFile(filepath.Join(s.home, "keys-"+tv))
	return strings.Fields(strings.ReplaceAll(string(b), "key ", ""))
}

// pressReaches presses a key in the running remote and waits for it at want's receiver;
// none of it may reach the other TV.
func (s *smoke) pressReaches(key, want, other string) {
	s.t.Helper()
	s.call("testKey", key)
	end := time.Now().Add(15 * time.Second)
	for time.Now().Before(end) {
		if got := s.keysFor(want); len(got) > 0 && got[len(got)-1] == key {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := s.keysFor(want); len(got) == 0 || got[len(got)-1] != key {
		s.t.Fatalf("%s never reached %s (it has %v; %s has %v)", key, want, got, other, s.keysFor(other))
	}
	for _, k := range s.keysFor(other) {
		if k == key {
			s.t.Fatalf("%s reached %s too", key, other)
		}
	}
}

func (s *smoke) onDen(beam string) appState {
	s.t.Helper()
	s.wantBeam(beam, []string{"-t", "den", "remote", "--window"}, 0, "the remote is controlling den\n", "")
	state := s.waitFor("remote on den", func(state appState) bool { return state.Connected && state.Target == "den" })
	if state.Label != "den" {
		s.t.Errorf("heading names %q", state.Label)
	}
	s.pressReaches("UP", "den", "bedroom")
	return state
}

const askBedroom = "the remote asks whether to switch from den to bedroom; it stays on den until you accept\n"

func TestHandoffSameTVRaisesTheWindow(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.wantBeam(beam, []string{"-t", "den", "remote", "--window"}, 0, "the remote is controlling den\n", "")
	state := s.waitFor("still den", func(state appState) bool { return state.Connected })
	if state.Target != "den" || state.Pending != "" {
		t.Errorf("same TV changed the app: %#v", state)
	}
	s.pressReaches("DOWN", "den", "bedroom")
	// Asked for bedroom and then for den again: den it is, and the question is off
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	id := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" }).PendingID
	s.wantBeam(beam, []string{"-t", "den", "remote", "--window"}, 0, "the remote is controlling den\n", "")
	state = s.waitFor("the question is off", func(state appState) bool { return state.Pending == "" })
	if state.Target != "den" || state.Requests[id] != "superseded" {
		t.Errorf("asked for den after bedroom: %#v", state)
	}
	if out, err := s.ipc("answer", id, "true"); err != nil || out != "none" {
		t.Errorf("a switch no longer asked was answered: %q (%v)", out, err)
	}
	s.pressReaches("LEFT", "den", "bedroom")
	// The default changed from a terminal (beam use bedroom): the running remote stays on den
	s.write("config/beam/config.toml", "default = 'bedroom'\n[tv.den]\nkind = 'lg'\nhost = '127.250.250.250'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.251'\n", 0600)
	s.wantBeam(beam, []string{"remote", "--window"}, 0, "", "")
	if state = s.waitFor("still den", func(state appState) bool { return state.Connected }); state.Target != "den" || state.Pending != "" {
		t.Errorf("a new default moved the running remote: %#v", state)
	}
	s.pressReaches("RIGHT", "den", "bedroom")
	if strings.Contains(s.calls(), "-t =bedroom") {
		t.Errorf("asked about den, something went to bedroom:\n%s", s.calls())
	}
}

// Run the actual plugin's shortcut handlers with a successful capability check
// and the bar's selected TV. The app still receives the real CLI IPC request.
func panelShortcut(t *testing.T, tv string) []string {
	t.Helper()
	source := panelSource(t)
	body := func(signature, end string) string {
		t.Helper()
		_, text, ok := strings.Cut(source, signature)
		if !ok {
			t.Fatalf("missing %s", signature)
		}
		text, _, ok = strings.Cut(text, end)
		if !ok {
			t.Fatalf("missing end of %s", signature)
		}
		return text
	}
	node, err := exec.LookPath("node")
	contract.Need(t, err == nil, "needs node for the panel IPC handler")
	selected, err := json.Marshal(tv)
	if err != nil {
		t.Fatal(err)
	}
	script := `const media={canControlTV:true,targeted(args){return ["-t","="+` + string(selected) + `].concat(args)}};
const windowOpen={running:false};
const root={windowProblem:"",beamStamp:"checked",requestedWindow:"",requestedToggle:false,openingWindow:false,
  open(){throw Error("panel reopened")},close(){},checkWindows(){},toggleRemote};
function openWindow(window,toggle){` + body("function openWindow(window, toggle) {", "\n  }") + `}
function complete(){` + body("function openCheckedWindow() {", "\n  }") + `}
function toggleRemote(){` + body("function toggleRemote() {", "}") + `}
function shortcut(){` + body("function remote(): void {", "}") + `}
shortcut(); complete();
if (!windowOpen.running) throw Error("shortcut did not request the window");
console.log(JSON.stringify(windowOpen.command));`
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-")
	cmd.Env = []string{"HOME=" + t.TempDir(), "BEAM_NO_DISCOVERY=1"}
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shortcut handler: %v\n%s", err, out)
	}
	var argv []string
	if err := json.Unmarshal(out, &argv); err != nil || len(argv) == 0 || argv[0] != "beam" {
		t.Fatalf("shortcut command %q: %v", out, err)
	}
	return argv[1:]
}

func TestHandoffBarShortcutClosesRemoteOnAnotherTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	// Leave Cast on den so we can observe the state after the Remote closes.
	s.wantBeam(beam, []string{"-t", "den", "cast", "--window"}, 0, "the caster is controlling den\n", "")
	s.waitFor("both windows", func(state appState) bool { return slices.Equal(state.Windows, []string{"remote", "cast"}) })
	// Account for the initial remote's actions before measuring later ones.
	requireCalls(t, s, "beam -t =den tv pipe", "beam -t =den apps --json")
	args := panelShortcut(t, "bedroom")
	s.wantBeam(beam, args, 0, "", "")
	state := s.waitFor("shortcut closed the remote", func(state appState) bool { return slices.Equal(state.Windows, []string{"cast"}) })
	if state.Target != "den" || state.Pending != "" {
		t.Fatalf("closing moved the app or asked a question: %#v", state)
	}
	// Pressing it when closed still asks before switching to the bar's selected TV.
	mark := len(s.calls())
	s.wantBeam(beam, args, 0, askBedroom, "")
	state = s.waitFor("switch question", func(state appState) bool { return state.Pending == "bedroom" && state.Prompts.Remote })
	id := state.PendingID
	// The next press closes even while a question is present, discarding that request.
	s.wantBeam(beam, args, 0, "", "")
	state = s.waitFor("shortcut closed the waiting remote", func(state appState) bool { return slices.Equal(state.Windows, []string{"cast"}) && state.Pending == "" })
	if state.Target != "den" || state.Requests[id] != "superseded" {
		t.Fatalf("closed question was not discarded: %#v", state)
	}
	if out, err := s.ipc("answer", id, "true"); err != nil || out != "none" {
		t.Errorf("a closed question could still be accepted: %q (%v)", out, err)
	}
	if strings.Contains(s.calls(), "-t =bedroom") {
		t.Errorf("shortcut contacted the unselected TV:\n%s", s.calls())
	}
	for _, line := range s.callsSince(mark) {
		if strings.Contains(line, "tv pipe") || strings.Contains(line, "apps --json") || strings.Contains(line, "tv on") {
			t.Errorf("closing the held question started a remote operation: %q", line)
		}
	}
	// A normal toggle can open the window again without inheriting the hold.
	s.wantBeam(beam, []string{"remote", "--window", "--toggle"}, 0, "", "")
	s.waitFor("remote reopened on den", func(state appState) bool { return state.Connected && state.Target == "den" && state.Pending == "" })
	s.pressReaches("RIGHT", "den", "bedroom")
}

func TestHandoffBarShortcutClosesLastRemote(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.start("remote", "BEAM_TV=den")
	s.waitFor("remote on den", func(state appState) bool { return state.Connected && state.Target == "den" })
	s.wantBeam(beam, panelShortcut(t, "bedroom"), 0, "", "")
	s.waitExit()
	if strings.Contains(s.calls(), "-t =bedroom") {
		t.Errorf("closing the last window contacted bedroom:\n%s", s.calls())
	}
}

func TestHandoffUnnamedToggleCancelsHeldRemoteQuestion(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.wantBeam(beam, []string{"-t", "den", "cast", "--window"}, 0, "the caster is controlling den\n", "")
	s.waitFor("both windows", func(state appState) bool { return slices.Equal(state.Windows, []string{"remote", "cast"}) })
	requireCalls(t, s, "beam -t =den tv pipe", "beam -t =den apps --json")
	args := []string{"remote", "--window", "--toggle"}
	s.wantBeam(beam, args, 0, "", "")
	s.waitFor("only cast remains", func(state appState) bool { return slices.Equal(state.Windows, []string{"cast"}) })
	mark := len(s.calls())
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	question := s.waitFor("held question", func(state appState) bool { return state.Pending == "bedroom" && state.Prompts.Remote })
	s.wantBeam(beam, args, 0, "", "")
	state := s.waitFor("only cast remains", func(state appState) bool { return slices.Equal(state.Windows, []string{"cast"}) })
	if state.Pending != "" || state.Requests[question.PendingID] != "superseded" {
		t.Fatalf("untargeted shortcut closed remote window but left its question actionable: pending=%q outcome=%q", state.Pending, state.Requests[question.PendingID])
	}
	if out, err := s.ipc("answer", question.PendingID, "true"); err != nil || out != "none" {
		t.Errorf("closed question was still accepted: %q (%v)", out, err)
	}
	for _, line := range s.callsSince(mark) {
		if strings.Contains(line, "-t =bedroom") || strings.Contains(line, "tv pipe") || strings.Contains(line, "apps --json") || strings.Contains(line, "tv on") {
			t.Errorf("untargeted closing started a remote operation: %q", line)
		}
	}
	s.wantBeam(beam, args, 0, "", "")
	s.waitFor("remote reopened on den", func(state appState) bool { return state.Connected && state.Target == "den" && state.Pending == "" })
	s.pressReaches("RIGHT", "den", "bedroom")
	// A question asked by the caster belongs to that window and must survive
	// closing the remote, so it can still be answered there.
	s.wantBeam(beam, []string{"-t", "bedroom", "cast", "--window"}, 0, "the caster asks whether to switch from den to bedroom; it stays on den until you accept\n", "")
	question = s.waitFor("caster question", func(state appState) bool { return state.Pending == "bedroom" && state.Prompts.Cast })
	s.wantBeam(beam, args, 0, "", "")
	state = s.waitFor("cast with its own question", func(state appState) bool { return slices.Equal(state.Windows, []string{"cast"}) })
	if state.PendingID != question.PendingID || state.Requests[question.PendingID] != "prompt" {
		t.Fatalf("closing remote discarded caster question: %#v", state)
	}
	if out, err := s.ipc("answer", question.PendingID, "false"); err != nil || out != "declined" {
		t.Errorf("caster question could not be declined: %q (%v)", out, err)
	}
}

func TestHandoffDeclineKeepsTheTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	state := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" })
	if state.Target != "den" {
		t.Fatalf("switched before it was accepted: %#v", state)
	}
	// While asked, keys still go to the TV it's on
	s.pressReaches("LEFT", "den", "bedroom")
	id := state.PendingID
	if out, err := s.ipc("answer", id, "false"); err != nil || out != "declined" {
		t.Fatalf("decline: %q (%v)", out, err)
	}
	state = s.waitFor("declined", func(state appState) bool { return state.Pending == "" })
	if state.Target != "den" || state.Requests[id] != "declined" {
		t.Errorf("decline moved the app: %#v", state)
	}
	s.pressReaches("RIGHT", "den", "bedroom")
	if strings.Contains(s.calls(), "-t =bedroom") {
		t.Errorf("declined, something went to bedroom:\n%s", s.calls())
	}
}

func TestHandoffAcceptMovesKeysToTheNewTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	state := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" })
	id := state.PendingID
	if out, err := s.ipc("answer", id, "true"); err != nil || out != "accepted" {
		t.Fatalf("accept: %q (%v)", out, err)
	}
	state = s.waitFor("on bedroom", func(state appState) bool {
		return state.Target == "bedroom" && state.Connected && state.TV == "bedroom"
	})
	if state.Requests[id] != "accepted" || state.Label != "bedroom" {
		t.Errorf("after accepting: %#v", state)
	}
	s.pressReaches("OK", "bedroom", "den")
	// Asked again for bedroom, it is the TV now
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, "the remote is controlling bedroom\n", "")
	if !strings.Contains(s.calls(), "beam -t =bedroom tv pipe\n") {
		t.Errorf("no pipe for bedroom:\n%s", s.calls())
	}
}

func TestHandoffOldAppIsAnError(t *testing.T) {
	s, beam := newHandoff(t, true)
	// Started with no TV named: the default, den
	s.wantBeam(beam, []string{"remote", "--window"}, 0, "", "")
	s.waitFor("remote on den", func(state appState) bool { return state.Connected && state.Target == "den" })
	s.pressReaches("UP", "den", "bedroom")
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 1, "",
		"beam: the Rimokon app that's running is older than this rimokon and can't be told which TV to use; close its windows, then run this again\n")
	state := s.waitFor("still den", func(state appState) bool { return state.Connected })
	if state.Target != "den" || state.Pending != "" {
		t.Errorf("old app moved: %#v", state)
	}
	s.pressReaches("DOWN", "den", "bedroom")
}

// callsSince is what beam was asked from mark on (len of calls.log when the test took it).
func (s *smoke) callsSince(mark int) []string {
	return strings.Split(strings.TrimSpace(s.calls()[mark:]), "\n")
}

// The question opens the Remote for bedroom while only Cast runs, on den in standby. Until
// it's answered, the new window starts nothing for den: no pipe, no wake, no app list.
func TestHandoffAQuestionInANewWindowTouchesNoTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.write("power-den", "Active Standby", 0600)
	s.wantBeam(beam, []string{"-t", "den", "cast", "--window"}, 0, "the caster is controlling den\n", "")
	s.waitFor("caster on den", func(state appState) bool { return state.Target == "den" && state.TV == "den" })
	mark := len(s.calls())
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	state := s.waitFor("both windows ask", func(state appState) bool {
		return state.Pending == "bedroom" && state.Prompts.Remote && state.Prompts.Cast
	})
	time.Sleep(1500 * time.Millisecond) // time for a pipe or a wake, were one to start
	for _, line := range s.callsSince(mark) {
		if strings.Contains(line, "-t =den") && line != "beam -t =den status --json --remote-controls" || strings.HasPrefix(line, "pipe<") || strings.Contains(line, "tv on") {
			t.Errorf("before the answer: %q", line)
		}
	}
	if out, err := s.ipc("testAccept", state.PendingID); err != nil || out != "accepted" {
		t.Fatalf("accept: %q (%v)", out, err)
	}
	s.waitFor("remote on bedroom", func(state appState) bool { return state.Connected && state.Target == "bedroom" })
	s.pressReaches("UP", "bedroom", "den")
	for _, line := range s.callsSince(mark) {
		if strings.Contains(line, "-t =den") && line != "beam -t =den status --json --remote-controls" || strings.Contains(line, "tv on") {
			t.Errorf("den was asked something, or a TV woken: %q", line)
		}
	}
	if keys := s.keysFor("den"); len(keys) > 0 {
		t.Errorf("den's pipe was sent %v", keys)
	}
}

// After Accept, whatever the windows do names bedroom, and what was waiting for den went to den.
func TestHandoffAfterAcceptEveryCommandNamesTheNewTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.call("testHoldPad")
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	id := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" }).PendingID
	mark := len(s.calls())
	// A level set just before accepting goes to den, the TV it was set for
	if out, err := s.ipc("testVolumeAccept", id); err != nil || out != "accepted" {
		t.Fatalf("accept: %q (%v)", out, err)
	}
	state := s.waitFor("remote on bedroom", func(state appState) bool { return state.Connected && state.Target == "bedroom" })
	if state.Pad == nil || state.Pad.PadOn || state.Pad.Primed || state.Pad.Travelled < 1000 {
		t.Errorf("the touchpad held for den carried over: %+v", state.Pad)
	}
	s.call("testFailure", "power")
	s.call("testFailure", "cast")
	end := time.Now().Add(15 * time.Second)
	for time.Now().Before(end) && !(strings.Contains(s.calls(), "beam -t =bedroom tv off\n") && strings.Contains(s.calls(), "beam -t =bedroom cast play --stdin\n")) {
		time.Sleep(50 * time.Millisecond)
	}
	calls := s.callsSince(mark)
	for _, want := range []string{"beam -t =den vol 31", "beam -t =bedroom tv off", "beam -t =bedroom cast play --stdin"} {
		if !slices.Contains(calls, want) {
			t.Errorf("no %q in %q", want, calls)
		}
	}
	for _, line := range calls {
		if strings.Contains(line, " vol ") && line != "beam -t =den vol 31" || strings.HasPrefix(line, "beam tv") || strings.HasPrefix(line, "beam cast") {
			t.Errorf("after the switch: %q", line)
		}
	}
}

// A status asked of den before the switch and answered after it says nothing of bedroom.
func TestHandoffDropsDensLateStatus(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.write("hold-status-den", "", 0600)
	end := time.Now().Add(20 * time.Second)
	for time.Now().Before(end) && !s.exists("status-started-den") {
		time.Sleep(50 * time.Millisecond)
	}
	if !s.exists("status-started-den") {
		t.Fatal("den's status was never asked")
	}
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	id := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" }).PendingID
	if out, err := s.ipc("testAccept", id); err != nil || out != "accepted" {
		t.Fatalf("accept: %q (%v)", out, err)
	}
	s.write("release-status-den", "", 0600)
	state := s.waitFor("bedroom's status", func(state appState) bool { return state.TV == "bedroom" })
	if slices.Contains(state.Seen, "den") {
		t.Errorf("den's late status was shown as the TV controlled: %v", state.Seen)
	}
}

// Declined, the Remote that opened for the question is den's, still without a wake.
func TestHandoffDeclinedNewWindowStaysOnDenUnwoken(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.write("power-den", "Active Standby", 0600)
	s.wantBeam(beam, []string{"-t", "den", "cast", "--window"}, 0, "the caster is controlling den\n", "")
	s.waitFor("caster on den", func(state appState) bool { return state.Target == "den" && state.TV == "den" })
	mark := len(s.calls())
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	id := s.waitFor("the switch asked", func(state appState) bool { return state.Pending == "bedroom" }).PendingID
	if out, err := s.ipc("answer", id, "false"); err != nil || out != "declined" {
		t.Fatalf("decline: %q (%v)", out, err)
	}
	s.waitFor("remote on den", func(state appState) bool { return state.Connected && state.Target == "den" && state.Pending == "" })
	time.Sleep(1 * time.Second)
	calls := s.callsSince(mark)
	if !slices.Contains(calls, "beam -t =den tv pipe") {
		t.Errorf("no pipe for den: %q", calls)
	}
	for _, line := range calls {
		if strings.Contains(line, "-t =bedroom") || strings.Contains(line, "tv on") || line == "pipe< wake" {
			t.Errorf("declined: %q", line)
		}
	}
}

func TestHandoffInvalidRequestDoesNotChangeSelection(t *testing.T) {
	s := newSmoke(t)
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	for _, request := range []string{
		"null", "[]", `{"v":2,"id":"bad","window":"remote","device":{"type":"tv","name":"bedroom"}}`,
		`{"v":1,"id":"bad","window":"other","device":{"type":"tv","name":"bedroom"}}`,
		`{"v":1,"id":"bad","window":"remote","device":{"type":"lamp","name":"bedroom"}}`,
		`{"v":1,"id":"bad","window":"cast","device":{"type":"speaker","name":"bedroom"}}`,
		`{"v":1,"id":"bad","window":"remote","device":{"type":"speaker","name":""}}`,
		`{"v":1,"id":"bad","window":"remote","device":{"type":"tv","name":"=bedroom"}}`,
	} {
		reply, err := s.ipc("request", request)
		if err != nil {
			t.Fatalf("invalid request %s crashed app: %v", request, err)
		}
		if !strings.Contains(reply, `"error"`) && !(request == "[]" && strings.Contains(reply, "Too few arguments")) {
			t.Errorf("request accepted: %s, %s", request, reply)
		}
	}
	state := s.waitFor("same target", func(state appState) bool { return state.Connected })
	if state.Target != "living_room" || state.Pending != "" {
		t.Errorf("invalid request affected target: %#v", state)
	}
	s.quit()
}
