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
	contains(t, lineWith(t, qml(t, "RemoteWindow"), "m.volume"), "if (m.volume !== undefined) svc.applyTvVolume(m.volume, m.muted === true)")
	service := qml(t, "Service")
	var shell strings.Builder
	shell.WriteString("import QtQuick\nimport Quickshell\nShellRoot {\n  id: root\n")
	for _, property := range []string{"  property var tv: ", "  property var sonos: ", "  property int _volume: ",
		"  readonly property bool sonosMuted: ", "  readonly property bool hasSonos: ", "  readonly property bool muted: ",
		"  readonly property var _reportedVolume: ", "  readonly property int volume: ", "  property var _pendingVolume: "} {
		shell.WriteString(lineWith(t, service, property) + "\n")
	}
	for _, name := range []string{"applyTvVolume", "_muteInFlight"} {
		shell.WriteString("  " + qmlFunction(t, service, name) + "\n  }\n")
	}
	shell.WriteString(`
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
    _pendingVolume = pending || null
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
		"CASE mute: volume 40, muted true; the TV's 40, true; slider -1",
		"CASE unmute: volume 40, muted false; the TV's 40, false; slider -1",
		"CASE unmute queued: volume 30, muted false; the TV's 40, false; slider 30",
		"CASE step: volume 40, muted true; the TV's 40, true; slider -1",
		"DONE",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Quickshell didn't say %q:\n%s", want, out)
		}
	}
}
