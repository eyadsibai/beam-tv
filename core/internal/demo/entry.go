//go:build linux || darwin

package demo

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

// Main owns the foreground process before the ordinary Rimokon entry point can
// read settings or write a log. Its caller must exit with the returned code.
func Main(args []string) int {
	options := foregroundOptions{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}
	if len(args) != 0 {
		return runForeground(context.Background(), args, options)
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil || !filepath.IsAbs(exe) {
		fmt.Fprintln(os.Stderr, "demo: cannot locate the installed Rimokon executable")
		return 1
	}
	options.executable = exe
	options.entry = []string{ChildArgument}
	// Use the caller's temporary directory if it fits the Unix control socket
	// on both platforms. macOS's usual long per-user TMPDIR may not fit.
	base, err := filepath.Abs(os.TempDir())
	if err != nil {
		fmt.Fprintln(os.Stderr, "demo: cannot locate a private temporary directory")
		return 1
	}
	if len(base)+len("/rimokon-demo-4294967295/runtime/cast/control.sock") >= 104 {
		base = "/tmp"
	}
	options.base = base
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return runForeground(ctx, args, options)
}
