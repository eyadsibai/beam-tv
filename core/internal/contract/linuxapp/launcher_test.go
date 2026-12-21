//go:build linux || darwin

package linuxapp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const macMessage = "beam: on a Mac, the remote and the caster are in the Mac app (Beam, in the menu bar)\n"

func choicesHome(t *testing.T) *contract.Home {
	t.Helper()
	h := appHome(t)
	h.Stub("qs", `printf '%s|%s|%s\n' "$*" "${BEAM_TV:-}" "${BEAM_SPEAKER:-}" > "$HOME/choices"
exit 0`)
	return h
}

func wantChoices(t *testing.T, h *contract.Home, args []string, want string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		h.Beam(args...).Want(1, "", macMessage)
		if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
			t.Errorf("Quickshell was asked on a Mac: %v", err)
		}
		return
	}
	h.Beam(args...).Want(0, "", "")
	got, err := os.ReadFile(h.Path("choices"))
	if err != nil || strings.ReplaceAll(string(got), h.Path("install/app"), "APP") != want {
		t.Errorf("beam %q: qs got %q, want %q (%v)", args, got, want, err)
	}
}

func TestWindowDispatch(t *testing.T) {
	h := choicesHome(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"remote", "--window"}, "-p APP ipc call beam open remote||\n"},
		{[]string{"cast", "--window", "--toggle"}, "-p APP ipc call beam toggle cast||\n"},
		{[]string{"gui"}, "-p APP ipc call beam open cast||\n"},
		{[]string{"-s", "den speaker", "remote", "--window"}, "-p APP ipc call beam open remote||den speaker\n"},
	} {
		wantChoices(t, h, tc.args, tc.want)
	}
}

func TestWindowAfterTVPick(t *testing.T) {
	h := choicesHome(t)
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.250.250.250'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.250'\n")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-t", "den", "remote", "--window"}, "-p APP ipc call beam open remote|den|\n"},
		{[]string{"--tv=bedroom", "cast", "--window", "--toggle"}, "-p APP ipc call beam toggle cast|bedroom|\n"},
		{[]string{"bed", "remote", "--window"}, "-p APP ipc call beam open remote|bedroom|\n"},
		{[]string{"-t", "bed", "remote", "--window"}, "-p APP ipc call beam open remote|bedroom|\n"},
		{[]string{"-t", "den", "gui"}, "-p APP ipc call beam open cast|den|\n"},
	} {
		wantChoices(t, h, tc.args, tc.want)
	}
	_ = os.Remove(h.Path("choices"))
	h.Beam("attic", "remote", "--window").Want(1, "", "beam: no TV named attic (beam tvs lists them)\n")
	h.Beam("-t", "attic", "remote", "--window").Want(2, "", "beam: no TV called 'attic' (known: den, bedroom)\n")
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("unknown TV reached the app: %v", err)
	}
}

// Opening a window is a command that uses settings. It must refuse malformed
// settings before any IPC action, while the capability probe still works.
func TestWindowRejectsInvalidSettingsBeforeDispatch(t *testing.T) {
	h := choicesHome(t)
	h.ConfigTOML("[cast\n")
	want := "beam: " + h.Path("config/beam/config.toml") + ":1: invalid TOML settings\n"
	for _, args := range [][]string{{"gui"}, {"remote", "--window"}, {"cast", "--window", "--toggle"}} {
		h.Beam(args...).Want(2, "", want)
	}
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("invalid settings reached the app: %v", err)
	}
	if runtime.GOOS == "darwin" {
		h.Beam("remote", "--window", "--check").Want(1, "", macMessage)
	} else {
		h.Beam("remote", "--window", "--check").Want(0, "the remote window opens with "+h.Path("bin/qs")+"\n", "")
	}
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("capability check reached the app: %v", err)
	}
}

