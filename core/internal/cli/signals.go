package cli

import (
	"context"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// receivedSignal lets tests observe the moment signalled takes a signal, before its
// choice of catcher. In a normal run it does nothing.
var receivedSignal = func() {}

// signalled runs do, a TV command, so that a Ctrl-C, a SIGTERM or a SIGHUP that it doesn't catch
// itself still leaves its line in the log, as the bash beam's last act (tvcommon.py's supervise)
// wrote it: exit 130, 143 or 129, "stopped by a signal". beam then ends by the signal at once,
// as the tool supervise ran did, so what the command was waiting to do (its turn to mute, say)
// isn't done. A command that catches the signal itself (untilSignal: pipe, remote, pair, ...)
// does as it says, and a moment a driver holds signals back for (device.HoldSignals: Android
// TV's Info key, held down) is waited for. One ignored since beam started (nohup, a script's
// `beam ... &`) stays ignored.
func (c *command) signalled(ctx context.Context, do func(context.Context) int) int {
	ch := make(chan os.Signal, 1)
	notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(ch)
	done := make(chan int, 1)
	go func() { done <- do(ctx) }()
	select {
	case code := <-done:
		// A subprocess can end on the terminal's signal before our signal reader
		// receives it. Stop waits for delivery, so a caught signal still counts.
		signal.Stop(ch)
		if c.endBy == 0 {
			select {
			case sig := <-ch:
				return c.stoppedBy(sig.(syscall.Signal))
			default:
			}
		}
		return code
	case sig := <-ch:
		receivedSignal()
		catchers.Lock()
		theirs := handTo(sig) // the command's own to say, the next signals too
		catchers.Unlock()
		if theirs {
			signal.Stop(ch)
			return <-done
		}
		for device.SignalsHeld() {
			time.Sleep(20 * time.Millisecond)
		}
		return c.stoppedBy(sig.(syscall.Signal))
	}
}

// stoppably runs do until it ends, or a signal ends it and then beam. Whoever read beam's
// stdout or stderr having gone counts as a SIGPIPE.
//
// A SIGPIPE itself says nothing: caught, it comes for a write to any pipe, a cec-client that
// has ended included. So it's only kept from killing beam, and the failed write to stdout or
// stderr (readerGone) is what counts.
func (b *beam) stoppably(ctx context.Context, do func(context.Context) int) int {
	return b.stoppablyThen(ctx, func(reset func()) { reset() }, do)
}

// stoppablyThen is stoppably, with what untilSignalThen does at the first signal.
func (b *beam) stoppablyThen(ctx context.Context, first func(reset func()), do func(context.Context) int) int {
	ctx, catching := untilSignalThen(ctx, first, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	pipes := make(chan os.Signal, 1) // never read
	signal.Notify(pipes, syscall.SIGPIPE)
	defer signal.Stop(pipes)
	stdout, stderr := b.stdout, b.stderr
	b.stdout, b.stderr = readerGone{stdout, catching.gone}, readerGone{stderr, catching.gone}
	defer func() { b.stdout, b.stderr = stdout, stderr }()
	code := do(ctx)
	catching.last()
	if ctx.Err() != nil {
		return b.stopped(ctx)
	}
	return code
}

// untilAnySignal is ctx, done at the first signal that asks beam to end. Unlike untilSignal,
// those after it do nothing: what's being put back must be put back, and each step of that has
// a limit on how long it takes. Nor does a write whose reader went away end beam then (SIGPIPE).
// again is called for each of those, to say what beam is still at. caught is the first signal,
// 0 while there's been none.
func untilAnySignal(ctx context.Context, again func()) (_ context.Context, caught func() syscall.Signal) {
	ctx, cancel := context.WithCancel(ctx)
	var first atomic.Int32
	ch := make(chan os.Signal, 8)
	notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	go func() {
		for s := range ch {
			if n, ok := s.(syscall.Signal); ok && first.CompareAndSwap(0, int32(n)) {
				cancel()
			} else {
				again()
			}
		}
	}()
	return ctx, func() syscall.Signal { return syscall.Signal(first.Load()) }
}
