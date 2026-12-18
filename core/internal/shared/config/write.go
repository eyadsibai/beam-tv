package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// What the tools save as they learn: tvcommon.py's save_tv_conf and what it writes
// through (save_setting, _write_setting, the settings lock). The same files, lines and
// lock as the Python tools, so either can run beside the other.

// StateDir is ~/.local/state/beam: what the tools learn and remember between runs.
func StateDir() string { return filepath.Dir(LearnedFile()) }

// writable is os.access(path, W_OK).
func writable(path string) bool { return syscall.Access(path, 2) == nil }

// ConfigWritable says whether the config can be changed. A link (from home-manager, say)
// is written through, so this asks about the file it points to and its folder.
func ConfigWritable() bool {
	f := resolve(ConfigFile())
	if _, err := os.Stat(f); err == nil {
		return writable(f) && writable(filepath.Dir(f))
	}
	d := filepath.Dir(f)
	for {
		if _, err := os.Stat(d); err == nil || d == filepath.Dir(d) {
			break
		}
		d = filepath.Dir(d)
	}
	return writable(d)
}

// resolve is pathlib's resolve(): links followed as far as they go, the rest kept.
func resolve(p string) string {
	const sep = string(filepath.Separator)
	if !filepath.IsAbs(p) {
		cwd, err := os.Getwd()
		if err != nil {
			return p
		}
		p = cwd + sep + p
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}

	// A target may not exist yet. Read each link before applying a later "..",
	// which names the parent of the link's target.
	dir, rest, links := sep, p, 0
	for rest != "" {
		var part string
		part, rest, _ = strings.Cut(rest, sep)
		switch part {
		case "", ".":
			continue
		case "..":
			dir = filepath.Dir(dir)
			continue
		}
		next := filepath.Join(dir, part)
		target, err := os.Readlink(next)
		if err != nil {
			dir = next
			continue
		}
		links++
		if links > 40 {
			return filepath.Clean(p)
		}
		if filepath.IsAbs(target) {
			dir = sep
		}
		rest = target + sep + rest
	}
	return dir
}

