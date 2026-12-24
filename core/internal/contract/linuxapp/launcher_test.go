//go:build linux || darwin

package linuxapp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const macMessage = "beam: on a Mac, the remote and the caster are in the Mac app (Rimokon, in the menu bar)\n"

func choicesHome(t *testing.T) *contract.Home {
	t.Helper()
	h := appHome(t)
	// A request for a named TV is written without its random id, and answered as an app
	// already on that TV answers
	h.Stub("qs", `if [ "$6" = request ]; then
  req=$7
  field() { printf '%s' "$req" | sed -n "s/.*\"$1\":\([^,}]*\).*/\1/p" | tr -d '"'; }
  printf '%s %s %s %s window=%s toggle=%s tv=%s kind=%s|%s|%s\n' "$1" "$2" "$3" "$4 $5 $6" "$(field window)" "$(field toggle)" "$(field name)" "$(field kind)" "${BEAM_TV:-}" "${BEAM_SPEAKER:-}" > "$HOME/choices"
  printf '{"id":"%s","result":"raised","tv":"%s"}\n' "$(field id)" "$(field name)"
  exit 0
fi
printf '%s|%s|%s\n' "$*" "${BEAM_TV:-}" "${BEAM_SPEAKER:-}" > "$HOME/choices"
exit 0`)
	return h
}

func wantChoices(t *testing.T, h *contract.Home, args []string, want string) {
	t.Helper()
	wantChoicesSaid(t, h, args, want, "")
}

func wantChoicesSaid(t *testing.T, h *contract.Home, args []string, want, said string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		h.Beam(args...).Want(1, "", macMessage)
		if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
			t.Errorf("Quickshell was asked on a Mac: %v", err)
		}
		return
	}
	h.Beam(args...).Want(0, said, "")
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
	// A TV named goes to a running app as a typed reference it must acknowledge; a new
	// app starts with it. With none named, a running app is only asked to open the window,
	// and a new one starts on the default.
	for _, tc := range []struct {
		args       []string
		want, said string
	}{
		{[]string{"-t", "den", "remote", "--window"}, "-p APP ipc call beam request window=remote toggle=false tv=den kind=lg|den|\n", "the remote is controlling den\n"},
		{[]string{"--tv=bedroom", "cast", "--window", "--toggle"}, "-p APP ipc call beam request window=cast toggle=true tv=bedroom kind=lg|bedroom|\n", "the caster is controlling bedroom\n"},
		{[]string{"bed", "remote", "--window"}, "-p APP ipc call beam request window=remote toggle=false tv=bedroom kind=lg|bedroom|\n", "the remote is controlling bedroom\n"},
		{[]string{"-t", "bed", "remote", "--window"}, "-p APP ipc call beam request window=remote toggle=false tv=bedroom kind=lg|bedroom|\n", "the remote is controlling bedroom\n"},
		{[]string{"-t", "den", "gui"}, "-p APP ipc call beam request window=cast toggle=false tv=den kind=lg|den|\n", "the caster is controlling den\n"},
		{[]string{"remote", "--window"}, "-p APP ipc call beam open remote|den|\n", ""},
	} {
		wantChoicesSaid(t, h, tc.args, tc.want, tc.said)
	}
	_ = os.Remove(h.Path("choices"))
	h.Beam("attic", "remote", "--window").Want(1, "", "beam: no TV named attic (rimokon tvs lists them)\n")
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
	want := "beam: the old settings format is no longer read; run: rimokon settings migrate (or: rimokon settings migrate --print)\n"
	for _, args := range [][]string{{"gui"}, {"remote", "--window"}, {"cast", "--window", "--toggle"}, {"-t", "den", "remote", "--window"}, {"den", "remote", "--window"}} {
		h.Beam(args...).Want(78, "", want)
	}
	if _, err := os.Stat(h.Path("choices")); !os.IsNotExist(err) {
		t.Errorf("a window opened before the settings were converted: %v", err)
	}
}
func TestWindowUsage(t *testing.T) {
	h := choicesHome(t)
	h.Beam("remote", "--window", "--big").Want(2, "", "usage: rimokon remote --window [--toggle | --check]\n")
	h.Beam("cast", "--window", "--toggle", "--check").Want(2, "", "usage: rimokon cast --window [--toggle | --check]\n")
	h.Beam("gui", "ignored", "extra argument").Want(1, "", "beam: usage: rimokon gui   (the caster window, as rimokon cast --window)\n")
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
	panel, err := os.ReadFile(contract.Repo(".config", "omarchy", "plugins", "eyad.rimokon", "Panel.qml"))
	if err != nil || !strings.Contains(string(panel), "--window --check") {
		t.Fatalf("panel does not probe the window capability: %v", err)
	}
}

func TestWindowFindsPackagedApp(t *testing.T) {
	linuxOnly(t)
	for _, tc := range []struct{ name, bin, app string }{
		{"AUR, Homebrew and Nix", "lib/beam-tv/bin", "share/beam-tv/apps/linux"},
		{".deb and .rpm (#773)", "bin", "share/rimokon/apps/linux"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := choicesHome(t).Without("BEAM_APP_DIR")
			prefix := h.Path("install/usr")
			bin, app := filepath.Join(prefix, tc.bin), filepath.Join(prefix, tc.app)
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
			h.Run("../install/usr/"+tc.bin+"/beam", "remote", "--window").Want(0, "", "")
			got, err := os.ReadFile(h.Path("choices"))
			if err != nil || string(got) != "-p "+app+" ipc call beam open remote||\n" {
				t.Errorf("packaged app: %q (%v)", got, err)
			}
		})
	}
}

