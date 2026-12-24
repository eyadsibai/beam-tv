package main

import (
	"context"
	"os"
	"runtime"
	"syscall"
	"testing"
)

func TestInstallerQueuedSignalWinsCompletion(t *testing.T) {
	// Keep completion and the observer runnable together. The old select
	// sometimes picked completion even though the buffered signal was ready.
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		for i := 0; i < 100; i++ {
			interrupts := make(chan os.Signal, 1)
			got := installerWithInterrupts(interrupts, func(context.Context) int {
				interrupts <- sig
				return 0
			})
			if got != 128+int(sig) {
				t.Fatalf("queued %v lost at completion, exit %d", sig, got)
			}
		}
	}
	if got := installerWithInterrupts(make(chan os.Signal, 1), func(context.Context) int { return 7 }); got != 7 {
		t.Fatalf("ordinary dispatch exit changed: %d", got)
	}
}
