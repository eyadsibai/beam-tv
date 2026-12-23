package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// pluginOwned accepts a copy marked with this checkout, or an old/dev
// directory containing only links into this checkout (including an empty
// directory). A foreign marker overrides the link-only rule.
func (s *session) pluginOwned(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	mark := filepath.Join(dir, marker)
	info, err = os.Stat(mark)
	if err == nil && info.Mode().IsRegular() {
		body, err := os.ReadFile(mark)
		return err == nil && strings.TrimRight(string(body), "\n") == s.Source
	}
	if err != nil && !missing(err) {
		return false
	}
	owned := true
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !ownsLink(s.Source, path) {
			owned = false
			return filepath.SkipAll
		}
		return nil
	})
	return err == nil && owned
}

func (s *session) markedPlugin(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, marker))
	return err == nil && info.Mode().IsRegular() && s.pluginOwned(dir)
}

func (s *session) installPlugin(ctx context.Context, rel string, files []string) error {
	dest := s.home(rel)
	if err := s.checkDestinationParent(dest); err != nil {
		return err
	}
	exists, err := present(dest)
	if err != nil {
		return err
	}
	if exists && !s.pluginOwned(dest) {
		if !s.force {
			fmt.Fprintf(s.Err, "skipped %s: it exists and isn't from this repo (use --force to replace it)\n", rel)
			s.skipped = true
			return nil
		}
		if err := s.backup(rel); err != nil {
			return err
		}
	}
	return s.copyPlugin(ctx, rel, files)
}

func (s *session) copyPlugin(ctx context.Context, rel string, files []string) (err error) {
	dest := s.home(rel)
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, filepath.Base(dest)+".new.")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(stage)) }()
	for _, path := range files {
		name, ok := strings.CutPrefix(path, rel+"/")
		if !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		file := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := copyFile(s.source(path), file); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(stage, marker), []byte(s.Source+"\n"), 0o666); err != nil {
		return err
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.replacePlugin(stage, dest)
}

// copyFile follows a file symlink like cp, preserving the source permission
// bits subject to the caller's umask. No partial file is installed: it lives
// within the staged plugin until the whole copy is ready.
func copyFile(source, destination string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular plugin file", source)
	}
	// Nonblocking open also avoids a hang if the source changes into a pipe
	// between the stat and the open. Recheck the opened file before reading.
	in, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err = in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular plugin file", source)
	}
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func (s *session) replacePlugin(stage, dest string) error {
	exists, err := present(dest)
	if err != nil {
		return err
	}
	if !exists {
		return os.Rename(stage, dest)
	}
	if !s.pluginOwned(dest) {
		return fmt.Errorf("%s changed while installing it", dest)
	}
	old, err := os.MkdirTemp(filepath.Dir(dest), filepath.Base(dest)+".old.")
	if err != nil {
		return err
	}
	oldPlugin := filepath.Join(old, "plugin")
	if err := os.Rename(dest, oldPlugin); err != nil {
		return errors.Join(err, os.RemoveAll(old))
	}
	if err := os.Rename(stage, dest); err != nil {
		// Keep the previous plugin if publishing the new directory fails. If
		// the rollback itself fails, leave the old plugin at the saved path.
		if restoreErr := os.Rename(oldPlugin, dest); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("previous plugin kept at %s: %w", oldPlugin, restoreErr))
		}
		return errors.Join(err, os.RemoveAll(old))
	}
	return os.RemoveAll(old)
}

func (s *session) removeCopies(all bool) error {
	dirs, err := s.pluginDirs()
	if err != nil {
		return err
	}
	for _, rel := range dirs {
		if !all && rel == oldPluginRel {
			continue
		}
		dest := s.home(rel)
		if !s.markedPlugin(dest) {
			continue
		}
		if !all {
			info, err := os.Stat(s.source(rel))
			if err == nil && info.IsDir() {
				continue
			}
			if err != nil && !missing(err) {
				return err
			}
		}
		if err := s.checkDestinationParent(dest); err != nil {
			return err
		}
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
		fmt.Fprintf(s.Out, "removed %s\n", rel)
	}
	return nil
}
