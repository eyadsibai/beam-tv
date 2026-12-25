//go:build linux

package linuxapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const fakeStatus = `{"tv":{"id":"living_room","backend":"lg","reachable":true,"on":true,"volume":12,"app":"com.webos.app.home","app_builtin":"home"},"speaker":{},"screen":{},"setup":{"configured":true},"scenes":[{"name":"movie","description":"Lights down"}],"tvs":[{"id":"living_room","kind":"lg","host":"127.250.250.250"}]}`

// fakeBeam stands in for beam, a simulated receiver for each TV: status for a TV named with
// -t is status-<tv>.json when there is one, and what its pipe is sent goes to keys-<tv>. For a
// speaker named with -s it's speaker-<name>.json, and an error once there's a gone-<name>. A
// speaker it's told by the environment goes to told-speaker.
const fakeBeam = `#!/bin/sh
printf '%s\n' "beam $*" >> "$HOME/calls.log"
tv=default
if [ "$1" = -t ]; then tv=${2#=}; shift 2; fi
sp=
if [ "$1" = -s ]; then sp=${2#=}; shift 2; fi
if [ -n "$BEAM_SPEAKER" ]; then printf '%s\n' "$BEAM_SPEAKER $*" >> "$HOME/told-speaker"; fi
case "$*" in
  "status --json"|"status --json --remote-controls")
    if [ -e "$HOME/refuse-status" ]; then echo "fixture status refused" >&2; exit 1; fi
    if [ -e "$HOME/hold-status-$tv" ]; then
      rm -f "$HOME/hold-status-$tv"; : > "$HOME/status-started-$tv"
      while [ ! -e "$HOME/release-status-$tv" ]; do sleep 0.05; done
    fi
    if [ -n "$sp" ] && [ -e "$HOME/gone-$sp" ]; then echo "beam: no speaker called '$sp' (known: office)" >&2; exit 2; fi
    if [ -n "$sp" ] && [ -e "$HOME/speaker-$sp.json" ]; then cat "$HOME/speaker-$sp.json"
    elif [ -e "$HOME/status-$tv.json" ]; then cat "$HOME/status-$tv.json"; else cat "$HOME/status.json"; fi ;;
  *"apps --json"*) if [ -e "$HOME/apps.json" ]; then cat "$HOME/apps.json"; exit 0; fi
                  echo '{"apps":[{"id":"netflix","label":"Netflix","available":true}],"checked":true}' ;;
  "tv pipe")
    echo '{"ready":true,"pad":"pointer"}'
    if [ -e "$HOME/power-$tv" ]; then printf '{"power":"%s"}\n' "$(cat "$HOME/power-$tv")"; else echo '{"power":"Active"}'; fi
    if [ -e "$HOME/volume-$tv" ]; then cat "$HOME/volume-$tv"; fi
    while IFS= read -r line; do printf 'pipe< %s\n' "$line" >> "$HOME/calls.log"; printf '%s\n' "$line" >> "$HOME/keys-$tv"; done ;;
  "library list --json") echo '[]' ;;
  "tv input --json")
    while [ -e "$HOME/hold-inputs" ]; do sleep 0.05; done
    if [ -e "$HOME/refuse-inputs" ]; then echo "beam: the TV is busy" >&2; exit 1; fi
    echo '[{"id":"HDMI_1","label":"Game Console","connected":true},{"id":"HDMI_2","label":"PC","connected":false}]' ;;
  "move ="*)
    while [ -e "$HOME/hold-move" ]; do sleep 0.05; done
    if [ -e "$HOME/refuse-move" ]; then echo "rimokon: $tv shows HDMI 1, which can't be moved" >&2; exit 1; fi
    printf 'Moving playback…\nNetflix is open there. %s is paused.\n' "$tv" ;;
  "tv off"|"tv app netflix"|"show family_night"|"show news"|"mute"|"unmute"|"vol 34"|"vol 35")
    if [ -e "$HOME/hold-actions" ]; then
      : > "$HOME/action-started"
      while [ ! -e "$HOME/release-action" ]; do sleep 0.05; done
      : > "$HOME/action-done"
    fi
    if [ -e "$HOME/refuse-volume" ] && { [ "$1" = mute ] || [ "$1" = unmute ] || [ "$*" = "vol 34" ]; }; then
      echo "fixture volume refused" >&2; exit 1
    fi ;;
  "tv youtube --stdin"|"cast play --stdin")
    cat >/dev/null
    if [ -e "$HOME/hold-actions" ]; then
      : > "$HOME/action-started"
      while [ ! -e "$HOME/release-action" ]; do sleep 0.05; done
      : > "$HOME/action-done"
    fi ;;
  log*) cat >/dev/null ;;
esac
exit 0
`

