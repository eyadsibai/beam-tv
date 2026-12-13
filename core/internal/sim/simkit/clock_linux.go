package simkit

import (
	"syscall"
	"unsafe"
)

// Monotonic is the machine's clock, in seconds, as Python's time.monotonic() reads it: a test
// may compare one simulator's times with another's, or with its own.
func Monotonic() float64 {
	var ts syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 1 /* CLOCK_MONOTONIC */, uintptr(unsafe.Pointer(&ts)), 0)
	return float64(ts.Nano()) / 1e9
}
