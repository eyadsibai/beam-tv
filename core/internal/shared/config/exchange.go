package config

import (
	"runtime"
	"syscall"
	"unsafe"
)

// exchange swaps what two names lead to in one step, so neither is ever missing: Linux's
// renameat2 with RENAME_EXCHANGE, and macOS's renameatx_np with RENAME_SWAP (which
// renamex_np calls). Go's syscall has neither. An error means nothing was changed: some file
// systems can't do it. A var for tests.
var exchange = func(a, b string) error {
	call, here := map[string]uintptr{"linux/amd64": 316, "linux/arm64": 276, "darwin/amd64": 488,
		"darwin/arm64": 488}[runtime.GOOS+"/"+runtime.GOARCH], -100 // AT_FDCWD
	if runtime.GOOS == "darwin" {
		here = -2
	}
	if call == 0 {
		return syscall.ENOSYS
	}
	from, err := syscall.BytePtrFromString(a)
	if err != nil {
		return err
	}
	to, err := syscall.BytePtrFromString(b)
	if err != nil {
		return err
	}
	const swap = 2 // the flag, on both
	if _, _, errno := syscall.Syscall6(call, uintptr(here), uintptr(unsafe.Pointer(from)), uintptr(here),
		uintptr(unsafe.Pointer(to)), swap, 0); errno != 0 {
		return errno
	}
	return nil
}