const fakeCast = `#!/bin/sh
printf '%s\n' "cast $*" >> "$HOME/calls.log"
case "$1" in
  watch) echo '{"state":"idle","queue":[],"index":-1,"position":0,"duration":0}'; exec sleep 600 ;;
  videos) echo '[{"path":"/videos/Holiday.mkv","name":"Holiday.mkv","folder":"Videos","size":1048576,"mtime":0}]' ;;
  thumbs) cat >/dev/null ;;
  play|add)
    cat >/dev/null
    if [ -e "$HOME/hold-actions" ]; then
      : > "$HOME/action-started"
      while [ ! -e "$HOME/release-action" ]; do sleep 0.05; done
      : > "$HOME/action-done"
    fi ;;
esac
exit 0
`

var expectedWarnings = []string{"QFSFileEngine::open: No file name specified", "config watching disabled", "does not support setting window masks", "does not support propagateSizeHints", "QString::arg: Argument missing", "Detected locale", "Quickshell was built against Qt"}

type appState struct {
	Windows         []string          `json:"windows"`
	Titles          []string          `json:"titles"`
	Language        string            `json:"language"`
	RightToLeft     bool              `json:"rightToLeft"`
	OmarchyTheme    bool              `json:"omarchyTheme"`
	Background      string            `json:"background"`
	TV              string            `json:"tv"`
	Connected       bool              `json:"connected"`
	Tint            string            `json:"tint"`
	ReduceMotion    bool              `json:"reduceMotion"`
	MotionQueryDone bool              `json:"motionQueryDone"`
	ControlColor    string            `json:"controlColor"`
	LastError       string            `json:"lastError"`
	ActionStatus    string            `json:"actionStatus"`
	ActionKind      string            `json:"actionKind"`
	PendingActions  bool              `json:"pendingActions"`
	YouTubeStatus   string            `json:"youtubeStatus"`
	CanControlTV    bool              `json:"canControlTV"`
	TVOn            bool              `json:"tvOn"`
	Volume          int               `json:"volume"`
	Muted           bool              `json:"muted"`
	VolumeCommand   []string          `json:"volumeCommand"`
	Target          string            `json:"target"`
	Speaker         string            `json:"speaker"`
	Label           string            `json:"label"`
	Pending         string            `json:"pending"`
	PendingID       string            `json:"pendingId"`
	Requests        map[string]string `json:"requests"`
	Seen            []string          `json:"seen"`
	Pad             *struct {
		PadOn     bool    `json:"padOn"`
		Primed    bool    `json:"primed"`
		Travelled float64 `json:"travelled"`
	} `json:"pad"`
	Prompts struct {
		Remote bool `json:"remote"`
		Cast   bool `json:"cast"`
	} `json:"prompts"`
}

type smoke struct {
	t             *testing.T
	home, qs, app string
	env           []string
	proc          *exec.Cmd
	done          chan struct{}
	result        error
	logFile       string
	detached      []int
}

func needQuickshell(t *testing.T) string {
	t.Helper()
	qs, err := exec.LookPath("qs")
	if err != nil {
		qs, err = exec.LookPath("quickshell")
	}
	if err != nil {
		if os.Getenv("RIMOKON_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatal("the Linux app job requires Quickshell")
		}
		t.Skip("needs Quickshell (qs)")
	}
	return qs
}

