package installer

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// The v0.12 stock example was copied by hand on some installations. Exact
// bytes are necessary before migrating a regular file (never a custom unit).
const legacyMPRISUnit = "[Unit]\nDescription=Show the living-room TV as a media player (MPRIS) for media keys and playerctl\n# Not needed with the Omarchy bar widget, which runs this itself.\nPartOf=graphical-session.target\nAfter=graphical-session.target\n\n[Service]\n# The keys run beam tv, beam vol and cast (and omarchy-shell, for Raise).\n# Add your folder here if one of them is elsewhere.\nEnvironment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin\nExecStart=%h/.local/bin/beam mpris\nRestart=on-failure\n# Exit 78 means the user must migrate the settings before the worker can start.\nRestartPreventExitStatus=78\nRestartSec=10\n\n[Install]\nWantedBy=graphical-session.target\n"

const (
	oldMPRISRel    = ".config/systemd/user/beam-mpris.service"
	newMPRISRel    = ".config/systemd/user/rimokon-mpris.service"
	newMPRISSource = "examples/systemd/rimokon-mpris.service"
)

func (s *session) ownedMPRISLink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	target, err := filepath.EvalSymlinks(path)
	return err == nil && target == s.source(newMPRISSource)
}

func (s *session) ownedLegacyMPRIS(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return s.ownedMPRISLink(path)
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(legacyMPRISUnit)) {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && bytes.Equal(data, []byte(legacyMPRISUnit))
}

func (s *session) managedUnitDir() (bool, error) {
	dir := filepath.Dir(s.home(oldMPRISRel))
	physical, err := filepath.EvalSymlinks(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	return physical != dir, err
}

// Preserve an enabled old-name unit as an alias of the new one. Existing
// wants/ symlinks continue to resolve, and both names denote one service.
func (s *session) migrateMPRISUnit() error {
	old, next := s.home(oldMPRISRel), s.home(newMPRISRel)
	if !s.ownedLegacyMPRIS(old) {
		return nil
	}
	managed, err := s.managedUnitDir()
	if err != nil {
		return err
	}
	if managed {
		fmt.Fprintln(s.Err, "kept the old MPRIS unit in a managed folder; update it to rimokon-mpris.service in your managed files")
		return nil
	}
	if !ownsLink(s.Source, s.home(rimokonRel)) {
		fmt.Fprintln(s.Err, "kept beam-mpris.service until the Rimokon command is installed")
		return nil
	}
	if exists, err := present(next); err != nil {
		return err
	} else if exists && !s.ownedMPRISLink(next) {
		fmt.Fprintln(s.Err, "kept beam-mpris.service: rimokon-mpris.service already exists outside this installation")
		s.skipped = true
		return nil
	} else if !exists {
		if err := s.checkDestinationParent(next); err != nil {
			return err
		}
		if err := os.Symlink(s.source(newMPRISSource), next); err != nil {
			return err
		}
	}
	if link, err := os.Readlink(old); err == nil && link == "rimokon-mpris.service" {
		return nil
	}
	if err := s.checkDestinationParent(old); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(old), ".rimokon-unit-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	alias := filepath.Join(stage, "alias")
	if err := os.Symlink("rimokon-mpris.service", alias); err != nil {
		return err
	}
	if !s.ownedLegacyMPRIS(old) {
		return fmt.Errorf("beam-mpris.service changed while migrating it")
	}
	if err := os.Rename(alias, old); err != nil {
		return err
	}
	fmt.Fprintln(s.Out, "Migrated the stock MPRIS unit to rimokon-mpris.service; run systemctl --user daemon-reload")
	return nil
}

func (s *session) removeMPRISUnit() error {
	old, next := s.home(oldMPRISRel), s.home(newMPRISRel)
	if !s.ownedMPRISLink(next) {
		return nil
	}
	managed, err := s.managedUnitDir()
	if err != nil || managed {
		return err
	}
	if err := s.checkDestinationParent(next); err != nil {
		return err
	}
	wants := filepath.Join(filepath.Dir(next), "graphical-session.target.wants")
	physical, err := filepath.EvalSymlinks(wants)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && physical == wants {
		for _, unit := range []string{filepath.Base(old), filepath.Base(next)} {
			path := filepath.Join(wants, unit)
			// Remove only enable links that still resolve to our own unit.
			if s.ownedMPRISLink(path) {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	if link, err := os.Readlink(old); err == nil && link == "rimokon-mpris.service" {
		if err := os.Remove(old); err != nil {
			return err
		}
	}
	return os.Remove(next)
}
