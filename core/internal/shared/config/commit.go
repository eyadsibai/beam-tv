package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Writing the settings files: a change is moved into place whole, and can be taken back.

// commit checks every file that changes and moves them into place.
func (c *change) commit() error {
	if err := c.validate(); err != nil {
		return err
	}
	var temps []string
	defer func() {
		for _, t := range temps {
			os.Remove(t) // none is left once it's moved
		}
	}()
	var todo []*changed
	for _, f := range c.files {
		if !f.dirty || f.text() == f.old {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(f.path), 0o777); err != nil {
			return err
		}
		tmp, err := beside(f.path, f.text(), f.mode)
		if err != nil {
			return err
		}
		todo, temps = append(todo, f), append(temps, tmp)
	}
	// An editor does not take Beam's lock. Both sources matter to the result, including
	// the source that is left alone and a symbolic link that has been retargeted.
	for _, path := range settingsFiles() {
		f := c.sources[path]
		now, mode, there, err := readFileText(path)
		if err != nil || now != f.old || there && mode != f.mode || there != f.there || resolve(path) != f.path {
			return Unsafe{Path: path, Why: "something else changed it meanwhile; try again"}
		}
	}
	// The config first: when it can't be moved into place, nothing has changed; when the learned
	// file then can't, what's still in it is there for the same command to take out again
	if i := slices.IndexFunc(todo, func(f *changed) bool { return f == c.sources[ConfigFile()] }); i > 0 {
		todo[0], todo[i], temps[0], temps[i] = todo[i], todo[0], temps[i], temps[0]
	}
	for i, f := range todo {
		if err := rename(temps[i], f.path); err != nil {
			if i > 0 {
				return fmt.Errorf("%s is changed, but %s isn't; do it again to finish it: %w", todo[0].path, f.path, err)
			}
			return err
		}
		c.done = append(c.done, f)
	}
	return nil
}

// rollback puts the files commit moved into place back as they were, unless something else
// changed a file since commit (in which case that edit is kept and reported).
func (c *change) rollback() error {
	var errs []error
	for i := len(c.done) - 1; i >= 0; i-- {
		f := c.done[i]
		now, err := os.ReadFile(f.path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && !f.there {
				continue // already gone
			}
			errs = append(errs, err)
			continue
		}
		if string(now) != f.text() {
			errs = append(errs, fmt.Errorf("%s changed meanwhile", f.path))
			continue
		}
		if !f.there {
			err = os.Remove(f.path)
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		} else {
			err = put(f.path, f.old, f.mode)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return rollbackErr(errs)
}

// rollbackErr joins rollback errors on one line so beam.log's LastLine keeps the full message.
type rollbackErr []error

func (e rollbackErr) Error() string {
	parts := make([]string, len(e))
	for i, err := range e {
		parts[i] = err.Error()
	}
	return strings.Join(parts, "; ")
}

func (e rollbackErr) Unwrap() []error { return e }

// rename is os.Rename, but in the tests of one that fails.
var rename = os.Rename

// beside writes text to a new file next to path: its name. Moved to path, a reader never sees
// half a file.
func beside(path, text string, mode fs.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if st, serr := os.Stat(path); serr == nil { // its group, when it's one of yours: before the mode, which it drops bits of
		if was, ok := st.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(f.Name(), -1, int(was.Gid))
		}
	}
	if err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// put writes text to path, all of it or none.
func put(path, text string, mode fs.FileMode) error {
	tmp, err := beside(path, text, mode)
	if err != nil {
		return err
	}
	if err := rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// clearInterruptedWrites runs under the same settings lock as beside and commit.
// Only owned regular files with the random decimal suffix used by CreateTemp
// belong to this recovery. Preserve unrelated backups, directories and links.
func clearInterruptedWrites(path string) error {
	dir, prefix := filepath.Dir(path), "."+filepath.Base(path)+"."
	if !writable(dir) {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		suffix, matches := strings.CutPrefix(entry.Name(), prefix)
		if !matches || suffix == "" || strings.Trim(suffix, "0123456789") != "" {
			continue
		}
		if _, err := strconv.ParseUint(suffix, 10, 32); err != nil {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !info.Mode().IsRegular() || !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