func newSmoke(t *testing.T) *smoke {
	t.Helper()
	// Quickshell adds /quickshell/by-id/<id>/ipc.sock; keep the Unix socket
	// path short even when a subtest has a long descriptive name.
	home, err := os.MkdirTemp("", "beam-q-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	s := &smoke{t: t, home: home, qs: needQuickshell(t), app: contract.Repo("apps", "linux"), logFile: filepath.Join(home, "qs.log")}
	for _, dir := range []string{"bin", "config", "state", "cache", "data", "run", "tmp"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"sh", "cat", "sleep", "env"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(home, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(s.qs, filepath.Join(home, "bin", "qs")); err != nil {
		t.Fatal(err)
	}
	s.write("bin/beam", fakeBeam, 0755)
	s.write("bin/cast", fakeCast, 0755)
	s.write("status.json", fakeStatus, 0600)
	s.write("calls.log", "", 0600)
	s.env = []string{"HOME=" + home, "PATH=" + filepath.Join(home, "bin"), "TMPDIR=" + filepath.Join(home, "tmp"),
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_STATE_HOME=" + filepath.Join(home, "state"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_RUNTIME_DIR=" + filepath.Join(home, "run"), "QT_QPA_PLATFORM=offscreen", "LANG=C.UTF-8",
		"BEAM_NO_DISCOVERY=1", "OMARCHY_PATH=" + filepath.Join(home, "no-omarchy"), "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(home, "run/bus"),
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + filepath.Join(home, "run/bus"), "NO_COLOR=1"}
	t.Cleanup(s.stop)
	return s
}

func (s *smoke) write(name, text string, mode os.FileMode) {
	s.t.Helper()
	file := filepath.Join(s.home, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), mode); err != nil {
		s.t.Fatal(err)
	}
}

func (s *smoke) start(window string, extra ...string) {
	s.t.Helper()
	log, err := os.Create(s.logFile)
	if err != nil {
		s.t.Fatal(err)
	}
	s.proc = exec.Command(s.qs, "-p", s.app)
	// beam starts the app on the TV the command named, or the default: here, living_room
	s.proc.Env = append(append(slices.Clone(s.env), "BEAM_WINDOW="+window, "BEAM_TV=living_room"), extra...)
	s.proc.Stdout, s.proc.Stderr = log, log
	s.proc.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := s.proc.Start(); err != nil {
		log.Close()
		s.t.Fatal(err)
	}
	s.done = make(chan struct{})
	go func() {
		s.result = s.proc.Wait()
		log.Close()
		close(s.done)
	}()
}

func (s *smoke) stop() {
	if s.proc == nil || s.done == nil {
		return
	}
	select {
	case <-s.done:
		return
	default:
	}
	_ = syscall.Kill(-s.proc.Process.Pid, syscall.SIGKILL)
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		s.t.Error("Quickshell did not exit during cleanup")
	}
}

func (s *smoke) log() string {
	b, _ := os.ReadFile(s.logFile)
	return string(b)
}
func (s *smoke) calls() string {
	b, _ := os.ReadFile(filepath.Join(s.home, "calls.log"))
	return string(b)
}
func (s *smoke) exists(file string) bool {
	_, err := os.Stat(filepath.Join(s.home, file))
	return err == nil
}

func (s *smoke) ipc(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.qs, append([]string{"-p", s.app, "ipc", "call", "beam"}, args...)...)
	cmd.Env = s.env
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (s *smoke) call(args ...string) {
	s.t.Helper()
	if out, err := s.ipc(args...); err != nil {
		s.t.Fatalf("IPC %v: %v (%s)\n%s", args, err, out, s.log())
	}
}

func (s *smoke) waitFor(what string, check func(appState) bool) appState {
	s.t.Helper()
	end := time.Now().Add(30 * time.Second)
	var last string
	for time.Now().Before(end) {
		select {
		case <-s.done:
			s.t.Fatalf("Quickshell exited waiting for %s: %v\n%s", what, s.result, s.log())
		default:
		}
		out, err := s.ipc("state")
		last = out
		if err == nil {
			var state appState
			if json.Unmarshal([]byte(out), &state) == nil && check(state) {
				return state
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.t.Fatalf("no %s; last state %q\n%s", what, last, s.log())
	return appState{}
}

func (s *smoke) waitExit(extraWarnings ...string) {
	s.t.Helper()
	select {
	case <-s.done:
		if s.result != nil {
			s.t.Fatalf("Quickshell exited: %v\n%s", s.result, s.log())
		}
	case <-time.After(20 * time.Second):
		s.t.Fatalf("Quickshell did not quit\n%s", s.log())
	}
	allowed := append(slices.Clone(expectedWarnings), extraWarnings...)
	warning := regexp.MustCompile(`\b(WARN|ERROR|FATAL)\b`)
	for _, line := range strings.Split(s.log(), "\n") {
		if warning.MatchString(line) && !slices.ContainsFunc(allowed, func(w string) bool { return strings.Contains(line, w) }) {
			s.t.Errorf("unexpected Quickshell output: %s", line)
		}
	}
}

func (s *smoke) quit() { s.t.Helper(); s.call("close"); s.waitExit() }

func requireCalls(t *testing.T, s *smoke, calls ...string) {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		text := s.calls()
		if slices.ContainsFunc(calls, func(c string) bool { return !slices.Contains(strings.Split(text, "\n"), c) }) {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		return
	}
	t.Errorf("expected calls %v, got %s", calls, s.calls())
}

func TestSmokeRemoteThenCaster(t *testing.T) {
	s := newSmoke(t)
	s.start("remote")
	state := s.waitFor("connection to the TV", func(state appState) bool { return state.Connected })
	if !slices.Equal(state.Windows, []string{"remote"}) || !slices.Equal(state.Titles, []string{"Rimokon remote"}) || state.TV != "living_room" || state.RightToLeft {
		t.Fatalf("remote state %#v", state)
	}
	requireCalls(t, s, "beam -t =living_room status --json --remote-controls", "beam -t =living_room tv pipe", "cast watch", "beam -t =living_room apps --json")
	s.call("open", "cast")
	state = s.waitFor("caster", func(state appState) bool { return slices.Equal(state.Windows, []string{"remote", "cast"}) })
	if !slices.Equal(state.Titles, []string{"Rimokon remote", "Rimokon Cast"}) {
		t.Errorf("titles %v", state.Titles)
	}
	requireCalls(t, s, "cast videos", "beam library list --json")
	s.quit()
}

func TestSmokeClosingLastWindowQuits(t *testing.T) {
	s := newSmoke(t)
	s.start("cast")
	s.waitFor("caster", func(state appState) bool { return slices.Equal(state.Windows, []string{"cast"}) })
	if strings.Contains(s.calls(), "tv pipe") {
		t.Error("caster alone opened TV pipe")
	}
	s.call("toggle", "cast")
	s.waitExit()
}

func TestSmokeArabicAndOmarchyLanguage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		extra   []string
		omarchy bool
	}{{"locale", []string{"LANGUAGE=ar"}, false}, {"omarchy", []string{"LANGUAGE=en"}, true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSmoke(t)
			if tc.omarchy {
				s.write("config/omarchy/language", "ar\n", 0600)
			}
			s.start("remote", tc.extra...)
			state := s.waitFor("connection", func(state appState) bool { return state.Connected })
			var stringsAR map[string]any
			if err := json.Unmarshal([]byte(readSource(t, "apps", "linux", "i18n", "ar.json")), &stringsAR); err != nil {
				t.Fatal(err)
			}
			if state.Language != "ar" || !state.RightToLeft || !slices.Equal(state.Titles, []string{stringsAR["remote.windowTitle"].(string)}) {
				t.Fatalf("Arabic state %#v", state)
			}
			s.quit()
		})
	}
}

func TestSmokeThemePalette(t *testing.T) {
	s := newSmoke(t)
	s.start("remote")
	state := s.waitFor("connection", func(state appState) bool { return state.Connected })
	if state.OmarchyTheme || state.Background != "#240a23" {
		t.Errorf("default palette %#v", state)
	}
	s.quit()
	s.write(".local/state/omarchy/current/theme/colors.toml", `foreground = "#c0caf5"
background = "#1a1b26"
accent = "#7aa2f7"
`, 0600)
	s.start("remote")
	state = s.waitFor("connection", func(state appState) bool { return state.Connected })
	if !state.OmarchyTheme || state.Background != "#1a1b26" {
		t.Errorf("Omarchy palette %#v", state)
	}
	s.quit()
}

// Copy just the app sources for extra test-only IPC probes; the production app
// keeps its normal public interface and never exposes a test action.
func (s *smoke) copyApp() {
	s.t.Helper()
	source := s.app
	if source == filepath.Join(s.home, "app") {
		return // copied already: probes and fixture commands both edit the one copy
	}
	s.app = filepath.Join(s.home, "app")
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(s.app, rel)
		if entry.IsDir() {
			return os.MkdirAll(dest, 0700)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, b, 0600)
	})
	if err != nil {
		s.t.Fatal(err)
	}

}

