package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// A change is what one command does to the settings: the lines it sets and drops in the
// config and the learned file. They're worked out on the files' text, checked (check, in
// shell.go), and only then moved into place, all of them or none. Its caller holds the
// settings lock until commit returns.
type change struct {
	files []*changed
	done  []*changed // files commit moved into place, for rollback
}

// changed is a settings file in a change.
type changed struct {
	path  string // where it is, links followed
	old   string
	mode  fs.FileMode
	there bool
	lines []line
	want  map[string]*string // the settings changed: what each is then, nil for none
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

// file is the settings file at path as this change has it so far.
func (c *change) file(path string) (*changed, error) {
	path = resolve(path)
	for _, f := range c.files {
		if f.path == path {
			return f, nil
		}
	}
	text, mode, there, err := readFileText(path)
	if err != nil {
		return nil, err // unreadable: never written over
	}
	f := &changed{path: path, old: text, mode: mode, there: there, lines: textLines(text), want: map[string]*string{}}
	c.files = append(c.files, f)
	return f, nil
}

// settings are the settings with this change made.
func (c *change) settings() (*Dict, error) {
	var d [2]*Dict
	for i, path := range []string{LearnedFile(), ConfigFile()} {
		f, err := c.file(path)
		if err != nil {
			return nil, err
		}
		d[i] = ParseSettings(f.text())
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

// save sets KEY=value in the target, unless it's already there. In a file only a shell reads,
// a line that says so may not be run: there it's bash's reading that counts.
func (c *change) save(key, value string) error {
	f, err := c.file(target())
	if err != nil {
		return err
	}
	if v, ok := ParseSettings(f.text()).Get(key); !ok || v != value || !f.plain() && !f.bashHas(key, value) {
		f.set(key, value)
	}
	return nil
}

// line is a line of a settings file in a change: its text, and which line of the file as it
// was it is, or takes the place of (-1: a new one, at the end).
type line struct {
	text string
	was  int
}

// textLines are a settings file's lines, whatever its line ends: split as they're read
// (linesAsRead), so that a change sees the lines the check for plain ones saw.
func textLines(text string) []line {
	all := linesAsRead(text)
	if all[len(all)-1] == "" { // the last line's end
		all = all[:len(all)-1]
	}
	var lines []line
	for i, l := range all {
		lines = append(lines, line{l, i})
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
	at := f.find(assigns("", key))
	if at < 0 {
		at = f.find(assigns(`#`+space+`*`, key))
	}
	if at < 0 {
		at = len(f.lines)
		f.lines = append(f.lines, line{was: -1})
	}
	f.lines[at].text = key + "=" + py.ShellQuote(value)
	f.keep(key, at)
	f.want[key] = &value
}

// unset drops every assignment of key, as tvcommon._write_setting does for None.
func (f *changed) unset(key string) {
	f.keep(key, -1)
	f.want[key] = nil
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
func (f *changed) text() string {
	if len(f.want) == 0 {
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
	var temps []string
	defer func() {
		for _, t := range temps {
			os.Remove(t) // none is left once it's moved
		}
	}()
	var todo []*changed
	for _, f := range c.files {
		if len(f.want) == 0 || f.text() == f.old && f.plain() {
			continue // nothing to do; of a shell's file that's bash's to say
		}
		if err := os.MkdirAll(filepath.Dir(f.path), 0o777); err != nil {
			return err
		}
		if err := c.usedBelow(f); err != nil {
			return err
		}
		tmp, err := beside(f.path, f.text(), f.mode)
		if err != nil {
			return err
		}
		todo, temps = append(todo, f), append(temps, tmp)
	}
	for i := range todo {
		err := todo[i].check(temps[i])
		if err == nil && i == len(todo)-1 {
			err = c.usedUnseen(todo, temps)
		}
		if err != nil {
			if sig := interrupted(0); errors.As(err, &sig) {
				for _, t := range temps {
					os.Remove(t)
				}
				_ = syscall.Kill(os.Getpid(), syscall.Signal(sig))
				time.Sleep(time.Second) // it comes meanwhile
			}
			return err
		}
	}
	for _, f := range todo { // an editor doesn't take Beam's lock
		if now, _, err := readText(f.path); err != nil || now != f.old {
			return Unsafe{Path: f.path, Why: "something else changed it meanwhile; try again"}
		}
	}
	// The config first: when it can't be moved into place, nothing has changed; when the learned
	// file then can't, what's still in it is there for the same command to take out again
	if i := slices.IndexFunc(todo, func(f *changed) bool { return f.path == resolve(ConfigFile()) }); i > 0 {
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

// usedBelow is an Unsafe when f is the learned file and a line of the config, which is read
// after it, uses a setting that changes in it: but for one that follows the current TV.
func (c *change) usedBelow(f *changed) error {
	if f.path != resolve(LearnedFile()) {
		return nil
	}
	conf, err := c.file(ConfigFile())
	if err != nil {
		return err
	}
	want := maps.Clone(f.want)
	if want["BEAM_TV"] != nil && !slices.ContainsFunc(conf.lines, func(l line) bool {
		_, _, plain := plainLine(l.text)
		return !plain && usesOf("BEAM_TV").MatchString(l.text)
	}) {
		delete(want, "BEAM_TV")
	}
	if i, k := conf.user(want); i >= 0 {
		return conf.unsafeAt(conf.lines[i].was, "uses ", k)
	}
	return nil
}

// user is the first of the lines that uses one of these settings, and which: -1 for none.
func (f *changed) user(settings map[string]*string) (int, string) {
	for i, l := range f.lines {
		for k := range settings {
			if usesOf(k).MatchString(l.text) && !strings.HasPrefix(strings.TrimLeft(l.text, " \t"), "#") {
				return i, k
			}
		}
	}
	return -1, ""
}

// usesOf matches a line with $key or ${key...} in it.
func usesOf(key string) *regexp.Regexp {
	return regexp.MustCompile(`\$(?:\{[#!]?)?` + key + `(?:[^A-Za-z0-9_]|$)`)
}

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
	c := &change{}
	if err := do(c); err != nil {
		return err
	}
	return c.commit()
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

// unsafeAt is an Unsafe about a line (counted from 0) of the file as it was; setting is what
// why ends with, "" for nothing.
func (f *changed) unsafeAt(line int, why, setting string) error {
	return Unsafe{f.path, fmt.Sprintf("line %d %s%s; edit it there", line+1, why, setting), setting}
}
