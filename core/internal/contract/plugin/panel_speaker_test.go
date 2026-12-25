//go:build linux || darwin

package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// panelLook is what the open panel shows: its texts, its buttons by their words and its switches.
type panelLook struct {
	Texts, Buttons []string
	Switches       int
}

func (l panelLook) has(words ...string) bool {
	return !slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(l.Texts, w) && !slices.Contains(l.Buttons, w) })
}

// usePanel opens the bar's real panel, with Omarchy's own controls and a stand-in for beam, and
// presses these buttons in turn, each once it's there. "wheel N" is N on the bar's icon, once per
// number after it, and "middle" a middle click there. It's how the panel looks before each and at
// the end, when it shows last, and what the stand-in was asked. Only the panel's window is another:
// Omarchy's needs a desktop to be a layer of.
func usePanel(t *testing.T, statuses map[string]string, presses []string, last string) (looks []panelLook, calls string) {
	t.Helper()
	qs, omarchy, entries := omarchyShell(t)
	ui := filepath.Join(omarchy, "shell", "Ui")
	home := contract.New(t).Dir
	link := func(from, to string) {
		t.Helper()
		if err := os.Symlink(from, to); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"shell/Ui", "fake"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(omarchy, "shell", "Commons"), filepath.Join(home, "shell/Commons"))
	link(pluginPath(), filepath.Join(home, "shell/Plugin"))
	for _, entry := range entries {
		if entry.Name() != "KeyboardPanel.qml" {
			link(filepath.Join(ui, entry.Name()), filepath.Join(home, "shell/Ui", entry.Name()))
		}
	}
	write(t, filepath.Join(home, "shell/Ui/KeyboardPanel.qml"), `import QtQuick
Item {
  property var anchorItem; property var bar; property var owner; property var focusTarget
  property bool open: false
  property real contentWidth: 0
  property real contentHeight: 0
  function fittedContentWidth(w) { return w }
  function fittedContentHeight(h, most) { return h }
  y: 40; width: contentWidth; height: contentHeight
}
`, 0o600)
	for name, status := range statuses {
		write(t, filepath.Join(home, "status"+name), status, 0o600)
	}
	write(t, filepath.Join(home, "fake/beam"), `#!/bin/sh
printf '%s\n' "$*" >> "$HOME/calls"
case "$*" in
  *"status --json") on=${2#=}; if [ "$1" = -s ]; then cat "$HOME/status-$on"; else cat "$HOME/status"; fi ;;
  "help all") echo "rimokon remote --window --check" ;;
  *vol*|*mute*)
    if [ -e "$HOME/status-refused" ]; then cat "$HOME/status-refused" >&2; exit 1; fi
    if [ -e "$HOME/status-after" ]; then sleep 0.3; for f in "$HOME"/status "$HOME"/status-kitchen; do cat "$HOME/status-after" > "$f"; done; fi ;;
  log*) cat >/dev/null ;;
esac
`, 0o700)
	want, err := json.Marshal(append(slices.Clone(presses), last))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "shell/shell.qml"), `import QtQuick
import Quickshell
import "Plugin" as Plugin
ShellRoot {
  FloatingWindow {
    id: win
    implicitWidth: 420
    implicitHeight: 700
    color: "#202020"
    Plugin.Panel { id: panel; width: 40; height: 40; Component.onCompleted: open() }
  }
  property var wanted: `+string(want)+`
  function shown() {
    let all = [], add = function(item) {
      if (!item.visible) return
      all.push(item)
      for (let i = 0; i < item.children.length; i++) add(item.children[i])
    }
    add(win.contentItem)
    return all
  }
  Timer {
    interval: 50; repeat: true; running: true
    onTriggered: {
      let all = shown(), buttons = all.filter(item => item.iconText !== undefined && item.text !== undefined)
      let look = { Texts: all.filter(item => typeof item.text === "string" && item.font !== undefined).map(item => item.text),
                   Buttons: buttons.map(item => item.text), Switches: all.filter(item => item.toggled !== undefined && item.checked !== undefined).length }
      let next = wanted[0], button = buttons.find(item => item.text === next)
      let onIcon = wanted.length > 1 && /^(wheel|middle)/.test(next)
      if (onIcon) button = all.find(item => item.wheelMoved !== undefined && item.iconComponent !== undefined)
      if (wanted.length > 1 ? !button : look.Texts.indexOf(next) < 0) return
      console.log("LOOK " + JSON.stringify(look))
      wanted = wanted.slice(1)
      if (onIcon && next === "middle") button.pressed(Qt.MiddleButton)
      else if (onIcon) next.split(" ").slice(1).forEach(delta => button.wheelMoved(Number(delta)))
      else if (wanted.length > 0) button.clicked()
      else Qt.quit()
    }
  }
}
`, 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, qs, "-p", filepath.Join(home, "shell"))
	cmd.Env = append(privateEnv(home, filepath.Join(home, "fake")+":/usr/bin:/bin"), "QT_QPA_PLATFORM=offscreen", "LANG=C.UTF-8")
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	for _, line := range strings.Split(out.String(), "\n") {
		if _, text, ok := strings.Cut(line, "LOOK "); ok {
			var l panelLook
			if err := json.Unmarshal([]byte(strings.TrimSuffix(text, "\x1b[0m")), &l); err != nil {
				t.Fatalf("%v: %q", err, text)
			}
			looks = append(looks, l)
		}
		if strings.Contains(line, "eyad.rimokon") && (strings.Contains(line, "Error") || strings.Contains(line, "non-existent")) {
			t.Error(line)
		}
	}
	if err != nil || len(looks) != len(presses)+1 {
		t.Fatalf("Quickshell: %v, after %d of %q:\n%s", err, len(looks), append(slices.Clone(presses), last), out.String())
	}
	log, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return looks, string(log)
}

