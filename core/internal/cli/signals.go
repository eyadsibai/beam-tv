package cli

import (
	"context"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
)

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