func (s *smoke) withProbes() {
	s.t.Helper()
	s.copyApp()
	servicePath := filepath.Join(s.app, "Service.qml")
	service, err := os.ReadFile(servicePath)
	if err != nil {
		s.t.Fatal(err)
	}
	needleService := "id: root"
	if !strings.Contains(string(service), needleService) {
		s.t.Fatal("missing service root")
	}
	// testSeen: every TV the status said, from when a test clears it
	serviceText := strings.Replace(string(service), needleService, needleService+"\n  readonly property var testVolumeCommand: volumeProcess.command"+
		"\n  property var testSeen: []\n  onTvChanged: testSeen = testSeen.concat([String(tv.id || \"\")])", 1)
	if err := os.WriteFile(servicePath, []byte(serviceText), 0600); err != nil {
		s.t.Fatal(err)
	}
	remotePath := filepath.Join(s.app, "RemoteWindow.qml")
	remote, err := os.ReadFile(remotePath)
	if err != nil {
		s.t.Fatal(err)
	}
	needleRemote := "  function key(name) {"
	if !strings.Contains(string(remote), needleRemote) {
		s.t.Fatal("missing remote key function")
	}
	remoteText := strings.Replace(string(remote), needleRemote, `  function testHoldPad() { padOn = true; pad.primed = true; pad.travelled = 0 }
  function testPad() { return { padOn: padOn, primed: pad.primed, travelled: pad.travelled } }
`+needleRemote, 1)
	if err := os.WriteFile(remotePath, []byte(remoteText), 0600); err != nil {
		s.t.Fatal(err)
	}
	path := filepath.Join(s.app, "shell.qml")
	raw, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	text := string(raw)
	needle := `    function state(): string {`
	if !strings.Contains(text, needle) {
		s.t.Fatal("missing state IPC")
	}
	text = strings.Replace(text, needle, `    function testFailure(kind: string): void {
      if (kind === "power") media.setTvPower(false)
      else if (kind === "volume") media.setVolume(34)
      else if (kind === "volume35") media.setVolume(35)
      else if (kind === "mute") media.toggleMute()
      else if (kind === "volume-debounce") { media.setVolume(34); media.toggleMute() }
      else if (kind === "volume-queue") { media.runVolume(["vol", "34"]); media.runVolume(["vol", "35"]) }
      else if (kind === "youtube") media.playYouTubeLink("https://youtu.be/dQw4w9WgXcQ")
      else if (kind === "cast") media.castInput(["play"], ["/videos/Holiday.mkv"])
    }
    function testKey(name: string): void { if (remoteLoader.item) remoteLoader.item.key(name) }
    function testHoldPad(): void { if (remoteLoader.item) remoteLoader.item.testHoldPad() }
    function testAccept(id: string): string { media.testSeen = []; return media.answerSwitch(id, true) }
    function testVolumeAccept(id: string): string { media.setVolume(31); return media.answerSwitch(id, true) }
    function testAction(kind: string): void {
      testFailure(kind)
      app.remoteOpen = false
      app.casterOpen = false
    }
`+needle, 1)
	text = strings.Replace(text, `        language: I18n.language,`, `        tint: String(Style.normalFillFor(Style.foreground, Style.accent)), reduceMotion: Style.reduceMotion,
        motionQueryDone: !Style.hyprctl.running, controlColor: String(Style.shellValues["controls.normal-color"] || ""),
        lastError: media.lastError, actionStatus: media.actionStatus, actionKind: media.actionKind,
        pendingActions: media.pendingActions, canControlTV: media.canControlTV, youtubeStatus: media.youtubeStatus, tvOn: media.tvOn, volume: media.volume, muted: media.muted,
        volumeCommand: media.testVolumeCommand, seen: media.testSeen,
        pad: remoteLoader.item ? remoteLoader.item.testPad() : null,
        prompts: { remote: remoteLoader.item ? remoteLoader.item.promptShown : false, cast: casterLoader.item ? casterLoader.item.promptShown : false },
        language: I18n.language,`, 1)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		s.t.Fatal(err)
	}
}

