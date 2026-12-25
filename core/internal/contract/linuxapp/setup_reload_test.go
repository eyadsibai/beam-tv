//go:build linux

package linuxapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHandoffPackageFilesChangedKeepsAcceptedTV(t *testing.T) {
	s, beam := newHandoff(t, false)
	s.onDen(beam)
	s.wantBeam(beam, []string{"-t", "bedroom", "remote", "--window"}, 0, askBedroom, "")
	id := s.waitFor("switch request", func(state appState) bool { return state.Pending == "bedroom" }).PendingID
	if out, err := s.ipc("testAccept", id); err != nil || out != "accepted" {
		t.Fatalf("accept: %q (%v)", out, err)
	}
	s.waitFor("bedroom connected", func(state appState) bool { return state.Target == "bedroom" && state.Connected })
	// Replace a loaded module atomically, as a package update would. Keep the
	// shell's inherited BEAM_TV=den; a reload would reset the accepted room.
	path := filepath.Join(s.app, "RemoteWindow.qml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := path + ".new"
	if err := os.WriteFile(updated, append(data, []byte("\n// updated package\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(updated, path); err != nil {
		t.Fatal(err)
	}
	// Update the root too; watchers can attach to the old inode of an
	// atomically replaced component, so exercise an in-place root update.
	rootPath := filepath.Join(s.app, "shell.qml")
	rootData, err := os.ReadFile(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rootPath, append(rootData, []byte("\n// updated package root\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	// A reload is asynchronous. Check continuously over a window long
	// enough for the old file watcher to reload on this fixture.
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		state := s.waitFor("app state after update", func(state appState) bool { return state.Target != "" })
		if state.Target != "bedroom" {
			t.Fatalf("package update reverted accepted TV to %q", state.Target)
		}
	}
	s.pressReaches("OK", "bedroom", "den")
}

func (s *smoke) withStatusLabelProbe() {
	s.t.Helper()
	t := s.t
	s.withProbes()
	// Probe the actual visible status label in the scratch copy, without
	// changing production IPC or making a user-facing test hook.
	headerPath := filepath.Join(s.app, "RemoteHeader.qml")
	data, err := os.ReadFile(headerPath)
	if err != nil {
		t.Fatal(err)
	}
	needle := `        font.bold: true
      }
      Text {
        textFormat: Text.PlainText
        Layout.fillWidth: true
        elide: Text.ElideRight`
	if strings.Count(string(data), needle) != 1 {
		t.Fatal("missing or ambiguous remote status text")
	}
	text := strings.Replace(string(data), needle, strings.Replace(needle, "Text {", "Text {\n        id: testStatusText", 1), 1)
	text = strings.Replace(text, "  id: header", "  id: header\n  property alias testStatus: testStatusText.text", 1)
	if err := os.WriteFile(headerPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	remotePath := filepath.Join(s.app, "RemoteWindow.qml")
	data, err = os.ReadFile(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	const headed = "RemoteHeader { remote: win }"
	if strings.Count(string(data), headed) != 1 {
		t.Fatal("missing or ambiguous remote header")
	}
	text = strings.Replace(string(data), headed, "RemoteHeader { id: testHeader; remote: win }", 1)
	text = strings.Replace(text, "  id: win", "  id: win\n  function testStatusLabel() { return testHeader.testStatus }", 1)
	if err := os.WriteFile(remotePath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	shellPath := filepath.Join(s.app, "shell.qml")
	data, err = os.ReadFile(shellPath)
	if err != nil {
		t.Fatal(err)
	}
	text = strings.Replace(string(data), "    function state(): string {", `    function testSetupStatus(): string { return String(media.needsSetup) + "|" + (remoteLoader.item ? remoteLoader.item.testStatusLabel() : "") }
    function testCastWithoutTV(): void { media.castCmd(["next"]) }
    function testRefresh(): void { media.refresh() }
    function state(): string {`, 1)
	if err := os.WriteFile(shellPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

const unconfiguredStatus = `{"tv":{},"speaker":{},"screen":{},"setup":{"configured":false},"scenes":[],"tvs":[]}`

func (s *smoke) setupLabel() string {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		out, err := s.ipc("testSetupStatus")
		if err == nil && strings.HasPrefix(out, "true|") && out != "true|" {
			got = out
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return got
}

func TestRemoteWithoutSetupShowsSetupHelp(t *testing.T) {
	s := newSmoke(t)
	s.withStatusLabelProbe()
	s.write("status.json", unconfiguredStatus, 0600)
	s.start("remote", "BEAM_TV=")
	if got := s.setupLabel(); got != "true|Run rimokon setup" {
		t.Errorf("unconfigured remote help: %q; want rimokon setup", got)
	}
	mark := len(s.calls())
	s.call("testCastWithoutTV")
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(s.calls()[mark:], "cast next") {
		t.Error("unconfigured remote started a cast control")
	}
}

func (s *smoke) withMigrationStatusFixture() {
	s.t.Helper()
	t := s.t
	// Return a real exit code 78 from the fake CLI after the initial
	// successful unconfigured status. A recovery restores the setup hint.
	needle := `if [ -e "$HOME/refuse-status" ]; then`
	if strings.Count(fakeBeam, needle) != 1 {
		t.Fatal("missing status refusal fixture")
	}
	s.write("bin/beam", strings.Replace(fakeBeam, needle,
		`if [ -e "$HOME/review-migrate" ]; then echo migration >&2; exit 78; fi
    `+needle, 1), 0755)
}

func TestRemoteSetupGuidanceYieldsToStatusErrors(t *testing.T) {
	s := newSmoke(t)
	s.withStatusLabelProbe()
	s.withMigrationStatusFixture()
	s.write("status.json", unconfiguredStatus, 0600)
	s.start("remote", "BEAM_TV=")
	if got := s.setupLabel(); got != "true|Run rimokon setup" {
		t.Fatalf("initial unconfigured status: %q", got)
	}
	for _, tc := range []struct{ marker, message string }{
		{"review-migrate", "rimokon settings migrate"},
		{"refuse-status", "rimokon status failed"},
	} {
		s.write(tc.marker, "", 0600)
		s.call("testRefresh")
		s.waitFor("status error", func(state appState) bool { return strings.Contains(state.LastError, tc.message) })
		label, err := s.ipc("testSetupStatus")
		if err != nil || !strings.Contains(label, tc.message) {
			t.Errorf("actual status error %q masked by label %q (%v)", tc.message, label, err)
		}
		if err := os.Remove(filepath.Join(s.home, tc.marker)); err != nil {
			t.Fatal(err)
		}
		s.call("testRefresh")
		s.waitFor("status recovered", func(state appState) bool { return state.LastError == "" })
		if got := s.setupLabel(); got != "true|Run rimokon setup" {
			t.Errorf("setup guidance did not recover: %q", got)
		}
	}
}

func TestRemoteSpeakerOnlyShowsTheSpeaker(t *testing.T) {
	s := newSmoke(t)
	s.withStatusLabelProbe()
	s.write("status.json", `{"tv":{"id":"","reachable":false},"speaker":{"id":"audio","kind":"sonos","host":"127.0.0.1","reachable":true,"volume":25},"tvs":[],"setup":{"configured":true}}`, 0600)
	s.start("remote", "BEAM_TV=")
	s.waitFor("configured speaker without a TV", func(state appState) bool { return state.Volume == 25 && !state.CanControlTV && !state.Connected })
	label, err := s.ipc("testSetupStatus")
	if err != nil || label != "false|Speaker" {
		t.Errorf("speaker-only remote status: %q (%v)", label, err)
	}
	s.call("testFailure", "volume")
	requireCalls(t, s, "beam -s =audio vol 34")
	s.call("testCastWithoutTV")
	s.quit()
	for _, call := range []string{"tv pipe", "tv on", "cast next"} {
		if strings.Contains(s.calls(), call) {
			t.Errorf("speaker-only app attempted %s", call)
		}
	}
}

func TestRemoteMigrationTakesPriorityDuringWake(t *testing.T) {
	s := newSmoke(t)
	s.withStatusLabelProbe()
	s.withMigrationStatusFixture()
	s.write("power-living_room", "Suspend", 0600)
	s.start("remote")
	// The actual pipe reports standby, so waking or TV-off status has
	// priority in the normal connection lifecycle.
	s.waitFor("standby TV pipe", func(state appState) bool { return state.Connected })
	deadline := time.Now().Add(10 * time.Second)
	standby := false
	for time.Now().Before(deadline) {
		label, err := s.ipc("testSetupStatus")
		if err == nil && (strings.Contains(label, "Turning the TV on") || strings.Contains(label, "The TV is off")) {
			standby = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !standby {
		t.Fatal("standby fixture did not produce its usual power label")
	}
	s.write("review-migrate", "", 0600)
	s.call("testRefresh")
	s.waitFor("migration needed", func(state appState) bool { return strings.Contains(state.LastError, "rimokon settings migrate") })
	label, err := s.ipc("testSetupStatus")
	if err != nil || !strings.Contains(label, "rimokon settings migrate") {
		t.Fatalf("previous power state masked migration: %q (%v)", label, err)
	}
}
