package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/installer"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// checkoutInstaller intercepts only Beam's private installer before normal
// CLI dispatch. Its protocol probe cannot migrate settings, run scenes or
// log a command, and the other linked tool names keep their own arguments.
func checkoutInstaller(name string, args []string) (handled bool, code int) {
	if !naming.IsCommand(name) || !installer.Private(args) {
		return false, 0
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(interrupts)
	code = installerWithInterrupts(interrupts, func(ctx context.Context) int {
		executable, _ := os.Executable()
		_, code := installer.Dispatch(ctx, args, os.Environ(), executable, os.Stdin, os.Stdout, os.Stderr)
		return code
	})
	return true, code
}

// installerWithInterrupts lets the active install clean up its private build
// and child group after the first signal, then returns the shell exit status.
// Do not let a later signal interrupt that cleanup once it has started.
func installerWithInterrupts(interrupts <-chan os.Signal, run func(context.Context) int) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	observed := make(chan syscall.Signal, 1)
	go func() {
		defer close(observed)
		var received os.Signal
		select {
		case received = <-interrupts:
		case <-finished:
			// A signal already queued when dispatch finishes still wins.
			select {
			case received = <-interrupts:
			default:
				return
			}
		}
		if sig, ok := received.(syscall.Signal); ok {
			observed <- sig
			cancel()
		}
	}()
	code := run(ctx)
	close(finished)
	if sig, ok := <-observed; ok {
		return 128 + int(sig)
	}
	return code
}
