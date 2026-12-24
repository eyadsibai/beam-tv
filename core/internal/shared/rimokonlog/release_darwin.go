package rimokonlog

import "syscall"

// osRelease is the kernel's release, as uname -r.
func osRelease() string {
	r, err := syscall.Sysctl("kern.osrelease")
	if err != nil {
		return "?"
	}
	return r
}
