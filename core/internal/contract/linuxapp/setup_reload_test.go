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

func TestRemoteWithoutSetupShowsSetupHelp(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	// Probe the actual visible status label in the scratch copy, without
	// changing production IPC or making a user-facing test hook.
	remotePath := filepath.Join(s.app, "RemoteWindow.qml")
	data, err := os.ReadFile(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	needle := `                font.bold: true
              }
              Text {
                textFormat: Text.PlainText
                Layout.fillWidth: true
                elide: Text.ElideRight`
	if strings.Count(string(data), needle) != 1 {
		t.Fatal("missing or ambiguous remote status text")
	}
	text := strings.Replace(string(data), needle, strings.Replace(needle, "Text {", "Text {\n                id: testStatusText", 1), 1)
	text = strings.Replace(text, "  id: win", "  id: win\n  function testStatusLabel() { return testStatusText.text }", 1)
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
    function state(): string {`, 1)
	if err := os.WriteFile(shellPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	s.write("status.json", `{"tv":{},"speaker":{},"screen":{},"setup":{"configured":false},"scenes":[],"tvs":[]}`, 0600)
	s.start("remote", "BEAM_TV=")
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
	if !strings.Contains(got, "beam setup") {
		t.Errorf("unconfigured remote help: %q; want beam setup", got)
	}
	mark := len(s.calls())
	s.call("testCastWithoutTV")
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(s.calls()[mark:], "cast next") {
		t.Error("unconfigured remote started a cast control")
	}
}
