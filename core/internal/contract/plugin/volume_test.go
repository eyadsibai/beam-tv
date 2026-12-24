//go:build linux || darwin

package plugin

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// runShell runs a Quickshell shell offscreen in a scratch home until it quits, and returns
// what it said.
func runShell(t *testing.T, source string) string {
	t.Helper()
	qs, err := exec.LookPath("qs")
	needQML(t, err == nil, "needs Quickshell")
	home := contract.New(t).Dir
	path := filepath.Join(home, "shell.qml")
	write(t, path, source, 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, qs, "-p", path)
	cmd.Env = append(privateEnv(home, "/usr/bin:/bin"), "QT_QPA_PLATFORM=offscreen")
	cmd.Dir = home
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 5 * time.Second
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	var exit *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &exit) {
		t.Fatalf("Quickshell: %v: %s", err, output.String())
	}
	return output.String()
}

// The pipe's volume line is the TV's own (#617). The remote hands it to the service, whose
// applyTvVolume runs here as Service.qml has it: with a speaker linked, the volume and mute
// the bar shows stay the speaker's; with none they follow the TV's line. A level being set
// shows until its command ends, and only a mute or unmute on its way (#643), not a level
// being set, holds the mute the bar asked for.
func TestVolume_ThePipesVolumeLineIsTheTVsOnly(t *testing.T) {
	contains(t, lineWith(t, appQML(t, "RemoteWindow"), "m.volume"), "if (m.volume !== undefined && win.connected && !win.rebinding) svc.applyTvVolume(m.volume, m.muted === true)")
	service := appQML(t, "Service")
	var shell strings.Builder
	shell.WriteString("import QtQuick\nimport Quickshell\nShellRoot {\n  id: root\n")
	for _, property := range []string{"  property var tv: ", "  property var sonos: ", "  property int _volume: ", "  property int _muted: ",
		"  readonly property bool sonosMuted: ", "  readonly property bool hasSonos: ", "  readonly property bool muted: ",
		"  readonly property var _reportedVolume: ", "  readonly property int volume: ", "  property var _pendingVolume: "} {
		shell.WriteString(lineWith(t, service, property) + "\n")
	}
	for _, name := range []string{"applyTvVolume"} {
		shell.WriteString("  " + qmlFunction(t, service, name) + "\n  }\n")
	}
	shell.WriteString(`
  function queueBarVolume(level, muted) {}
  // Service.qml's volumeProcess, as far as these read it
  QtObject { id: volumeProcess; property bool running: false; property var command: [] }
  function show(name) {
    console.log("CASE " + name + ": volume " + volume + ", muted " + muted + "; the TV's " + tv.volume + ", " + tv.muted + "; slider " + _volume)
  }
  // A speaker at 25 or none, the TV at 10 unmuted, and the bar's volume command running
  function reset(speaker, running, pending) {
    sonos = speaker ? { host: "speaker.test", volume: 25, muted: false } : {}
    tv = { volume: 10, muted: false }
    _volume = -1
    _muted = running && running[0] === "mute" ? 1 : running && running[0] === "unmute" || pending && pending[0] === "unmute" ? 0 : -1
    _pendingVolume = pending ? { args: pending, target: "den" } : null
    volumeProcess.running = !!running
    volumeProcess.command = running ? ["beam"].concat(running) : []
  }
  Component.onCompleted: {
    reset(true); applyTvVolume(40, true); show("speaker")
    reset(true, ["vol", "30"]); _volume = 30; applyTvVolume(40, true); show("speaker, slider")
    reset(false); applyTvVolume(40, true); show("no speaker")
    reset(false, ["vol", "30"]); _volume = 30; applyTvVolume(40, true); show("slider")
    reset(false, ["mute"]); tv = Object.assign({}, tv, { muted: true }); applyTvVolume(40, false); show("mute")
    reset(false, ["unmute"]); applyTvVolume(40, true); show("unmute")
    reset(false, ["vol", "30"], ["unmute"]); _volume = 30; applyTvVolume(40, true); show("unmute queued")
    reset(false, ["vol", "up"]); applyTvVolume(40, true); show("step")
    console.log("DONE")
  }
  Timer { interval: 0; running: true; onTriggered: Qt.quit() }
}
`)
	out := runShell(t, shell.String())
	for _, want := range []string{
		"CASE speaker: volume 25, muted false; the TV's 40, true; slider -1",
		"CASE speaker, slider: volume 30, muted false; the TV's 40, true; slider 30",
		"CASE no speaker: volume 40, muted true; the TV's 40, true; slider -1",
		"CASE slider: volume 30, muted true; the TV's 40, true; slider 30",
		"CASE mute: volume 40, muted true; the TV's 40, false; slider -1",
		"CASE unmute: volume 40, muted false; the TV's 40, true; slider -1",
		"CASE unmute queued: volume 30, muted false; the TV's 40, true; slider 30",
		"CASE step: volume 40, muted true; the TV's 40, true; slider -1",
		"DONE",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Quickshell didn't say %q:\n%s", want, out)
		}
	}
}

