package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// CapabilityRel is a checkout-local hardlink to the installer-capable Beam.
// It is generated beside the executable, never part of the installed inventory.
const CapabilityRel = ".local/bin/.beam-installer-v1/beam"
const capabilityDir = ".local/bin/.beam-installer-v1"

func generatedInstallerOutput(rel string) bool {
	for _, root := range []string{beamRel + ".new", capabilityDir} {
		if rel == root || strings.HasPrefix(rel, root+"/") {
			return true
		}
	}
	return false
}

func (s *session) ensureCapabilityDir() (string, error) {
	// The shell bootstrap uses these same physical checkout directories.
	// Do not let a generated capability or build lock follow a foreign link.
	for _, rel := range []string{".local", ".local/bin"} {
		path := s.source(rel)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("installer source folder %s is not a directory", path)
		}
	}
	dir := s.source(capabilityDir)
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("installer capability folder %s is not a directory", dir)
	}
	// The bootstrap and hardlink slots must be private to this user. A
	// group- or other-writable parent could let another user replace them.
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
		return "", fmt.Errorf("installer capability folder %s must be owned by this user and not writable by others", dir)
	}
	return dir, nil
}

// lockBuild serializes preparation, publication and cleanup of the checkout's
// shared beam.new and capability slots. Keep the regular lock file in the
// generated directory: unlinking a held lock could give another process a
// different inode to lock. The lock is released even on abrupt process exit.
func (s *session) lockBuild(ctx context.Context) (*os.File, error) {
	dir, err := s.ensureCapabilityDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "build.lock")
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = lock.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("installer build lock %s is not a regular file", path)
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			_ = lock.Close()
			return nil, err
		}
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			_ = lock.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = lock.Close()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func matchingCompanion(beam, companion string) bool {
	binary, err := os.Lstat(beam)
	if err != nil || !binary.Mode().IsRegular() || binary.Mode().Perm()&0o111 == 0 {
		return false
	}
	marker, err := os.Lstat(companion)
	return err == nil && marker.Mode().IsRegular() && os.SameFile(binary, marker)
}

type capabilityUpdate struct {
	path, next, beam string
}

// publishCapability prepares the next hardlink while the currently published
// executable retains its existing verified companion. The wrapper accepts
// either of these fixed slots, but only when it matches the current Beam inode.
// Thus a process death just before or after the binary rename cannot strand
// a migrated checkout without a usable no-Go installer.
func (s *session) publishCapability(binary string) (*capabilityUpdate, error) {
	info, err := os.Lstat(binary)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("%s is not a built executable", binary)
	}
	if _, err := s.ensureCapabilityDir(); err != nil {
		return nil, err
	}
	u := &capabilityUpdate{path: s.source(CapabilityRel), next: s.source(CapabilityRel + ".next"), beam: s.source(beamRel)}
	if info, err := os.Lstat(u.path); err == nil && info.IsDir() {
		return nil, fmt.Errorf("installer capability %s is a directory", u.path)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	// A previous update may have swapped Beam but died before promoting
	// the next companion. Promote that matching hardlink before replacing it.
	if matchingCompanion(u.beam, u.next) && !matchingCompanion(u.beam, u.path) {
		if err := linkCompanion(u.next, u.path); err != nil {
			return nil, err
		}
	}
	if err := linkCompanion(binary, u.next); err != nil {
		return nil, err
	}
	return u, nil
}

// Replace a slot atomically with a new hardlink, without removing the source
// slot. A concurrent uninstaller may have just selected that source path.
// Replacing an existing symlink never follows its target.
func linkCompanion(source, destination string) (err error) {
	temporary, err := os.MkdirTemp(filepath.Dir(destination), ".publish-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(temporary)) }()
	newLink := filepath.Join(temporary, "new")
	if err := os.Link(source, newLink); err != nil {
		return err
	}
	return os.Rename(newLink, destination)
}

func (u *capabilityUpdate) finish(binaryPublished bool) error {
	if !binaryPublished {
		// No binary swap took place. Restore the alternate to the earlier
		// verified current companion if one exists; otherwise discard it.
		if matchingCompanion(u.beam, u.path) {
			return linkCompanion(u.path, u.next)
		}
		return os.Remove(u.next)
	}
	// The next slot already matches the new executable. Promote a second
	// hardlink without unlinking next, preserving an invocation that has
	// selected it. Even if promotion fails, next remains usable.
	return linkCompanion(u.next, u.path)
}