func TestWindowFindsCheckoutApp(t *testing.T) {
	linuxOnly(t)
	h := choicesHome(t).Without("BEAM_APP_DIR")
	alias := contract.Repo("apps", "linux", "open-window")
	target, err := os.Readlink(alias)
	if err != nil || target != "../../.local/bin/beam" {
		t.Fatalf("checkout app lacks its native Rimokon alias: %q (%v)", target, err)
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
			h.Beam(args...).Want(5, "", "beam: the remote app isn't installed; update or reinstall Rimokon\n")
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

// What beam says for each answer a running app gives a request for a TV. It never says a
// TV is controlled unless the app says that very TV, for that very request.
func TestWindowRequestAnswers(t *testing.T) {
	linuxOnly(t)
	h := choicesHome(t)
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.250.250.250'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.251'\n")
	h.Stub("qs", `[ "$6" = request ] || exit 0
id=$(printf '%s' "$7" | sed -n 's/.*"id":"\([0-9a-f]*\)".*/\1/p')
case $(cat "$HOME/answer") in
  prompt) printf '{"id":"%s","result":"prompt","tv":"bedroom","from":"den"}\n' "$id" ;;
  closed) printf '{"id":"%s","result":"closed","tv":"den"}\n' "$id" ;;
  elsewhere) printf '{"id":"%s","result":"raised","tv":"den"}\n' "$id" ;;
  stale) printf '{"id":"0000","result":"raised","tv":"bedroom"}\n' ;;
  old) echo "Function not found." ;;
  hung) exit 3 ;;
esac`)
	const old = "beam: the Rimokon app that's running is older than this rimokon and can't be told which TV to use; close its windows, then run this again\n"
	for _, tc := range []struct {
		answer, window string
		code           int
		stdout, stderr string
	}{
		{"prompt", "remote", 0, "the remote asks whether to switch from den to bedroom; it stays on den until you accept\n", ""},
		{"prompt", "cast", 0, "the caster asks whether to switch from den to bedroom; it stays on den until you accept\n", ""},
		{"closed", "remote", 0, "", ""},
		{"elsewhere", "remote", 1, "", "beam: the remote didn't switch to bedroom (the app answered \"raised\" for \"den\")\n"},
		{"stale", "remote", 1, "", old},
		{"old", "remote", 1, "", old},
		{"hung", "remote", 1, "", "beam: the remote app is running but not answering; see: qs log -p " + h.Path("install/app") + "\n"},
	} {
		t.Run(tc.answer+"/"+tc.window, func(t *testing.T) {
			h.File("answer", tc.answer, 0600)
			h.Beam("-t", "bedroom", tc.window, "--window").Want(tc.code, tc.stdout, tc.stderr)
		})
	}
}

// The windows open the same by either name of the program, with either name of the variables.
func TestWindowByEitherName(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("the windows are the Mac app's there")
	}
	for _, program := range []string{"beam", "rimokon"} {
		for _, prefix := range []string{"BEAM_", "RIMOKON_"} {
			t.Run(program+" "+prefix, func(t *testing.T) {
				h := choicesHome(t)
				h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.250.250.250'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.250'\n")
				h = h.Without("BEAM_NO_DISCOVERY").With(prefix+"NO_DISCOVERY=1", prefix+"TV=bedroom", prefix+"SPEAKER=arc")
				for _, window := range []string{"remote", "cast"} {
					said := map[string]string{"remote": "the remote", "cast": "the caster"}[window] + " is controlling bedroom\n"
					h.Run(program, window, "--window").Want(0, said, "")
					want := "-p APP ipc call beam request window=" + window + " toggle=false tv=bedroom kind=lg|bedroom|arc\n"
					got, err := os.ReadFile(h.Path("choices"))
					if err != nil || strings.ReplaceAll(string(got), h.Path("install/app"), "APP") != want {
						t.Errorf("%s: qs got %q, want %q (%v)", window, got, want, err)
					}
				}
			})
		}
	}
}

// The app keeps its touchpad speed in Beam's state folder, whichever name that has: it's told.
func TestTheAppIsToldTheStateFolder(t *testing.T) {
	linuxOnly(t)
	for _, there := range []string{"beam", "rimokon"} {
		t.Run(there, func(t *testing.T) {
			h := appHome(t)
			if there != "beam" {
				if err := os.Rename(h.Path("state/beam"), h.Path("state", there)); err != nil {
					t.Fatal(err)
				}
				h.File("state/rimokon/learned", "", 0o600)
			}
			h.Stub("qs", `case "$*" in
  *" ipc call beam state") [ -e "$HOME/qs-up" ] || exit 255; printf '%s\n' '{"windows":["remote","cast"]}'; exit 0 ;;
  *" ipc call "*) [ -e "$HOME/qs-up" ] || exit 255; exit 0 ;;
esac
printf '%s' "${BEAM_APP_STATE:-}" > "$HOME/app-state"
: > "$HOME/qs-up"`)
			h.Beam("remote", "--window").Want(0, "", "")
			got, err := os.ReadFile(h.Path("app-state"))
			if err != nil || string(got) != h.Path("state", there) {
				t.Errorf("the app was told %q (%v), want %q", got, err, h.Path("state", there))
			}
		})
	}
}
