package installer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

type capabilityUpdate struct {
	path, temporary, old string
	hadOld               bool
}

// publishCapability prepares a hardlink to the successful build and replaces
// the generated installer capability before publishing the main executable.
// Keep the previous capability until the binary rename succeeds, so a failed
// update leaves both working artifacts available for no-Go uninstallation.
func (s *session) publishCapability(binary string) (update *capabilityUpdate, err error) {
	info, err := os.Lstat(binary)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("%s is not a built executable", binary)
	}
	dir := s.source(capabilityDir)
	info, err = os.Lstat(dir)
	if os.IsNotExist(err) {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("installer capability folder %s is not a directory", dir)
	}
	temporary, err := os.MkdirTemp(dir, ".publish-")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			err = errors.Join(err, os.RemoveAll(temporary))
		}
	}()
	newLink := filepath.Join(temporary, "new")
	if err := os.Link(binary, newLink); err != nil {
		return nil, err
	}
	u := &capabilityUpdate{path: s.source(CapabilityRel), temporary: temporary, old: filepath.Join(temporary, "old")}
	info, err = os.Lstat(u.path)
	if err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("installer capability %s is a directory", u.path)
		}
		// Rename the entry itself, never follow a stale or foreign symlink.
		if err := os.Rename(u.path, u.old); err != nil {
			return nil, err
		}
		u.hadOld = true
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Rename(newLink, u.path); err != nil {
		if u.hadOld {
			if restoreErr := os.Rename(u.old, u.path); restoreErr != nil {
				keep = true
				return nil, errors.Join(err, fmt.Errorf("previous installer kept at %s: %w", u.old, restoreErr))
			}
		}
		return nil, err
	}
	keep = true
	return u, nil
}

func (u *capabilityUpdate) finish(binaryPublished bool) error {
	if !binaryPublished {
		if err := os.Remove(u.path); err != nil {
			return fmt.Errorf("couldn't remove the uninstalled capability; previous installer saved in %s: %w", u.temporary, err)
		}
		if u.hadOld {
			if err := os.Rename(u.old, u.path); err != nil {
				return fmt.Errorf("previous installer kept at %s: %w", u.old, err)
			}
		}
	}
	return os.RemoveAll(u.temporary)
}
