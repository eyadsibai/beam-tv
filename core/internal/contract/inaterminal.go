//go:build linux || darwin

package contract

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
)

// leaderName is this test binary as what a script typed in a terminal runs under
// (Home.ScriptInTerminal): the leader of a session whose controlling terminal is its stdin.
const leaderName = "beam-contract-in-a-terminal"

// leftChanged is what the leader says before "ended" when what it ran left the terminal's
// settings other than they were (Terminal.WantEnd).
const leftChanged = "the terminal was left changed"

// lead runs args with the terminal on stdin as theirs, where a Ctrl-C typed reaches them all
// but this, and then says how they ended: "ended <exit code>", or "ended -<signal>". It stays
// until that's been read: on macOS the terminal goes when its session's leader does, with
// what's still unread.
func lead(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, leaderName+": nothing to run")
		return 2
	}
	// Caught, not ignored: what it runs would ignore it too
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT)
	before, beforeErr := term.Get(os.Stdin.Fd())
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	// Said here, as the terminal is the session's: on macOS it goes with this process
	if now, nowErr := term.Get(os.Stdin.Fd()); beforeErr != nil || nowErr != nil || unpended(*now) != unpended(*before) {
		fmt.Println(leftChanged)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		fmt.Fprintln(os.Stderr, leaderName+":", err)
		return 2
	}
	code := cmd.ProcessState.ExitCode()
	if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
		code = -int(ws.Signal())
	}
	fmt.Printf("ended %d\n", code)
	drain(os.Stdout)
	return 0
}
