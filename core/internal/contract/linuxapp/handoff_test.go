//go:build linux

package linuxapp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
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
	if strings.Contains(s.calls(), "-t bedroom") {
		t.Errorf("asked about den, something went to bedroom:\n%s", s.calls())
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
	if strings.Contains(s.calls(), "-t bedroom") {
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
	if !strings.Contains(s.calls(), "beam -t bedroom tv pipe\n") {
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
		"beam: the Beam app that's running is older than this beam and can't be told which TV to use; close its windows, then run this again\n")
	state := s.waitFor("still den", func(state appState) bool { return state.Connected })
	if state.Target != "den" || state.Pending != "" {
		t.Errorf("old app moved: %#v", state)
	}
	s.pressReaches("DOWN", "den", "bedroom")
}
