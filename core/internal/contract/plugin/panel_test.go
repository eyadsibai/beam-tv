//go:build linux || darwin

package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func privateEnv(home, path string) []string {
	return []string{"PATH=" + path, "HOME=" + home, "TMPDIR=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(home, "run"), "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(home, "run/bus"),
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + filepath.Join(home, "run/bus"), "BEAM_NO_DISCOVERY=1"}
}

func installCommand(t *testing.T) string {
	t.Helper()
	// Join Panel.qml's quoted JS fragments, including any escaped characters, as the actual button does.
	expr := section(t, qml(t, "Panel"), "property string installCommand:", "\n  function runInstall")
	var command strings.Builder
	for _, literal := range regexp.MustCompile(`"(?:[^"\\]|\\.)*"`).FindAllString(expr, -1) {
		var part string
		if err := json.Unmarshal([]byte(literal), &part); err != nil {
			t.Fatal(err)
		}
		command.WriteString(part)
	}
	if command.Len() == 0 {
		t.Fatal("installCommand is empty")
	}
	return command.String()
}

// Run only the actual command-selection expression, with every package manager replaced by
// a harmless script and no host tools on PATH. No package is installed by these tests.
func runInstall(t *testing.T, tools []string, wantCode int) (calls []string, stdout string) {
	t.Helper()
	home := t.TempDir()
	fake := filepath.Join(home, "bin")
	mkdir(t, fake)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		write(t, filepath.Join(fake, tool), "#!"+sh+"\necho \""+tool+" $*\" >>\"$HOME/calls\"\n", 0o755)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "-c", installCommand(t))
	cmd.Env, cmd.Dir = privateEnv(home, fake), home
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || ctx.Err() != nil {
			t.Fatalf("install selection: %v", err)
		}
		code = exit.ExitCode()
	}
	if code != wantCode {
		t.Fatalf("install selection exit %d, want %d: %s", code, wantCode, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(data) > 0 {
		calls = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
	return calls, string(out)
}

func TestInstallBeam_ArchTakesTheAURPackage(t *testing.T) {
	calls, _ := runInstall(t, []string{"pacman", "yay", "paru"}, 0)
	equal(t, "package manager", calls, []string{"yay -S --needed rimokon-bin"})
	calls, _ = runInstall(t, []string{"pacman", "paru", "nix"}, 0)
	equal(t, "package manager", calls, []string{"paru -S --needed rimokon-bin"})
	calls, out := runInstall(t, []string{"pacman", "nix"}, 1)
	if len(calls) != 0 {
		t.Errorf("unexpected package manager calls: %v", calls)
	}
	contains(t, out, "aur.archlinux.org/packages/rimokon-bin")
}

func TestInstallBeam_ElsewhereNixThenHomebrewThenTheGuide(t *testing.T) {
	calls, _ := runInstall(t, []string{"nix", "brew"}, 0)
	equal(t, "package manager", calls, []string{"nix profile install github:eyadsibai/rimokon"})
	calls, _ = runInstall(t, []string{"brew"}, 0)
	equal(t, "package manager", calls, []string{"brew install eyadsibai/tap/rimokon"})
	calls, out := runInstall(t, nil, 1)
	if len(calls) != 0 {
		t.Errorf("unexpected package manager calls: %v", calls)
	}
	contains(t, out, "https://github.com/eyadsibai/rimokon#install")
}

func TestInstallBeam_ThePanelInstallsInsteadOfLinking(t *testing.T) {
	panel := qml(t, "Panel")
	excludes(t, panel, "openUrlExternally")
	contains(t, panel, `Quickshell.execDetached(["omarchy-launch-floating-terminal-with-presentation", root.installCommand])`, "if (media.missingCli) root.runInstall()")
	contains(t, section(t, panel, `label: strings.t("panel.install")`, "}"), "onActivated: root.runInstall()")
}

func TestInstallBeam_ItKeepsLookingForBeamWithoutFlippingThePanel(t *testing.T) {
	panel := qml(t, "Panel")
	timer := section(t, panel, "id: installDone", "\n  }")
	contains(t, timer, "running: media.missingCli", "interval: fastTries > 0 ? 20000 : 120000")
	excludes(t, timer, "recheck")
	contains(t, section(t, panel, "id: beamProbe", "\n  }"), `command: ["sh", "-c", "command -v beam >/dev/null"]`, "if (code === 0 && media.missingCli) media.recheck()")
	rejects(t, panel, `missingCli\s*=[^=]`)
	contains(t, qmlFunction(t, panel, "runInstall"), "if (media.missingCli) installDone.restart()")
}

func TestTidy_CommonsIsImportedAndUsedOneWay(t *testing.T) {
	for _, path := range matchingFiles(t, "*.qml") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			text := read(t, path)
			contains(t, text, "\nimport qs.Commons as Commons\n")
			// The delimiters express the two single-character lookarounds in the previous test.
			rejects(t, text, `(?m)(^|[^\pL\pN_.])(Color|I18n|Translations)[.\s{]`)
			if regexp.MustCompile(`(?m)(^|[^\pL\pN_.])Style\.`).MatchString(text) {
				contains(t, text, "\nimport qs.Commons\n")
			}
		})
	}
}

