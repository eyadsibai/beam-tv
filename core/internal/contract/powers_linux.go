package contract

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// What the lab (lab_linux.go) and the tests' own network (namespace_linux.go) both do to
// set a namespace up and then give up the powers that took.

// namespacedAttr starts a process in a user, network and mount namespace of its own, as
// this user, with the powers to set them up: CAP_SYS_ADMIN for the mounts, CAP_NET_ADMIN
// for the network.
func namespacedAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		AmbientCaps: []uintptr{sysAdmin, netAdmin},
	}
}

// cover hides each of paths that exists, in this mount namespace: a directory under an
// empty tmpfs, anything else (mDNSResponder's socket, an adapter) under /dev/null.
func cover(paths []string) error {
	for _, path := range paths {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil && info.IsDir() {
			err = syscall.Mount("none", path, "tmpfs", 0, "")
		} else if err == nil {
			err = syscall.Mount("/dev/null", path, "", syscall.MS_BIND, "")
		}
		if err != nil {
			return fmt.Errorf("covering %s: %w", path, err)
		}
	}
	return nil
}

// dropPowers clears the ambient capabilities this thread was started with, so what it
// execs doesn't get them. fully also makes what runs an ordinary user's, as beam is, that
// can't become more (no_new_privs: a real sudo, run by mistake, gets nothing), and keeps no
// capability to be inherited either (an executable with file capabilities could take
// them). A thread's powers are its own: call it on the locked thread that execs.
func dropPowers(fully bool) error {
	if fully {
		if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, noNewPrivs, 1, 0, 0, 0, 0); e != 0 {
			return fmt.Errorf("no_new_privs: %w", e)
		}
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, prAmbient, clearAll, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("prctl: %w", e)
	}
	if fully {
		header := struct{ version, pid uint32 }{capabilityV3, 0}
		var none [2]struct{ effective, permitted, inheritable uint32 }
		if _, _, e := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&none[0])), 0); e != 0 {
			return fmt.Errorf("capset: %w", e)
		}
	}
	return nil
}
