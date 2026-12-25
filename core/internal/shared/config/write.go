package config

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// What the tools save as they learn: tvcommon.py's save_tv_conf and what it writes
// through (save_setting, _write_setting, the settings lock). The same files, lines and
// lock as the Python tools, so either can run beside the other.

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
	key := TVPrefix + name
	effective, err := c.settings()
	if err != nil {
		return err
	}
	before := effective.Record(key)
	identityChanged := receiverTVIdentityChanged(before, tv)
	granted := before.Value("speaker_power") == "1"
	requested := tv.Value("speaker_power") == "1"
	// Ordinary settings saves may retain a grant already in the current
	// config, or revoke it. They cannot grant power based on a stale TV
	// snapshot obtained before the lock. Enabling it is an explicit edit.
	revoke := granted && (!requested || identityChanged) || requested && !granted
	if revoke {
		if !ConfigWritable() {
			conf, err := c.file(ConfigFile())
			if err != nil {
				return err
			}
			d, err := conf.dict()
			if err != nil {
				return err
			}
			if d.Record(key).Value("speaker_power") == "1" {
				return readOnly(fmt.Sprintf("enables receiver power for %s", name))
			}
		}
		// A learned or configured change of TV identity or speaker link
		// must not transfer its previous wake opt-in to the new endpoint.
		tv = tv.Copy()
		tv.Set("speaker_power", "0")
	}
	if identityChanged || revoke {
		if err := c.clearLearnedReceiverConsent(name); err != nil {
			return err
		}
	}
	f, err := c.file(target())
	if err != nil {
		return err
	}
	if !f.toml {
		return c.save(key, formatLearned(tv))
	}
	configured, err := f.dict()
	if err != nil {
		return err
	}
	desired := tv.Copy()
	desired.Delete("name")
	old := configured.Record(key)
	if desired.kindTaken { // the user's file says of the kind what it did: nothing, or ''
		if said, is := old.Get("kind"); is {
			desired.Set("kind", said)
		} else {
			desired.Delete("kind")
		}
	}
	if desired.Has("sonos") {
		if desired.Value("speaker") == "" {
			desired.Set("speaker", desired.Value("sonos"))
		}
		desired.Delete("sonos")
	}
	if configured.Has(key) {
		// Existing learned fields stay learned unless this command actually
		// changes them. Config-owned fields keep their original placement.
		for _, k := range desired.Keys() {
			if !old.Has(k) && before.Has(k) && desired.Value(k) == before.Value(k) {
				desired.Delete(k)
			}
		}
	}
	next, err := checkedTOMLRecord(f.tomlText, []string{"tv", name}, old, desired, false)
	if err != nil {
		label := tomlSettingLabel(key)
		return Unsafe{Path: f.path, Why: "cannot safely edit " + label, Setting: label}
	}
	f.tomlText = next
	f.dirty = next != f.old
	return nil
}

func receiverTVIdentityChanged(before, after *Dict) bool {
	if LinkedSpeaker(before) != LinkedSpeaker(after) {
		return true
	}
	for _, field := range []string{"kind", "host", "mac", "api_port", "pair_port", "adbport", "addr", "speaker_input"} {
		if before.Value(field) != after.Value(field) {
			return true
		}
	}
	return false
}

// clearLearnedReceiverConsent drops the old learned permission, including one
// hidden by an explicit false or a different configured speaker. Otherwise
// removing the overriding TOML field could enable a replaced endpoint later.
func (c *change) clearLearnedReceiverConsent(name string) error {
	f, err := c.file(LearnedFile())
	if err != nil {
		return err
	}
	key := TVPrefix + name
	tv := ParseTV(ParseSettings(f.text()).Value(key))
	if tv.Has("speaker_power") {
		tv.Delete("speaker_power")
		f.set(key, FormatTV(tv))
	}
	return nil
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

// OpenedTV is a TV as its driver was given it: its line in the settings then, and At, where it answered
// since when that's another address. What a driver learns is saved for this TV only (LearnTV, KeepKey),
// whichever is the current one; and not once the line is gone, or is another TV's.
type OpenedTV struct{ Kind, Name, Host, MAC, At string }

// in is the TV's line in s, nil when it isn't there any more.
func (o OpenedTV) in(s *Dict) *Dict {
	_, all := TVs(s)
	tv := all[o.Name]
	if tv == nil || tv.Value("kind") != o.Kind || !o.at(tv) {
		return nil
	}
	if now, was := NormMAC(tv.Value("mac")), NormMAC(o.MAC); now != "" && was != "" && now != was {
		return nil
	}
	return tv
}

// Still says whether the TV's line is there yet.
func (o OpenedTV) Still() (bool, error) {
	s, err := Settings()
	return err == nil && o.in(s) != nil, err
}

func (o OpenedTV) at(tv *Dict) bool {
	host := tv.Value("host")
	return host == o.Host || o.At != "" && host == o.At
}

// LearnTV saves what a driver learned about its TV: a new address, its MAC address ("" for none). With no
// TV set up yet, one opened without a name becomes the first.
func LearnTV(o OpenedTV, host, mac string) error {
	s, err := Settings()
	if err != nil {
		return err
	}
	if tv, _ := o.learned(s, host, mac); tv == nil {
		return nil // so that the settings aren't locked each time a TV answers
	}
	return changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		tv, first := o.learned(s, host, mac)
		switch {
		case tv == nil:
			return nil
		case first:
			if err := c.saveTV(o.Kind, tv); err != nil {
				return err
			}
			return c.save("BEAM_TV", o.Kind)
		}
		return c.saveTV(o.Name, tv)
	})
}

