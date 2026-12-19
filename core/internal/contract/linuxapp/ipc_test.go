//go:build linux || darwin

package linuxapp

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func appHome(t *testing.T) *contract.Home {
	t.Helper()
	h := contract.New(t)
	if err := os.MkdirAll(h.Path("install/app"), 0700); err != nil {
		t.Fatal(err)
	}
	h.File("install/app/shell.qml", "// The IPC stand-in implements this app.\n", 0644)
	h.ForbidTools("omarchy-shell", "cast")
	return h.With("BEAM_APP_DIR=" + h.Path("install/app"))
}

func fakeQS(h *contract.Home, running, answers bool) {
	if running {
		h.File("qs-up", "", 0600)
	}
	reply := "exit 0"
	if !answers {
		reply = "exit 1"
	}
	h.Stub("qs", `case "$*" in
  *" ipc show") [ -e "$HOME/qs-up" ]; exit $? ;;
  *" ipc call beam state")
    printf '%s\n' "$*" >> "$HOME/qs-state-calls"
    if [ -e "$HOME/qs-up" ]; then
      if [ -e "$HOME/qs-wrong-window" ] && [ ! -e "$HOME/qs-first-state" ]; then
        : > "$HOME/qs-first-state"
        printf '%s\n' '{"windows":["cast"]}'
      else
        printf '%s\n' '{"windows":["remote","cast"]}'
      fi
      exit 0
    fi
    exit 255 ;;
  *" ipc call "*)
    printf '%s|%s\n' "${BEAM_WINDOW:-}" "$*" >> "$HOME/qs-calls"
    [ -e "$HOME/qs-up" ] || exit 255
    `+reply+` ;;
esac
printf '%s|%s\n' "${BEAM_WINDOW:-}" "$*" >> "$HOME/qs-calls"
: > "$HOME/qs-up"
exit 0`)
}

func callLog(t *testing.T, h *contract.Home) string {
	t.Helper()
	calls, err := os.ReadFile(h.Path("qs-calls"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(calls), h.Path("install/app"), "APP")
}

func linuxOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the Quickshell app runs on Linux")
	}
}

func TestNativeWindowExisting(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	fakeQS(h, true, true)
	h.Beam("cast", "--window").Want(0, "", "")
	h.Beam("remote", "--window", "--toggle").Want(0, "", "")
	if got := callLog(t, h); got != "|-p APP ipc call beam open cast\n|-p APP ipc call beam toggle remote\n" {
		t.Errorf("qs calls %q", got)
	}
}

func TestNativeWindowStartsAndWaitsForRequestedWindow(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	fakeQS(h, false, true)
	h.File("qs-wrong-window", "", 0600)
	h.Beam("remote", "--window", "--toggle").Want(0, "", "")
	if got := callLog(t, h); got != "|-p APP ipc call beam toggle remote\n|-p APP ipc call beam open remote\nremote|--no-duplicate --daemonize -p APP\n|-p APP ipc call beam open remote\n" {
		t.Errorf("qs calls %q", got)
	}
	states, err := os.ReadFile(h.Path("qs-state-calls"))
	if err != nil || strings.Count(string(states), "ipc call beam state") != 2 {
		t.Fatalf("success before the requested window appeared: %q (%v)", states, err)
	}
}

func TestNativeWindowWithoutWritableLock(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	fakeQS(h, false, true)
	h.File("blocked", "", 0600)
	h.With("XDG_RUNTIME_DIR="+h.Path("blocked/run")).Beam("remote", "--window").Want(0, "", "")
	if got := callLog(t, h); got != "|-p APP ipc call beam open remote\nremote|--no-duplicate --daemonize -p APP\n" {
		t.Errorf("qs calls %q", got)
	}
}

func TestNativeWindowRefusesUnresponsiveCopy(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	fakeQS(h, true, false)
	h.Beam("cast", "--window").Want(1, "", "beam: the remote app is running but not answering; see: qs log -p "+h.Path("install/app")+"\n")
	if got := callLog(t, h); got != "|-p APP ipc call beam open cast\n" {
		t.Errorf("qs calls %q", got)
	}
}

func TestNativeWindowCheckDoesNotAskQuickshell(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	fakeQS(h, false, true)
	h.Beam("remote", "--window", "--check").Want(0, "the remote window opens with "+h.Path("bin/qs")+"\n", "")
	if got := callLog(t, h); got != "" {
		t.Errorf("--check ran qs: %q", got)
	}
}

func TestNativeWindowMissingQuickshell(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	for _, tc := range []struct {
		window string
		args   []string
	}{
		{"remote", []string{"remote", "--window"}},
		{"cast", []string{"cast", "--window", "--check"}},
	} {
		h.Beam(tc.args...).Want(4, "", "beam: the "+tc.window+" window needs Quickshell (the qs command); install it from your distribution (Arch: pacman -S quickshell)\n")
	}
}

func TestNativeWindowAlias(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	fakeQS(h, true, true)
	if err := os.Symlink("../bin/beam", h.Path("install/app/open-window")); err != nil {
		t.Fatal(err)
	}
	h.Run("../install/app/open-window", "cast").Want(0, "", "")
	h.Run("beam-core", "open-window", "remote").Want(0, "", "")
	for _, args := range [][]string{{"tv"}, {"remote", "--toggle", "--check"}, {"remote", "--big"}} {
		h.Run("../install/app/open-window", args...).Want(2, "", "usage: open-window <remote|cast> [--toggle | --check]\n")
	}
	if got := callLog(t, h); got != "|-p APP ipc call beam open cast\n|-p APP ipc call beam open remote\n" {
		t.Errorf("qs calls %q", got)
	}
}

func TestReviewLocklessStartupForwardsTheRequestedWindow(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	h.File("blocked", "", 0600)
	// A competing caster wins --no-duplicate. Its IPC is available, but the remote
	// exists only if the launcher forwards an idempotent open after startup.
	h.Stub("qs", `case "$*" in
  *" ipc call beam state")
    if [ -e "$HOME/remote-open" ]; then echo '{"windows":["cast","remote"]}'; else echo '{"windows":["cast"]}'; fi ;;
  *" ipc call beam open remote")
    [ -e "$HOME/caster-up" ] || exit 255
    : > "$HOME/remote-open" ;;
  *"--daemonize"*) : > "$HOME/caster-up" ;;
  *) exit 1 ;;
esac`)
	h.With("XDG_RUNTIME_DIR="+h.Path("blocked/run")).Beam("remote", "--window").Want(0, "", "")
	if _, err := os.Stat(h.Path("remote-open")); err != nil {
		t.Fatalf("startup never forwarded the remote request: %v", err)
	}
}
