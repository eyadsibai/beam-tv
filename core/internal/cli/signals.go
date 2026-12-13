package cli

import (
	"context"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"
)

// notify is signal.Notify for those of sigs that aren't ignored: one ignored since beam
// started (nohup's SIGHUP, the SIGINT of a script's background command) stays ignored, for
// beam and what it runs, where Notify would have turned it on again.
func notify(ch chan<- os.Signal, sigs ...os.Signal) {
	for _, sig := range sigs {
		if !signal.Ignored(sig) {
			signal.Notify(ch, sig)
		}
	}
}

// stoppedBy says beam is to end by sig, once its log line is written (Main): the exit code
// that line has.
func (b *beam) stoppedBy(sig syscall.Signal) int {
	b.endBy, b.logErr = sig, "stopped by a signal"
	return 128 + int(sig)
}

// endBySignal ends this process by sig, as if it had never caught it: whoever runs it sees
// that, which an exit code of 130 doesn't say.
func endBySignal(sig syscall.Signal) {
	signal.Reset(sig)
	syscall.Kill(os.Getpid(), sig)
	time.Sleep(time.Second)
}

// untilAnySignal is ctx, done at the first signal that asks beam to end. Unlike untilStopped,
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
