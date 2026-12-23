//go:build linux

package linuxapp

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the actual widget's IPC handlers in Quickshell with just its actions
// replaced by counters. The former target must work in the new widget alone.
func TestRenamedWidgetIPCKeepsOldShortcut(t *testing.T) {
	s := newSmoke(t)
	source := readSource(t, ".config", "omarchy", "plugins", "eyad.rimokon", "Panel.qml")
	var handlers strings.Builder
	for {
		_, rest, ok := strings.Cut(source, "  IpcHandler {\n")
		if !ok {
			break
		}
		body, tail, ok := strings.Cut(rest, "\n  }")
		if !ok {
			t.Fatal("unterminated widget IPC handler")
		}
		handlers.WriteString("  IpcHandler {\n" + body + "\n  }\n")
		source = tail
	}
	s.app = filepath.Join(s.home, "ipc")
	s.write("ipc/shell.qml", `import QtQuick
import Quickshell
import Quickshell.Io
ShellRoot {
 id: root
 property string ipcTarget: "eyad.rimokon"
 property int remotes: 0
 property int notices: 0
 function toggleRemote(){ remotes++ }
 QtObject {
  id: media
  property string summary: JSON.stringify({remote:root.remotes,volume:root.notices})
  function applyTvVolume(name,level,muted){ if(name==="den" && level===39 && muted===true) root.notices++ }
 }
`+handlers.String()+"\n}\n", 0600)
	s.start("remote")
	call := func(target string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, s.qs, append([]string{"-p", s.app, "ipc", "call", target}, args...)...)
		cmd.Env = s.env
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	var state map[string]int
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		out, err := call("eyad.rimokon", "status")
		if err == nil && json.Unmarshal([]byte(out), &state) == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if state == nil {
		t.Fatalf("new IPC target did not start: %s", s.log())
	}
	for i, id := range []string{"eyad.rimokon", "eyad.beam"} {
		for _, args := range [][]string{{"remote"}, {"tvVolume", "den", "39", "true"}} {
			if out, err := call(id, args...); err != nil || out != "" {
				t.Fatalf("%s %v: %q (%v)", id, args, out, err)
			}
		}
		out, err := call("eyad.rimokon", "status")
		if err != nil || json.Unmarshal([]byte(out), &state) != nil || state["remote"] != i+1 || state["volume"] != i+1 {
			t.Fatalf("%s did not reach handlers exactly once: %q (%v)", id, out, err)
		}
	}
}

func TestRenamedAppVolumeFallbackRequiresMissingTarget(t *testing.T) {
	for _, tc := range []struct {
		answer   string
		fallback bool
	}{{"Target not found.", true}, {"omarchy-shell is not responding", false}} {
		t.Run(tc.answer, func(t *testing.T) {
			s := newSmoke(t)
			s.withProbes()
			s.write(".local/state/omarchy/current/theme/colors.toml", "foreground = \"#c0caf5\"\nbackground = \"#1a1b26\"\n", 0600)
			s.write("volume-living_room", `{"volume":39,"muted":true}`+"\n", 0600)
			s.write("bin/omarchy-shell", `#!/bin/sh
printf '%s\n' "omarchy-shell $*" >> "$HOME/calls.log"
if [ "$1" = eyad.rimokon ]; then printf '%s\n' '`+tc.answer+`' >&2; exit 1; fi
exit 0
`, 0755)
			s.start("remote")
			s.waitFor("pipe volume", func(state appState) bool { return state.Connected && state.Volume == 39 && state.Muted })
			const primary = "omarchy-shell eyad.rimokon tvVolume living_room 39 true"
			const legacy = "omarchy-shell -q eyad.beam tvVolume living_room 39 true"
			requireCalls(t, s, primary)
			if tc.fallback {
				requireCalls(t, s, legacy)
			}
			s.quit()
			want := 0
			if tc.fallback {
				want = 1
			}
			if n := strings.Count(s.calls(), legacy); n != want || strings.Count(s.calls(), primary) != 1 {
				t.Errorf("relay calls: %s", s.calls())
			}
		})
	}
}