func TestTidy_TheBarIconTakesTheBarsForeground(t *testing.T) {
	contains(t, section(t, qml(t, "Panel"), "  BarIconButton {", "\n  }"), "foreground: root.barForeground")
}

func TestTidy_TheBarIconFitsAVerticalBar(t *testing.T) {
	panel := qml(t, "Panel")
	button := section(t, panel, "  BarIconButton {", "\n  }")
	for _, prop := range []string{"labelText:", "fixedWidth:", "fixedHeight:", "width:", "height:"} {
		excludes(t, button, "\n    "+prop)
	}
	contains(t, panel, "implicitWidth: button.implicitWidth\n  implicitHeight: button.implicitHeight")
}

func TestTidy_QMLLint(t *testing.T) {
	const lint = "/usr/lib/qt6/bin/qmllint"
	omarchy := os.Getenv("OMARCHY_PATH")
	if omarchy == "" {
		omarchy = "/usr/share/omarchy"
	}
	shell := filepath.Join(omarchy, "shell")
	for _, path := range []string{lint, filepath.Join(shell, "Commons/qmldir")} {
		st, err := os.Stat(path)
		needQML(t, err == nil && st.Mode().IsRegular(), "needs qmllint and Omarchy's shell")
	}
	home := t.TempDir()
	mkdir(t, filepath.Join(home, "run"))
	mkdir(t, filepath.Join(home, "qs"))
	for _, module := range []string{"Commons", "Ui"} {
		if err := os.Symlink(filepath.Join(shell, module), filepath.Join(home, "qs", module)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	args := append([]string{"-I", home, "-I", "/usr/lib/qt6/qml"}, matchingFiles(t, "*.qml")...)
	cmd := exec.CommandContext(ctx, lint, args...)
	cmd.Env, cmd.Dir = privateEnv(home, "/usr/bin:/bin"), home
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if ctx.Err() != nil || err != nil && !errors.As(err, &exit) {
		t.Fatalf("qmllint: %v", err)
	}
	// qmllint exits 1 when it has warnings: any other exit, or one with no warning said, is a
	// failed run, not a clean one
	said := false
	// These are outer IDs/model roles in QML delegates and Omarchy's untyped Style/bar members.
	for _, line := range strings.Split(string(out), "\n") {
		said = said || strings.HasPrefix(line, "Warning") || strings.HasPrefix(line, "Error")
		if (strings.HasPrefix(line, "Warning") || strings.HasPrefix(line, "Error")) && !strings.HasSuffix(line, "[unqualified]") && !strings.HasSuffix(line, "[missing-property]") {
			t.Error(line)
		}
	}
	if err != nil && (exit.ExitCode() != 1 || !said) {
		t.Fatalf("qmllint: %v, with no warning to say why:\n%s", err, out)
	}
}

// needQML skips a test that needs Quickshell, qmllint or Omarchy's shell when they aren't
// here, or fails it under RIMOKON_PLUGIN_QML=1: the checks job's step that installs them (ci.yml)
// sets it, so they can't quietly stop running there. The other strict runs don't have them.
func needQML(t *testing.T, ok bool, why string) {
	t.Helper()
	if ok {
		return
	}
	if os.Getenv("RIMOKON_PLUGIN_QML") == "1" {
		t.Fatalf("%s (RIMOKON_PLUGIN_QML is set)", why)
	}
	t.Skip(why)
}