func TestReviewCLocaleWinsOverLowerPriority(t *testing.T) {
	for _, name := range []string{"C.UTF-8", "POSIX"} {
		t.Run(name, func(t *testing.T) {
			s := newSmoke(t)
			s.start("remote", "LANGUAGE=", "LC_ALL="+name, "LANG=ar_SA.UTF-8")
			state := s.waitFor("connection", func(state appState) bool { return state.Connected })
			if state.Language != "en" || state.RightToLeft {
				t.Errorf("%s locale chose %#v", name, state)
			}
			s.quit()
		})
	}
}

func TestReviewHexThemeControlTintAndAnimation(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	s.write(".config/omarchy/shell.toml", `[controls]
normal-color = "#aabbcc"
normal-fill-alpha = 0.25
`, 0600)
	s.write("bin/hyprctl", `#!/bin/sh
[ -n "$HOME" ] && : > "$HOME/hypr-query"
printf '%s\n\n%s\n' '{"option":"decoration:rounding","int":8}' '{"option":"animations:enabled","int":0}'
`, 0755)
	s.start("remote", "HYPRLAND_INSTANCE_SIGNATURE=sim-linuxapp")
	state := s.waitFor("connected with theme values", func(state appState) bool {
		return state.Connected && state.MotionQueryDone && s.exists("hypr-query") && state.ControlColor == "#aabbcc"
	})
	if state.Tint != "#40aabbcc" {
		t.Errorf("hex theme tint %q; want #40aabbcc", state.Tint)
	}
	if !state.ReduceMotion {
		t.Error("Hyprland disabled animations, but app still animates")
	}
	s.quit()
}

func TestReviewThemeRemovalRestoresDefaults(t *testing.T) {
	s := newSmoke(t)
	theme := ".local/state/omarchy/current/theme/colors.toml"
	s.write(theme, `background = "#1a1b26"`, 0600)
	s.start("remote")
	s.waitFor("theme loaded", func(state appState) bool {
		return state.Connected && state.OmarchyTheme && state.Background == "#1a1b26"
	})
	if err := os.Remove(filepath.Join(s.home, theme)); err != nil {
		t.Fatal(err)
	}
	s.waitFor("default theme restored", func(state appState) bool { return !state.OmarchyTheme && state.Background == "#240a23" })
	s.quit()
}

func TestReviewClosingWindowsLetsAcceptedActionsFinish(t *testing.T) {
	for _, kind := range []string{"power", "volume", "volume-queue", "youtube", "cast"} {
		t.Run(kind, func(t *testing.T) {
			s := newSmoke(t)
			s.withProbes()
			s.write("hold-actions", "", 0600)
			s.start("remote")
			s.waitFor("connection", func(state appState) bool { return state.Connected })
			s.call("testAction", kind)
			s.waitFor("last window closed, action still running", func(state appState) bool { return len(state.Windows) == 0 && s.exists("action-started") })
			s.write("release-action", "", 0600)
			s.waitExit()
			if !s.exists("action-done") {
				t.Error("app quit before accepted action finished")
			}
			if kind == "volume-queue" && !strings.Contains(s.calls(), "beam -t =living_room vol 35\n") {
				t.Errorf("queued volume command was lost: %s", s.calls())
			}
		})
	}
}

