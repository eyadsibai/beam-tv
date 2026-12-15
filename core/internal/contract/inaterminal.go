//go:build linux || darwin

package contract

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// leaderName is this test binary as what a script typed in a terminal runs under
// (Home.ScriptInTerminal): the leader of a session whose controlling terminal is its stdin.
const leaderName = "beam-contract-in-a-terminal"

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
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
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
