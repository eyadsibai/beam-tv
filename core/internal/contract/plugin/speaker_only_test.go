//go:build linux || darwin

package plugin

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// Execute the real QML handlers and bindings with recording process and loader
// doubles. A speaker-only status must never start a TV command through either
// the switch, keyboard/IPC handlers, or the remote's pipe. The remote it opens is the speaker's.
func TestSpeakerOnlyPanelNeverStartsTVCommands(t *testing.T) {
	service, panel, remote := qml(t, "Service"), qml(t, "Panel"), appQML(t, "RemotePipe")
	var source strings.Builder
	for _, name := range []string{"needsSetup", "tvReachable", "canControlTV"} {
		prefix := "readonly property bool " + name + ": "
		if strings.Contains(service, prefix) {
			expr := strings.SplitN(lineWith(t, service, prefix), prefix, 2)[1]
			source.WriteString("Object.defineProperty(globalThis, '" + name + "', {get: () => (" + expr + ")});\n")
		}
	}
	for _, name := range []string{"run", "setTvPower", "setScreen", "setScreenLayout", "toggleHeadless"} {
		source.WriteString(qmlFunction(t, service, name) + "\n}\n")
	}
	for _, name := range []string{"toggleTvPower", "toggleScreen"} {
		source.WriteString(lineWith(t, service, "function "+name+"()") + "\n")
	}
	for _, name := range []string{"primaryAction", "openWindow", "openCheckedWindow"} {
		source.WriteString(qmlFunction(t, panel, name) + "\n}\n")
	}
	for _, name := range []string{"openRemote", "toggleRemote", "openCaster"} {
		source.WriteString(lineWith(t, panel, "function "+name+"()") + "\n")
	}
	switchBlock := suffix(t, panel, "id: powerSwitch")
	source.WriteString("function powerEnabled() { return " + strings.TrimSpace(strings.SplitN(lineWith(t, switchBlock, "enabled:"), "enabled:", 2)[1]) + "; }\n")
	audio := suffix(t, panel, "// The speaker when one is set up")
	source.WriteString("function audioVisible() { return " + strings.TrimSpace(strings.SplitN(lineWith(t, audio, "visible:"), "visible:", 2)[1]) + "; }\n")
	pipe := suffix(t, remote, "// ---- the child ----")
	const live = "readonly property bool live: "
	source.WriteString("Object.defineProperty(globalThis, 'live', {get: () => (" + strings.SplitN(lineWith(t, pipe, live), live, 2)[1] + ")});\n")
	source.WriteString("function pipeCommand() { return " + strings.TrimSpace(strings.SplitN(lineWith(t, pipe, "command:"), "command:", 2)[1]) + "; }\n")
	source.WriteString("function pipeRuns() { return " + strings.TrimSpace(strings.SplitN(lineWith(t, pipe, "running:"), "running:", 2)[1]) + "; }\n")
	const mock = `
var loaded = true, missingCli = false, migrationPending = false;
var status = {setup: {configured: true}, tv: {reachable: false, on: false}, tvs: [],
              speaker: {id: 'arc', kind: 'sonos', reachable: true, volume: 25}};
var setup = status.setup, tv = status.tv, tvs = status.tvs;
var _tvPower = -1, _screenActive = -1, sleepEnd = 0, screenActive = false;
var runningLabel = '', actionKind = '', actionStatus = '', lastError = '';
String.prototype.arg = function() {return String(this);};
function targeted(args) {return args;}
function targetedFor(name,args) {return args;}
var target = "", starts = [], strings = {t(x) {return x;}}, timer = {restart() {}, stop() {}};
var statusClear = timer, errorHold = timer, powerSettle = timer, screenSettle = timer;
var tvOn = false;
var actionProcess = {command: [], get running() {return false;}, set running(v) {if (v) starts.push(this.command.join(' '));}};
var media = {get missingCli() {return missingCli;}, get needsSetup() {return needsSetup;}, get canControlTV() {return globalThis.canControlTV;},
  pickedSpeaker: "arc", get speakerMode() {return this.pickedSpeaker !== "";}, canControlAudio: true};
var remote = {visible: true, held: false, svc: media, get onTv() {return media.canControlTV;}};
var windowOpen = {command: [], get running() {return false;}, set running(v) {if (v) starts.push(this.command.join(' '));}};
media.targeted = args => args;
remote.svc.beam = args => ["beam"].concat(args);
var root = {close() {}, open() {}, runInstall() {starts.push('install');}, runSetup() {starts.push('setup');},
  openRemote, toggleRemote, checkWindows() {openCheckedWindow();}, beamStamp: "checked", windowProblem: "", requestedWindow: "", openingWindow: false};
function check(want, description) {
  if (JSON.stringify(starts) !== JSON.stringify(want)) throw new Error(description + ': ' + JSON.stringify(starts));
  starts = [];
}
// These call sites simulate keyboard, IPC, direct action and Return, even if
// the UI binding is disabled. Recording a remote load records its pipe start.
toggleTvPower(); setTvPower(false);
toggleScreen(); setScreenLayout('mirror'); toggleHeadless(); openCaster();
check([], 'speaker-only status started TV commands');
if (powerEnabled() || pipeRuns()) throw new Error('speaker-only TV controls enabled');
if (!audioVisible()) throw new Error('speaker-only audio controls hidden');
for (const open of [primaryAction, openRemote, toggleRemote]) { open(); root.openingWindow = false; }
check(['beam -s =arc remote --window', 'beam -s =arc remote --window', 'beam -s =arc remote --window --toggle'], "the speaker's remote");
media.canControlAudio = false; // out of the settings
primaryAction(); toggleRemote(); check([], 'a speaker that is gone has no remote');
media.pickedSpeaker = "";

// A saved but sleeping TV is valid, as is a reachable explicit host override.
for (const status of [{tvs:[{id:'den'}], tv:{reachable:false}}, {tvs:[], tv:{reachable:true}}]) {
  tvs = status.tvs; tv = status.tv; target = tvs.length ? tvs[0].id : "";
  if (!powerEnabled()) throw new Error('TV power disabled for a valid TV');
  setTvPower(true); setTvPower(false); primaryAction();
  check(['beam tv on','beam tv off','beam remote --window'], 'normal TV controls');
  root.openingWindow = false;
}
// Losing the last TV also makes an already-created remote's pipe ineligible.
tvs = []; tv = {reachable:false}; target = "";
if (pipeRuns()) throw new Error('remote pipe eligible after removing last TV');
root.requestedWindow = "remote"; root.openingWindow = false;
openCheckedWindow(); check([], 'late window check must not launch after the last TV was removed');
`
	node, err := exec.LookPath("node")
	contract.Need(t, err == nil, "needs node")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", source.String()+mock)
	cmd.Dir, cmd.Env = home, privateEnv(home, filepath.Dir(node))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("speaker-only panel: %v\n%s", err, out)
	}
}