func TestReviewReopenDuringAcceptedAction(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	s.write("hold-actions", "", 0600)
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	s.call("testAction", "power")
	s.waitFor("last window closed, action still running", func(state appState) bool { return len(state.Windows) == 0 && s.exists("action-started") })
	s.call("open", "remote")
	s.write("release-action", "", 0600)
	s.waitFor("reopened remote after action", func(state appState) bool {
		return slices.Equal(state.Windows, []string{"remote"}) && s.exists("action-done")
	})
	s.quit()
}

func (s *smoke) copies() ([]int, error) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.qs, "-p", s.app, "list", "-j")
	cmd.Env = s.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("Quickshell list: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// Quickshell prints this message, even with -j, when no instance is running.
	// An arbitrary parse error must not be mistaken for successful cleanup.
	abs, err := filepath.EvalSymlinks(filepath.Join(s.app, "shell.qml"))
	if err == nil && strings.TrimSpace(string(out)) == fmt.Sprintf("No running instances for %q\nUse --all to list all instances.", abs) {
		return nil, nil
	}
	var rows []struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("Quickshell list returned invalid JSON: %w: %q", err, out)
	}
	var pids []int
	for _, row := range rows {
		if row.PID <= 0 || slices.Contains(pids, row.PID) {
			return nil, fmt.Errorf("Quickshell list returned invalid PID %d", row.PID)
		}
		pids = append(pids, row.PID)
	}
	if len(pids) > 0 {
		s.detached = slices.Clone(pids)
	}
	return pids, nil
}

func (s *smoke) stopDetached() {
	_, _ = s.ipc("close")
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		copies, err := s.copies()
		if err != nil {
			s.t.Error(err)
			break
		}
		if len(copies) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, pid := range s.detached {
		if err := s.killDetached(pid); err != nil {
			s.t.Error(err)
		}
	}
	s.t.Error("detached Quickshell cleanup was not confirmed")
}

func (s *smoke) killDetached(pid int) error {
	// Acquire the process handle first, then verify its environment, as the
	// contract watchdog does. On Linux the handle's pidfd prevents PID reuse from
	// redirecting the signal after verification.
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer p.Release()
	env, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	fields := strings.Split(string(env), "\x00")
	if !slices.Contains(fields, "HOME="+s.home) || !slices.Contains(fields, "XDG_RUNTIME_DIR="+filepath.Join(s.home, "run")) {
		return fmt.Errorf("refused to stop an app outside the scratch runtime: %d", pid)
	}
	if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func (s *smoke) withFixtureCommands() {
	s.t.Helper()
	s.copyApp()
	// The native launcher's real tools have priority over inherited PATH. Use
	// only differently named fixtures for this scratch QML copy, keeping the
	// actual window lifecycle while preventing real Beam and cast actions.
	s.write("bin/beam-fixture", fakeBeam, 0755)
	s.write("bin/cast-fixture", fakeCast, 0755)
	for _, name := range []string{"Service.qml", "RemoteWindow.qml", "CastWindow.qml"} {
		path := filepath.Join(s.app, name)
		data, err := os.ReadFile(path)
		if err != nil {
			s.t.Fatal(err)
		}
		// beam(["cast", ...]) is beam's own cast command: it stays as written
		text := strings.NewReplacer(`beam(["cast"`, `beam(["cast"`, `["beam"`, `["beam-fixture"`, `["cast"`, `["cast-fixture"`).Replace(string(data))
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			s.t.Fatal(err)
		}
	}
}

func TestTwoOpensStartOne(t *testing.T) {
	s := newSmoke(t)
	s.withFixtureCommands()
	t.Cleanup(s.stopDetached)
	// The real built Beam starts Quickshell; the scratch app's actions still
	// resolve only the synthetic fixtures.
	h := contract.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var cmds []*exec.Cmd
	var outputs []*bytes.Buffer
	for _, window := range []string{"remote", "cast"} {
		cmd := exec.CommandContext(ctx, h.Path("install/bin/beam"), window, "--window")
		cmd.Env = append(slices.Clone(s.env), "BEAM_APP_DIR="+s.app)
		out := new(bytes.Buffer)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			for _, started := range cmds {
				_ = started.Process.Kill()
				_ = started.Wait()
			}
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
		outputs = append(outputs, out)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("concurrent open: %v %s", err, outputs[i].String())
		}
	}
	if got, err := s.copies(); err != nil || len(got) != 1 {
		t.Fatalf("want one Quickshell copy, got %v (%v)", got, err)
	}
	state, err := s.ipc("state")
	if err != nil {
		t.Fatal(err)
	}
	var parsed appState
	if err = json.Unmarshal([]byte(state), &parsed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parsed.Windows, []string{"remote", "cast"}) {
		t.Errorf("both windows did not open: %s", state)
	}
	requireCalls(t, s, "beam status --json --remote-controls", "cast watch")
}