// lockSettings holds Beam's settings lock (state/beam/settings.lock) until the returned
// function is called. Never twice at once in one command: flock would wait on itself, so what
// holds it already (migrate.go) uses changeHeld.
func lockSettings() (func(), error) {
	d := StateDir()
	if err := os.MkdirAll(d, 0o700); err != nil { // the log's folder too: yours alone, as the bash beam made it
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(d, "settings.lock"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func flock(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			return err
		}
	}
}

// space is Python's \s for text, which Go's leaves at ASCII.
const space = `[\s\v\x1c-\x1f\x{85}\p{Z}]`

// assigns matches a line that sets key (a name, or a regexp for names), with before (a
// comment's #, say) ahead of it.
func assigns(before, key string) *regexp.Regexp {
	return regexp.MustCompile(`^` + space + `*` + before + `(?:export` + space + `+)?` + key + `=`)
}

// saveSetting saves KEY=value in the config, or the learned file when the config is
// read-only, unless it's already there.
func saveSetting(key, value string) error {
	return changeSettings(func(c *change) error { return c.save(key, value) })
}

func saveTV(name string, tv *Dict) error {
	return changeSettings(func(c *change) error { return c.saveTV(name, tv) })
}

func (c *change) saveTV(name string, tv *Dict) error {
	if !isName(name) {
		return fmt.Errorf("a TV's name is lowercase letters, digits and _, not %s", py.Repr(name))
	}
	return c.save(TVPrefix+name, FormatTV(tv))
}

// newTV is a kind TV at host as tvcommon.add_tv saves it over old, the TV there already
// (nil: none), whose MAC, speaker and the rest it keeps.
func newTV(old *Dict, kind, host string) *Dict {
	nt := NewDict()
	nt.Set("kind", kind)
	nt.Set("host", host)
	if old == nil {
		return nt
	}
	for _, k := range old.Keys() {
		if k != "name" && k != "kind" && k != "host" {
			nt.Set(k, old.Value(k))
		}
	}
	return nt
}

// SaveTVConf remembers what a tool learned about the current TV (a new address, its
// MAC), as tvcommon.save_tv_conf. With no TV set up yet this one becomes the first; a TV
// of another kind is left alone.
func SaveTVConf(kind, host, mac string) error {
	s, err := Settings()
	if err != nil {
		return err
	}
	tv, err := ResolveTV("", s)
	if err != nil {
		var le LookupError
		if errors.As(err, &le) {
			return nil
		}
		return err
	}
	if tv == nil {
		if host == "" {
			return nil
		}
		name := kind // free: there's no TV at all
		nt := newTV(nil, kind, host)
		if mac != "" {
			nt.Set("mac", mac)
		}
		return saveCurrentTV(name, nt)
	}
	if tv.Value("kind") != kind {
		return nil
	}
	nt := tv.Copy()
	if host != "" {
		nt.Set("host", host)
	}
	if mac != "" {
		nt.Set("mac", mac)
	}
	if FormatTV(nt) == FormatTV(tv) {
		return nil
	}
	return saveTV(tv.Value("name"), nt)
}

// SaveTVMAC saves the MAC address of the TV of this kind at host on the line named, and on
// each other line there that may be it, whichever TV is current. (SaveTVConf is about the
// current one, which $BEAM_TV may still say is the TV before the one a pairing just made
// current.) A line there that has another MAC address saved is another TV, which had the
// address before this one: it's left alone (#252). A read-only config's own mac= wins over
// the one saved, which goes to the learned file: then it's an error saying what to put
// there, as tvcommon.set_tv_fields words it.
func SaveTVMAC(named, kind, host, mac string) error {
	s, err := Settings()
	if err != nil {
		return err
	}
	names, all := TVs(s)
	var its []string // the lines that are this TV, or may be
	for _, name := range names {
		tv := all[name]
		if tv.Value("kind") == kind && tv.Value("host") == host && (name == named || NormMAC(tv.Value("mac")) == "") {
			its = append(its, name)
		}
	}
	for _, name := range its {
		tv := all[name]
		if mac == "" || tv.Value("mac") == mac {
			continue
		}
		nt := tv.Copy()
		nt.Set("mac", mac)
		if err := saveTV(name, nt); err != nil {
			return err
		}
	}
	if s, err = Settings(); err != nil || mac == "" {
		return err
	}
	_, all = TVs(s)
	var fixed []string
	for _, name := range its {
		tv := all[name]
		if tv != nil && tv.Value("kind") == kind && tv.Value("host") == host &&
			NormMAC(tv.Value("mac")) != "" && NormMAC(tv.Value("mac")) != NormMAC(mac) {
			fixed = append(fixed, "mac="+tv.Value("mac")+" on "+TVPrefix+name)
		}
	}
	if fixed != nil {
		return fmt.Errorf("your config (%s) is read-only (e.g. managed by home-manager) and sets %s; put mac=%s there",
			ConfigFile(), strings.Join(fixed, ", "), mac)
	}
	return nil
}

var macRe = regexp.MustCompile(`^[0-9A-Fa-f]{2}([:-][0-9A-Fa-f]{2}){5}$`)

// NormMAC is a MAC address's 12 hex digits in lower case, "" for what isn't one.
func NormMAC(s string) string {
	if !macRe.MatchString(s) {
		return ""
	}
	return strings.ToLower(strings.NewReplacer(":", "", "-", "").Replace(s))
}

// NameFor is the name of the TV at host, or a new, unused one for a kind TV (androidtv,
// androidtv2, ...), as tvcommon.name_for. Two lines can be at one address (a box that's an
// Android TV and a Chromecast): named, the TV the command was for, is taken if it's at
// host, else one of this kind if there is one. name_for takes the first line at the
// address, of any kind.
func NameFor(kind, host, named string) (string, error) {
	s, err := Settings()
	if err != nil {
		return "", err
	}
	return nameFor(s, kind, host, named), nil
}

func nameFor(s *Dict, kind, host, named string) string {
	if k, ok := TVKinds[kind]; ok {
		kind = k
	}
	names, all := TVs(s)
	name := ""
	for _, n := range names {
		if tv := all[n]; tv.Value("host") == host {
			if n == named || name == "" || tv.Value("kind") == kind && all[name].Value("kind") != kind {
				name = n
			}
		}
	}
	if name == "" {
		name = kind
		for i := 2; all[name] != nil; i++ {
			name = fmt.Sprintf("%s%d", kind, i)
		}
	}
	return name
}

// AdoptTV makes the TV at host the current one, adding it if it's new, as tvcommon's
// adopt_tv (for pairing), under the name NameFor gives it: that name.
func AdoptTV(kind, host, named string) (string, error) {
	s, err := Settings()
	if err != nil {
		return "", err
	}
	if k, ok := TVKinds[kind]; ok {
		kind = k
	}
	name := nameFor(s, kind, host, named)
	_, all := TVs(s)
	if err := saveCurrentTV(name, newTV(all[name], kind, host)); err != nil { // all[name]: at host, or none
		return "", err
	}
	return name, nil
}

// saveCurrentTV saves a TV and makes it the current one: both, or neither.
func saveCurrentTV(name string, tv *Dict) error {
	return changeSettings(func(c *change) error {
		if err := c.saveTV(name, tv); err != nil {
			return err
		}
		return c.save("BEAM_TV", name)
	})
}

// Field is a field of a TV's line to set ("" takes it away).
type Field struct{ Key, Value string }

var fieldValueRe = regexp.MustCompile(`^[\w.:-]*$`)

// SetTVFields sets fields on the line of the TV called name, if it's one of this kind, as
// tvcommon.set_tv_fields. A read-only config that sets one of them otherwise is an error
// naming it. The read, the merge and the writes are under one lock, so two updates at once
// (a port found again while beam tv adb off runs) can't undo each other. requires, when it
// isn't "", is a yes/no field the line must still have on, or nothing changes.
func SetTVFields(kind, name, requires string, fields ...Field) error {
	for _, f := range fields {
		if !fieldValueRe.MatchString(f.Value) {
			return fmt.Errorf("not a value for %s: %s", f.Key, py.Repr(f.Value))
		}
	}
	return changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		_, all := TVs(s)
		tv := all[name]
		if tv == nil || tv.Value("kind") != kind || requires != "" && !FlagOn(tv.Value(requires)) {
			return nil
		}
		key := TVPrefix + name
		writable := ConfigWritable()
		if !writable { // the learned file can't take away (or change) what the config says
			conf, err := c.file(ConfigFile())
			if err != nil {
				return err
			}
			fixed := ParseTV(ParseSettings(conf.text()).Value(key))
			var clash []string
			for _, f := range fields {
				if v, ok := fixed.Get(f.Key); ok && v != f.Value {
					clash = append(clash, f.Key+"="+v)
				}
			}
			if clash != nil {
				return fmt.Errorf("your config (%s) is read-only (e.g. managed by home-manager) and sets %s on %s; edit it there",
					ConfigFile(), strings.Join(clash, ", "), key)
			}
		}
		nt := NewDict()
		for _, k := range tv.Keys() {
			nt.Set(k, tv.Value(k))
		}
		for _, f := range fields {
			nt.Set(f.Key, f.Value)
		}
		for _, k := range nt.Keys() {
			if nt.Value(k) == "" {
				nt.Delete(k)
			}
		}
		if FormatTV(nt) != FormatTV(tv) {
			if err := c.saveTV(name, nt); err != nil {
				return err
			}
		}
		if !writable {
			return nil
		}
		// Settings adds a learned copy of the line's fields under the config's, so a field taken
		// away here must go from there too, or it comes back
		learned, err := c.file(LearnedFile())
		if err != nil {
			return err
		}
		old, changed := ParseTV(ParseSettings(learned.text()).Value(key)), false
		for _, f := range fields {
			if f.Value == "" && old.Has(f.Key) {
				old.Delete(f.Key)
				changed = true
			}
		}
		if changed {
			learned.set(key, FormatTV(old))
		}
		return nil
	})
}

// FlagOn says whether a yes/no field on a TV's line (adb=1) is on: set, and not 0, no,
// false or off, as tvcommon.flag_on.
func FlagOn(v string) bool {
	switch py.Lower(py.Strip(v)) {
	case "0", "no", "false", "off":
		return false
	}
	return v != ""
}

// CopyPrivate copies a secret with WritePrivate, keeping its times: lgtv takes a key's
// mtime as when the TV last took it.
func CopyPrivate(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := WritePrivate(dst, data); err != nil {
		return err
	}
	return os.Chtimes(dst, st.ModTime(), st.ModTime())
}
