//go:build !linux

package cec

import "syscall"

// orphanSignal is Linux's backstop (orphan_linux.go); HDMI-CEC is Linux only anyway.
func orphanSignal(a *syscall.SysProcAttr) *syscall.SysProcAttr { return a }