// Process launch itself can fail without emitting onExited. A failed accepted action must
// release its pending flag, while the private fixture PATH forbids finding a real CLI.
func TestReviewFailedActionStartupDoesNotHoldApp(t *testing.T) {
	for _, tc := range []struct{ kind, tool string }{{"power", "beam"}, {"volume", "beam"}, {"youtube", "beam"}, {"cast", "beam"}} {
		t.Run(tc.kind, func(t *testing.T) {
			s := newSmoke(t)
			s.withProbes()
			s.start("remote")
			s.waitFor("connection", func(state appState) bool { return state.Connected })
			if err := os.Remove(filepath.Join(s.home, "bin", tc.tool)); err != nil {
				t.Fatal(err)
			}
			s.call("testAction", tc.kind)
			const missing = "Process failed to start, likely because the binary could not be found"
			s.waitExit(missing)
			if !strings.Contains(s.log(), missing) {
				t.Error("failed-start witness never attempted the missing command")
			}
		})
	}
}

func TestReviewFailedActionStartupShowsErrorWhileWindowRemainsOpen(t *testing.T) {
	for _, kind := range []string{"power", "volume", "mute", "youtube"} {
		t.Run(kind, func(t *testing.T) {
			s := newSmoke(t)
			s.withProbes()
			s.start("remote")
			s.waitFor("connection", func(state appState) bool { return state.Connected })
			if err := os.Remove(filepath.Join(s.home, "bin/beam")); err != nil {
				t.Fatal(err)
			}
			s.call("testFailure", kind)
			const missing = "Process failed to start, likely because the binary could not be found"
			state := s.waitFor("failed command finished", func(state appState) bool { return !state.PendingActions && strings.Contains(s.log(), missing) })
			if !slices.Equal(state.Windows, []string{"remote"}) || state.LastError == "" || state.ActionStatus != "" || state.ActionKind != "" || state.YouTubeStatus != "" || !state.TVOn || state.Volume != 12 || state.Muted {
				t.Errorf("failed startup left stale state or no visible error: %#v", state)
			}
			s.call("close")
			s.waitExit(missing)
		})
	}
}

func TestReviewFailedMuteCancelsQueuedVolumeDebounce(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	if err := os.Remove(filepath.Join(s.home, "bin/beam")); err != nil {
		t.Fatal(err)
	}
	// Debounce a new level and try a mute in the same QML event. Failing
	// to start the mute drops the pending level and resets its sentinel.
	s.call("testFailure", "volume-debounce")
	const missing = "Process failed to start, likely because the binary could not be found"
	state := s.waitFor("failed mute and pending volume finished", func(state appState) bool {
		return !state.PendingActions && strings.Contains(s.log(), missing)
	})
	if !slices.Equal(state.VolumeCommand, []string{"beam", "-t", "=living_room", "mute"}) {
		t.Errorf("failed mute dispatched another volume command: %q", state.VolumeCommand)
	}
	if state.Volume != 12 || state.Muted || state.LastError == "" {
		t.Errorf("failed mute left incorrect state: %#v", state)
	}
	s.call("close")
	s.waitExit(missing)
}

func TestReviewDetachedListFailureIsDiagnosed(t *testing.T) {
	s := newSmoke(t)
	s.write("bin/broken-qs", "#!/bin/sh\necho fixture-list-failure >&2\nexit 17\n", 0755)
	s.qs = filepath.Join(s.home, "bin/broken-qs")
	if _, err := s.copies(); err == nil || !strings.Contains(err.Error(), "fixture-list-failure") {
		t.Errorf("failed list was treated as no copies: %v", err)
	}
}