// learned is the TV's line with what was learned, nil when there's nothing to save, and whether it's the
// first TV of all.
func (o OpenedTV) learned(s *Dict, host, mac string) (tv *Dict, first bool) {
	if o.Name == "" {
		if names, _ := TVs(s); len(names) > 0 || host == "" {
			return nil, false
		}
		tv = newTV(nil, o.Kind, host)
		if mac != "" {
			tv.Set("mac", mac)
		}
		return tv, true
	}
	o.At = host
	was := o.in(s)
	if was == nil {
		return nil, false
	}
	if saved, got := NormMAC(was.Value("mac")), NormMAC(mac); o.MAC == "" && saved != "" && got != "" && saved != got {
		return nil, false // saved meanwhile, and not this TV's
	}
	tv = was.Copy()
	if host != "" {
		tv.Set("host", host)
	}
	if mac != "" {
		tv.Set("mac", mac)
	}
	if FormatTV(tv) == FormatTV(was) {
		return nil, false
	}
	return tv, false
}

// KeepKey runs save, which writes a key that the TV gave, while the settings can't change; not when the
// TV's line is gone or another TV's, whose key it would become: whether it did.
func KeepKey(o OpenedTV, save func() error) (kept bool, err error) {
	if unlock, err := lockSettings(); err == nil { // a state folder that can't be written keeps nobody from pairing
		defer unlock()
	}
	s, err := Settings()
	if err != nil {
		return false, err
	}
	if o.Name != "" && o.in(s) == nil {
		return false, nil
	}
	if o.Name == "" { // its key is under its kind's name, which may be a TV's by now
		if _, all := TVs(s); all[o.Kind] != nil && !o.at(all[o.Kind]) {
			return false, nil
		}
	}
	if err := save(); err != nil {
		return false, err
	}
	return true, nil
}

// MoveTV saves the address the TV called name has now: whether it did. It doesn't when the TV isn't one of
// this kind at from any more, as when its address was changed meanwhile. A read-only config that has the
// address itself is an error, which doesn't name it: one saved beside it wouldn't be read.
func MoveTV(kind, name, from, to string) (moved bool, err error) {
	return move(to, func(c *change, s *Dict) (bool, error) {
		_, all := TVs(s)
		tv := all[name]
		if tv == nil || tv.Value("kind") != kind || tv.Value("host") != from || from == to {
			return false, nil
		}
		if err := c.keepsHost("TV", TVPrefix+name); err != nil {
			return false, err
		}
		nt := tv.Copy()
		nt.Set("host", to)
		return true, c.saveTV(name, nt)
	})
}

// MoveSpeaker is MoveTV for a speaker.
func MoveSpeaker(kind, name, from, to string) (moved bool, err error) {
	return move(to, func(c *change, s *Dict) (bool, error) {
		_, all := Speakers(s)
		sp := all[name]
		if sp == nil || cmp.Or(sp.Value("kind"), DefaultSpeakerKind) != kind || sp.Value("host") != from || from == to {
			return false, nil
		}
		if err := c.keepsHost("speaker", SpeakerPrefix+name, SonosPrefix+name); err != nil {
			return false, err
		}
		if !s.Has(SpeakerPrefix + name) {
			return true, c.save(SonosPrefix+name, to)
		}
		ns := sp.Copy()
		ns.Delete("name")
		ns.Set("kind", kind)
		ns.Set("host", to)
		return true, c.save(SpeakerPrefix+name, FormatTV(ns))
	})
}