// With only the former settings file, a window waits for the conversion (exit 78),
// as every other command does, before the app is asked for anything.
func TestWindowWaitsForSettingsMigration(t *testing.T) {
	h := choicesHome(t)
	h.File("config/beam/config", "BEAM_TV=den\nBEAM_TV_den=\"lg 127.250.250.250\"\n", 0o600)
	want := "beam: the old settings format is no longer read; run: beam settings migrate (or: beam settings migrate --print)\n"
	for _, args := range [][]string{{"gui"}, {"remote", "--window"}, {"cast", "--window", "--toggle"}, {"-t", "den", "remote", "--window"}, {"den", "remote", "--window"}} {
		h.Beam(args...).Want(78, "", want)
	}
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("a window opened before the settings were converted: %v", err)
	}
}
func TestWindowUsage(t *testing.T) {
	h := choicesHome(t)
	h.Beam("remote", "--window", "--big").Want(2, "", "usage: beam remote --window [--toggle | --check]\n")
	h.Beam("cast", "--window", "--toggle", "--check").Want(2, "", "usage: beam cast --window [--toggle | --check]\n")
	h.Beam("gui", "ignored", "extra argument").Want(1, "", "beam: usage: beam gui   (the caster window, as beam cast --window)\n")
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("bad options reached the app: %v", err)
	}
}

func TestWindowHelp(t *testing.T) {
	h := contract.New(t)
	res := h.Beam("help", "all")
	if res.Code != 0 || !strings.Contains(res.Out, "--window --check") {
		t.Fatalf("window capability missing from help: exit %d", res.Code)
	}
	panel, err := os.ReadFile(contract.Repo(".config", "omarchy", "plugins", "eyad.beam", "Panel.qml"))
	if err != nil || !strings.Contains(string(panel), "--window --check") {
		t.Fatalf("panel does not probe the window capability: %v", err)
	}
}

func TestWindowFindsPackagedApp(t *testing.T) {
	linuxOnly(t)
	h := choicesHome(t).Without("BEAM_APP_DIR")
	prefix := h.Path("install/usr")
	bin := filepath.Join(prefix, "lib/beam-tv/bin")
	app := filepath.Join(prefix, "share/beam-tv/apps/linux")
	for _, dir := range []string{bin, app} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(h.Path("install/bin/beam"), filepath.Join(bin, "beam")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "shell.qml"), []byte("// stand-in\n"), 0644); err != nil {
		t.Fatal(err)
	}
	h.Run("../install/usr/lib/beam-tv/bin/beam", "remote", "--window").Want(0, "", "")
	got, err := os.ReadFile(h.Path("choices"))
	if err != nil || string(got) != "-p "+app+" ipc call beam open remote||\n" {
		t.Errorf("packaged app: %q (%v)", got, err)
	}
}

func TestWindowFindsCheckoutApp(t *testing.T) {
	linuxOnly(t)
	h := choicesHome(t).Without("BEAM_APP_DIR")
	alias := contract.Repo("apps", "linux", "open-window")
	target, err := os.Readlink(alias)
	if err != nil || target != "../../.local/bin/beam" {
		t.Fatalf("checkout app lacks its native Beam alias: %q (%v)", target, err)
	}
	app := h.Path("apps/linux") // relative to the scratch executable in install/bin
	if err := os.MkdirAll(app, 0700); err != nil {
		t.Fatal(err)
	}
	h.File("apps/linux/shell.qml", "// stand-in\n", 0644)
	h.Beam("remote", "--window").Want(0, "", "")
	got, err := os.ReadFile(h.Path("choices"))
	if err != nil || string(got) != "-p "+app+" ipc call beam open remote||\n" {
		t.Errorf("checkout app: %q (%v)", got, err)
	}
}

func TestWindowMissingApp(t *testing.T) {
	h := contract.New(t)
	for _, args := range [][]string{{"remote", "--window"}, {"remote", "--window", "--check"}} {
		if runtime.GOOS == "darwin" {
			h.Beam(args...).Want(1, "", macMessage)
		} else {
			h.Beam(args...).Want(5, "", "beam: the remote app isn't installed (share/beam-tv/apps/linux); update or reinstall Beam\n")
		}
	}
}

func TestReviewWindowAvailabilityDoesNotDependOnTVSelection(t *testing.T) {
	h := choicesHome(t)
	// The capability probe must remain available for a first-run setup screen,
	// even if a previously selected TV has been forgotten.
	if runtime.GOOS == "darwin" {
		h.Beam("-t", "attic", "remote", "--window", "--check").Want(1, "", macMessage)
	} else {
		h.Beam("-t", "attic", "remote", "--window", "--check").Want(0, "the remote window opens with "+h.Path("bin/qs")+"\n", "")
	}
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("capability check reached the app: %v", err)
	}
}