// A local notice crosses the split only for the TV whose pipe is connected.
// Run the shipped functions with process/timer doubles. Missing Omarchy IPC
// must never turn a report into a TV action or leave stale work to replay.
func TestVolume_LinuxAppNotifiesOnlyTheMatchingBar(t *testing.T) {
	app, bar, panel := appQML(t, "Service"), qml(t, "Service"), qml(t, "Panel")
	contains(t, panel, "function tvVolume(name: string, level: int, muted: bool): void { media.applyTvVolume(name, level, muted) }")
	var script strings.Builder
	for _, name := range []string{"queueBarVolume", "flushBarVolume", "clearBarVolume"} {
		script.WriteString(qmlFunction(t, app, name) + "\n}\n")
	}
	for _, name := range []string{"applyTvVolume"} {
		script.WriteString(strings.Replace(qmlFunction(t, bar, name), "function applyTvVolume(", "function applyBarVolume(", 1) + "\n}\n")
	}
	mutedBinding := strings.TrimSpace(strings.SplitN(lineWith(t, bar, "readonly property bool muted:"), "muted:", 2)[1])
	script.WriteString("function barMuted() { return " + mutedBinding + "; }\n")
	script.WriteString(`
var target = "den", tv = {id:"den", volume:10, muted:false}, sonos = {};
var canControlTV = true, Style = {omarchy:true}, Quickshell = {env() {return "/fake";}};
var barVolumePending = null, calls = [], barVolumeNotice = {active:false, command:[],
  get running() {return this.active;}, set running(v) {this.active = v; if (v) calls.push(this.command);}};
var barVolumeTimer = {running:false, restart() {this.running = true;}, stop() {this.running = false;}};
var volumeProcess = {running:false, command:[]}, _pendingVolume = null, _muted = -1;
Object.defineProperties(globalThis, {hasSonos:{get:()=>!!sonos.host}, sonosMuted:{get:()=>sonos.muted === true}});
function check(ok, why) { if (!ok) throw Error(why + ": " + JSON.stringify({tv,barVolumePending,command:barVolumeNotice.command})); }
function send() { barVolumeTimer.running = false; flushBarVolume(); }
queueBarVolume(30,false); queueBarVolume(31,true); send();
check(calls.length === 1 && JSON.stringify(calls[0].slice(0,4)) === JSON.stringify(["env","OMARCHY_SHELL_IPC_TIMEOUT=2s","sh","-c"]) && calls[0][4].includes("omarchy-shell eyad.rimokon tvVolume") && JSON.stringify(calls[0].slice(5)) === JSON.stringify(["sh","den","31","true"]), "coalesce volume notices");
queueBarVolume(32,false); send(); check(calls.length === 1 && barVolumePending.level === 32, "busy IPC keeps latest pending");
clearBarVolume(); barVolumeNotice.running = false; send(); check(barVolumePending === null && calls.length === 1, "disconnected pipe never replays notice");
queueBarVolume(35,true); send(); check(calls.length === 2, "fresh pipe sends a new observation");
barVolumeNotice.running = false; send(); check(calls.length === 2, "missing or exited bar does not retry a completed notice");
Style.omarchy = false; queueBarVolume(36,false); send(); check(calls.length === 2, "standalone environment sends nothing");
Style.omarchy = true; target = ""; queueBarVolume(37,false); send(); check(calls.length === 2, "unknown TV identity sends nothing");
target = "den"; tv.id = "bedroom"; queueBarVolume(37,false); send(); check(calls.length === 2, "old room report sends nothing after switch");
tv.id = "den"; applyBarVolume("bedroom",40,true); check(tv.volume === 10 && !tv.muted, "bar ignores different room");
canControlTV = false; applyBarVolume("den",40,true); check(tv.volume === 10, "speaker-only bar ignores notice");
canControlTV = true; applyBarVolume("den",40,true); check(tv.volume === 40 && tv.muted, "matching room follows TV");
volumeProcess.running = true; volumeProcess.command = ["beam","-t","=den","unmute"]; _muted = 0;
applyBarVolume("den",41,true); check(tv.volume === 41 && tv.muted && !barMuted(), "pending local unmute wins while recording observation");
volumeProcess.command = ["beam","-t","=bedroom","unmute"]; _muted = -1; applyBarVolume("den",42,true); check(barMuted(), "other room mute cannot hold this room");
volumeProcess.command = ["beam","-t","=den","vol","30"]; _pendingVolume = {target:"den",args:["mute"]}; _muted = 1;
applyBarVolume("den",43,false); check(barMuted() && !tv.muted, "queued local mute wins");
_pendingVolume = {target:"bedroom",args:["mute"]}; _muted = -1; applyBarVolume("den",44,false); check(!barMuted(), "queued mute for a different room does not hold");
applyBarVolume("den",101,true); check(tv.volume === 44, "invalid volume refused");
sonos = {host:"speaker-fixture",muted:true,volume:25}; applyBarVolume("den",45,false);
check(barMuted() && tv.volume === 45 && !tv.muted, "linked speaker's mute is independent of TV");
`)
	node, err := exec.LookPath("node")
	contract.Need(t, err == nil, "needs node")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", script.String())
	cmd.Dir, cmd.Env = home, privateEnv(home, filepath.Dir(node))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("split volume notice: %v\n%s", err, out)
	}
}