func TestReviewDetachedCleanupRefusesUnownedProcess(t *testing.T) {
	s := newSmoke(t)
	other := t.TempDir()
	cmd := exec.Command("sleep", "30")
	cmd.Env = []string{"HOME=" + other, "XDG_RUNTIME_DIR=" + other, "BEAM_NO_DISCOVERY=1"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if err := s.killDetached(cmd.Process.Pid); err == nil || !strings.Contains(err.Error(), "outside the scratch runtime") {
		t.Errorf("cleanup did not refuse the unowned child: %v", err)
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("cleanup signaled the unowned child: %v", err)
	}
}

// Exercise the actual QML pipe and local Omarchy IPC command offscreen. The
// only shell on PATH is the fixture that records calls even when the bar is
// missing, and nothing reaches a device or the actual desktop.
func TestSmokeLiveVolumeCrossesTheSplit(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	s.write(".local/state/omarchy/current/theme/colors.toml", "foreground = \"#c0caf5\"\nbackground = \"#1a1b26\"\n", 0600)
	s.write("volume-living_room", `{"volume":39,"muted":true}`+"\n", 0600)
	s.write("bin/omarchy-shell", "#!/bin/sh\nprintf '%s\\n' \"omarchy-shell $*\" >> \"$HOME/calls.log\"\nexit 1\n", 0755)
	s.start("remote")
	s.waitFor("pipe volume", func(state appState) bool { return state.Connected && state.Volume == 39 && state.Muted })
	const notice = "omarchy-shell eyad.rimokon tvVolume living_room 39 true"
	requireCalls(t, s, notice)
	s.quit()
	if got := strings.Count(s.calls(), notice); got != 1 {
		t.Fatalf("a missing bar retried stale volume: %d calls", got)
	}
}

func TestSmokeSpeakerOnlyHasNoTVActions(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	s.write("status.json", `{"tv":{"id":"","reachable":false},"speaker":{"id":"audio","kind":"sonos","host":"127.0.0.1","reachable":true,"volume":25},"tvs":[],"setup":{"configured":true}}`, 0600)
	s.start("remote", "BEAM_TV=")
	s.waitFor("speaker status", func(state appState) bool { return state.Volume == 25 && !state.CanControlTV && !state.Connected })
	s.call("testFailure", "power")
	s.call("testFailure", "youtube")
	s.call("testFailure", "cast")
	s.call("testKey", "OK")
	s.quit()
	for _, bad := range []string{"tv pipe", "tv on", "tv off", "tv youtube", "cast play", "apps --json", "pipe<"} {
		if strings.Contains(s.calls(), bad) {
			t.Errorf("speaker-only app attempted %s: %s", bad, s.calls())
		}
	}
}

func TestSmokeRejectedVolumeRestoresObservedState(t *testing.T) {
	for _, kind := range []string{"mute", "volume"} {
		t.Run(kind, func(t *testing.T) {
			s := newSmoke(t)
			s.withProbes()
			s.start("remote")
			s.waitFor("connection", func(state appState) bool { return state.Connected })
			s.write("refuse-status", "", 0600)
			s.write("refuse-volume", "", 0600)
			s.call("testFailure", kind)
			state := s.waitFor("ordinary refusal completed", func(state appState) bool { return !state.PendingActions && state.LastError != "" })
			if state.Volume != 12 || state.Muted {
				t.Errorf("refusal held optimistic state despite failed refresh: %#v", state)
			}
			s.quit()
		})
	}
}

func TestSmokeRejectedOlderVolumeKeepsNewerEdit(t *testing.T) {
	s := newSmoke(t)
	s.withProbes()
	s.start("remote")
	s.waitFor("connection", func(state appState) bool { return state.Connected })
	s.write("refuse-status", "", 0600)
	s.write("refuse-volume", "", 0600)
	s.write("hold-actions", "", 0600)
	s.call("testFailure", "volume")
	requireCalls(t, s, "beam -t =living_room vol 34")
	s.call("testFailure", "volume35")
	s.waitFor("newer level", func(state appState) bool { return state.Volume == 35 && state.PendingActions })
	s.write("release-action", "", 0600)
	requireCalls(t, s, "beam -t =living_room vol 35")
	state := s.waitFor("both edits ended", func(state appState) bool { return !state.PendingActions })
	if state.Volume != 35 {
		t.Errorf("older refusal cleared newer edit: %#v", state)
	}
	s.quit()
}

// The touchpad's speed goes in the state folder that beam named, and no other is made for it.
func TestSmokeSavesInTheStateFolderItIsTold(t *testing.T) {
	s := newSmoke(t)
	s.copyApp()
	shell := filepath.Join(s.app, "shell.qml")
	raw, err := os.ReadFile(shell)
	if err != nil {
		t.Fatal(err)
	}
	const before = "    function state(): string {"
	text := strings.Replace(string(raw), before, "    function testSpeed(): void { app.saveRemote({ speed: 2 }) }\n"+before, 1)
	if text == string(raw) {
		t.Fatal("missing state IPC")
	}
	if err := os.WriteFile(shell, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(s.home, "state/rimokon")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	s.start("remote", "BEAM_APP_STATE="+state)
	s.waitFor("the remote", func(got appState) bool { return len(got.Windows) == 1 })
	s.call("testSpeed")
	saved := filepath.Join(state, "remote.json")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && !s.exists("state/rimokon/remote.json"); {
		time.Sleep(50 * time.Millisecond)
	}
	if got, err := os.ReadFile(saved); err != nil || strings.TrimSpace(string(got)) != `{"speed":2}` {
		t.Errorf("saved %q, %v", got, err)
	}
	if s.exists("state/beam") {
		t.Error("a second state folder was made")
	}
	s.quit()
}