// move saves the new address to with save, which says whether there was anything to.
func move(to string, save func(c *change, s *Dict) (bool, error)) (moved bool, err error) {
	if !hostRe.MatchString(to) {
		return false, fmt.Errorf("not an address: %q", to)
	}
	err = changeSettings(func(c *change) error {
		s, err := c.settings()
		if err == nil {
			moved, err = save(c, s)
		}
		return err
	})
	return moved && err == nil, err
}

// keepsHost is an error when a read-only config has the address of what these keys set.
func (c *change) keepsHost(what string, keys ...string) error {
	if ConfigWritable() {
		return nil
	}
	f, err := c.file(ConfigFile())
	if err != nil {
		return err
	}
	d, err := f.dict()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if d.Has(key) && d.Record(key).Has("host") {
			return errors.New("the config is read-only (e.g. managed by home-manager) and has the " + what + "'s address itself: change it there")
		}
	}
	return nil
}

// SaveTVMAC saves the MAC address of the TV of this kind at host on the line named, and on
// each other line there that may be it, whichever TV is current. A line there that has another MAC address saved is another TV, which had the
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
			fixed = append(fixed, tomlFieldDescription("mac", tv.Value("mac"))+" on [tv."+name+"]")
		}
	}
	if fixed != nil {
		return fmt.Errorf("your config (%s) is read-only (e.g. managed by home-manager) and sets %s; set %s there",
			ConfigFile(), strings.Join(fixed, ", "), tomlFieldDescription("mac", mac))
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
	_, err := setTVFields(name, requires, func(s *Dict) *Dict {
		_, all := TVs(s)
		if tv := all[name]; tv != nil && tv.Value("kind") == kind {
			return tv
		}
		return nil
	}, fields)
	return err
}

// SetOpenedTVFields is SetTVFields for what's learned from the TV while it's used: nothing changes once its
// line is gone or another TV's. set is whether it was there.
func SetOpenedTVFields(o OpenedTV, requires string, fields ...Field) (set bool, err error) {
	return setTVFields(o.Name, requires, o.in, fields)
}

func setTVFields(name, requires string, line func(*Dict) *Dict, fields []Field) (set bool, err error) {
	for _, f := range fields {
		if !fieldValueRe.MatchString(f.Value) {
			return false, fmt.Errorf("not a value for %s: %s", f.Key, py.Repr(f.Value))
		}
	}
	err = changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		tv := line(s)
		if tv == nil || requires != "" && !FlagOn(tv.Value(requires)) {
			return nil
		}
		set = true
		key := TVPrefix + name
		writable := ConfigWritable()
		if !writable { // the learned file can't take away (or change) what the config says
			conf, err := c.file(ConfigFile())
			if err != nil {
				return err
			}
			d, err := conf.dict()
			if err != nil {
				return err
			}
			fixed := d.Record(key)
			var clash []string
			for _, f := range fields {
				if v, ok := fixed.Get(f.Key); ok && v != f.Value {
					clash = append(clash, tomlFieldDescription(f.Key, v))
				}
			}
			if clash != nil {
				return fmt.Errorf("your config (%s) is read-only (e.g. managed by home-manager) and sets %s on %s; edit it there",
					ConfigFile(), strings.Join(clash, ", "), "[tv."+name+"]")
			}
		}
		nt := tv.Copy()
		updated := false
		for _, f := range fields {
			v, present := nt.Get(f.Key)
			if f.Value == "" {
				if present {
					nt.Delete(f.Key)
					updated = true
				}
			} else if !present || v != f.Value {
				nt.Set(f.Key, f.Value)
				updated = true
			}
		}
		if updated {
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
			learned.set(key, formatLearned(old))
		}
		return nil
	})
	return set && err == nil, err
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

// tomlFieldDescription uses the native spelling and type when guiding edits
// to a read-only TV table.
func tomlFieldDescription(key, text string) string {
	kind := fieldKind("tv", key)
	if kind == "" {
		kind = "string"
		key = "extra." + pathText([]string{key})
	}
	value, err := typedValue(kind, key, text)
	if err != nil {
		value = text
	}
	literal, err := literalTOML(value)
	if err != nil {
		literal = py.Repr(text)
	}
	return key + " = " + literal
}
