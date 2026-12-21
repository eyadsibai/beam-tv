package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// A change is what one command does to the settings: the lines it sets and drops in the
// config and the learned file. It validates a snapshot of both plain settings files under
// the settings lock, works out the changes and moves the checked files into place.
type change struct {
	files   []*changed
	sources map[string]*changed // logical paths, kept to detect a replaced symlink
	done    []*changed          // files commit moved into place, for rollback
}

// changed is a settings file in a change.
type changed struct {
	path     string // where it is, links followed
	old      string
	mode     fs.FileMode
	there    bool
	lines    []line
	dirty    bool
	toml     bool
	tomlText string
	editErr  error
}

// Unsafe is why a settings file isn't changed: the change could break it, or lose what it says.
// Setting is the one Why names, "" for none: it has a TV's or a speaker's name in it.
type Unsafe struct{ Path, Why, Setting string }

func (e Unsafe) Error() string { return e.Path + " isn't changed: " + e.Why }

// ForLog is Why for the log, which your names aren't in.
func (e Unsafe) ForLog() string {
	if e.Setting == "" {
		return e.Why
	}
	return strings.ReplaceAll(e.Why, e.Setting, "a setting")
}

// beginChange captures and validates both source files, even when a command changes only
// one. The caller holds the settings lock.
func beginChange() (*change, error) {
	if err := requireTOML(); err != nil {
		return nil, err
	}
	c := &change{sources: map[string]*changed{}}
	for _, path := range []string{LearnedFile(), ConfigFile()} {
		if _, err := c.file(path); err != nil {
			return nil, err
		}
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	for _, file := range c.files {
		// A read-only config can resolve into a large external store. Beam
		// never writes there, so do not enumerate it to find our temp files.
		if file != c.sources[LearnedFile()] && !ConfigWritable() {
			continue
		}
		if err := clearInterruptedWrites(file.path); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// file is the settings file at path as this change has it so far.
func (c *change) file(path string) (*changed, error) {
	if f := c.sources[path]; f != nil {
		return f, nil
	}
	real := resolve(path)
	for _, f := range c.files {
		if f.path == real {
			c.sources[path] = f
			return f, nil
		}
	}
	text, mode, there, err := readFileText(real)
	if err != nil {
		var notText NotUTF8
		if errors.As(err, &notText) {
			return nil, err
		}
		return nil, Unreadable{path, err}
	}
	f := &changed{path: real, old: text, mode: mode, there: there, lines: textLines(text), toml: path == ConfigFile(), tomlText: text}
	if f.toml && !f.there {
		f.mode = 0o600
	}
	c.files = append(c.files, f)
	c.sources[path] = f
	return f, nil
}

// validate uses the same strict parser and learned/config order as ReadDispatchSettings.
// It checks the original snapshot on entry and the proposed contents before any write.
func (c *change) validate() error {
	values := map[string]string{}
	for _, path := range []string{LearnedFile(), ConfigFile()} {
		f := c.sources[path]
		if f.editErr != nil {
			return f.editErr
		}
		text := f.text()
		if !utf8.ValidString(text) {
			return NotUTF8{path, []byte(text)}
		}
		if f.toml {
			if _, err := parseTOML(path, text); err != nil {
				return err
			}
			continue
		}
		if i, why := firstNotPlain(text, values); why != "" {
			return NotPlain{path, i + 1, why}
		}
	}
	return nil
}

// settings are the settings with this change made.
func (c *change) settings() (*Dict, error) {
	var d [2]*Dict
	for i, path := range []string{LearnedFile(), ConfigFile()} {
		f, err := c.file(path)
		if err != nil {
			return nil, err
		}
		d[i], err = f.dict()
		if err != nil {
			return nil, err
		}
	}
	return merged(d[0], d[1]), nil
}

// target is the file a setting is saved in: the config, or the learned file when it's read-only.
func target() string {
	if ConfigWritable() {
		return ConfigFile()
	}
	return LearnedFile()
}

// save sets KEY=value in the target, unless it is already there.
func (c *change) save(key, value string) error {
	f, err := c.file(target())
	if err != nil {
		return err
	}
	d, err := f.dict()
	if err != nil {
		return err
	}
	if v, ok := d.Get(key); !ok || v != value {
		f.set(key, value)
	}
	return nil
}

// line is one settings file line, without its line ending.
type line struct{ text string }

// textLines are a settings file's lines, whatever its line ends: split as they're read
// (linesAsRead), so that a change sees the lines the check for plain ones saw.
func textLines(text string) []line {
	all := linesAsRead(text)
	if all[len(all)-1] == "" { // the last line's end
		all = all[:len(all)-1]
	}
	var lines []line
	for _, l := range all {
		lines = append(lines, line{l})
	}
	return lines
}

// find is the first line re matches, -1 for none.
func (f *changed) find(re *regexp.Regexp) int {
	return slices.IndexFunc(f.lines, func(l line) bool { return re.MatchString(l.text) })
}

// set sets KEY=value, as tvcommon._write_setting: every real assignment of KEY changed (the
// first replaced, the rest dropped), or a commented-out example uncommented in place, or a
// new line at the end.
func (f *changed) set(key, value string) {
	if f.toml {
		f.edit(key, value, false)
		return
	}
	at := f.find(assigns("", key))
	if at < 0 {
		at = f.find(assigns(`#`+space+`*`, key))
	}
	if at < 0 {
		at = len(f.lines)
		f.lines = append(f.lines, line{})
	}
	f.lines[at].text = key + "=" + py.ShellQuote(value)
	f.keep(key, at)
	f.dirty = true
}

// unset drops every assignment of key, as tvcommon._write_setting does for None.
func (f *changed) unset(key string) {
	if f.toml {
		f.edit(key, "", true)
		return
	}
	f.keep(key, -1)
	f.dirty = true
}

// keep drops the lines that set key, but for the one at.
func (f *changed) keep(key string, at int) {
	real := assigns("", key)
	var kept []line
	for i, l := range f.lines {
		if i == at || !real.MatchString(l.text) {
			kept = append(kept, l)
		}
	}
	f.lines = kept
}

// text is the file with the change made.
func (f *changed) dict() (*Dict, error) {
	if f.editErr != nil {
		return nil, f.editErr
	}
	if f.toml {
		return parseTOML(f.path, f.tomlText)
	}
	return ParseSettings(f.text()), nil
}

func (f *changed) edit(key, value string, remove bool) {
	if f.editErr != nil {
		return
	}
	if !utf8.ValidString(value) {
		f.editErr = NotUTF8{f.path, []byte(value)}
		return
	}
	text, err := editTOMLSetting(f.tomlText, key, value, remove)
	if err == nil {
		_, err = parseTOML(f.path, text)
	}
	if err != nil {
		label := key
		if spec, ok := specFor(key); ok {
			label = spec.field
			if spec.table != "" {
				label = spec.table + "." + spec.field
			}
		}
		f.editErr = Unsafe{Path: f.path, Why: "cannot safely edit " + label, Setting: label}
		return
	}
	f.tomlText = text
	f.dirty = text != f.old
}

func (f *changed) text() string {
	if f.toml {
		return f.tomlText
	}
	if !f.dirty {
		return f.old
	}
	var b strings.Builder
	for _, l := range f.lines {
		b.WriteString(l.text + "\n")
	}
	if b.Len() == 0 {
		return "\n" // as tvcommon leaves it
	}
	return b.String()
}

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
	for _, path := range []string{LearnedFile(), ConfigFile()} {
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

// changeSettings makes the change do works out, under the settings lock.
func changeSettings(do func(*change) error) error {
	unlock, err := lockSettings()
	if err != nil {
		return err
	}
	defer unlock()
	return changeHeld(do)
}

// changeHeld is changeSettings for a caller that holds the settings lock.
func changeHeld(do func(*change) error) error {
	c, err := beginChange()
	if err != nil {
		return err
	}
	if err := do(c); err != nil {
		return err
	}
	return c.commit()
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

// readText is a settings file's text and mode: none, and a new file's mode, when it isn't
// there. One that can't be read, or isn't text, is an error: it's never written over.
func readText(path string) (string, fs.FileMode, error) {
	text, mode, _, err := readFileText(path)
	return text, mode, err
}

func readFileText(path string) (string, fs.FileMode, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0o644, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if start, _, _ := utf8Error(data); start < len(data) {
		return "", 0, true, NotUTF8{path, data}
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", 0, true, err
	}
	return string(data), st.Mode().Perm(), true, nil
}
