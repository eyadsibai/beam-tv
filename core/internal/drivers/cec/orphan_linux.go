package cec

import "syscall"

// orphanSignal makes the kernel send cec-client SIGINT should beam die without stopping
// it (SIGKILL, a crash), so it never keeps the adapter after us: a backstop to close,
// which stops it on every way out beam sees (Ctrl-C, SIGTERM, an error). Linux sends it
// when the thread that started the child ends, not the process; Go's threads end only
// when a goroutine locked to one (LockOSThread) returns, which nothing here does.
func orphanSignal(a *syscall.SysProcAttr) *syscall.SysProcAttr {
	a.Pdeathsig = syscall.SIGINT
	return a
}