const (
	panelKitchen = `"speaker":{"id":"kitchen","kind":"sonos","host":"k","reachable":true,"volume":25,"playback":"PLAYING","can_play_pause":true}`
	panelOffice  = `"speaker":{"id":"office","kind":"heos","host":"o","reachable":false,"volume":null,"playback":"","can_play_pause":false}`
	panelRest    = `"speakers":[{"id":"kitchen","kind":"sonos","host":"k"},{"id":"office","kind":"heos","host":"o"}],"setup":{"configured":true}`
	panelNoTV    = `"tv":{"id":"","reachable":false},"tvs":[],`
	panelTV      = `"tv":{"id":"den","backend":"lg","reachable":true,"on":true,"volume":12},"tvs":[{"id":"den","kind":"lg","host":"d","default":true}],`
)

func TestPanelInAHomeWithOnlySpeakers(t *testing.T) {
	looks, calls := usePanel(t, map[string]string{
		"": "{" + panelNoTV + panelKitchen + "," + panelRest + "}", "-kitchen": "{" + panelNoTV + panelKitchen + "," + panelRest + "}",
		"-office": "{" + panelNoTV + panelOffice + "," + panelRest + "}",
	}, []string{"Pause", "office"}, "NOT ANSWERING")
	for i, l := range looks {
		if l.Switches != 0 || !l.has("Remote (Enter)", "Speaker controls", "kitchen", "office") {
			t.Errorf("look %d: %+v", i, l)
		}
	}
	if !looks[0].has("SPEAKER", "SONOS · PLAYING") || looks[0].has("Play") {
		t.Errorf("a Sonos that plays: %+v", looks[0])
	}
	if l := looks[2]; l.has("Play") || l.has("Pause") || !l.has("HEOS") {
		t.Errorf("a HEOS that doesn't answer: %+v", l)
	}
	contains(t, calls, "-s =kitchen sonos pause\n", "-s =office status --json\n")
	excludes(t, calls, "-t ", " tv ", "screen")
}

func TestPanelPicksASpeakerBesideATV(t *testing.T) {
	looks, calls := usePanel(t, map[string]string{
		"": "{" + panelTV + `"speaker":{},` + panelRest + "}", "-kitchen": "{" + panelTV + panelKitchen + "," + panelRest + "}",
	}, []string{"kitchen", "Pause", "den"}, "TV ON")
	tv := func(l panelLook) bool { return l.Switches > 0 && l.has("Touchpad, keys, typing, casting") }
	if !tv(looks[0]) || tv(looks[1]) || looks[1].Switches != 0 || !looks[1].has("SPEAKER", "Speaker controls") || !tv(looks[3]) {
		t.Errorf("the TV, the speaker and the TV again: %+v", looks)
	}
	contains(t, calls, "-s =kitchen status --json\n", "-s =kitchen sonos pause\n")
	excludes(t, calls, "vol ", "mute", " tv ")
}

// omarchyShell is where Quickshell and Omarchy are, with what's in its shell's Ui folder. Without
// them the test is skipped, so one that keeps a record asks before its first subtest.
func omarchyShell(t *testing.T) (qs, omarchy string, ui []os.DirEntry) {
	t.Helper()
	qs, err := exec.LookPath("qs")
	omarchy = os.Getenv("OMARCHY_PATH")
	if omarchy == "" {
		omarchy = "/usr/share/omarchy"
	}
	ui, uiErr := os.ReadDir(filepath.Join(omarchy, "shell", "Ui"))
	needQML(t, err == nil && uiErr == nil, "needs Quickshell and Omarchy's shell")
	return qs, omarchy, ui
}
