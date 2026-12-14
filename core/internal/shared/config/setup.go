package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// What beam setup saves: tvcommon.py's add_tv, add_speaker and set_tv_field. And the way back:
// a TV is saved before it's paired (its key goes by its name), so a pairing that fails, or that
// the user stops, has to leave everything as it was (Before).

var hostRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:-]*$`)

// NewTV is what AddTV saves for a TV at host under name, over the one saved there (if any):
// that one's MAC, speaker and the rest while it's the same TV, its speaker alone when it's at
// another address or turned out to be another one (OtherTV).
func NewTV(s *Dict, name, kind, host string) *Dict {
	_, all := TVs(s)
	old := all[name]
	if old != nil && (old.Value("host") != host || OtherTV(old, kind)) {
		link := NewDict()
		for _, k := range linkFields {
			if v := old.Value(k); v != "" {
				link.Set(k, v)
			}
		}
		old = link
	}
	return newTV(old, kind, host)
}

// OtherTV says whether a TV of this kind can't be the one saved as old, whatever its address:
// Beam controls both, each in its own way. One saved for casting only (dlna, chromecast) may
// well be the same TV, better recognised now. One saved without a kind is an LG, as everywhere.
func OtherTV(old *Dict, kind string) bool {
	controls := func(k string) bool { return k == "lg" || k == "samsung" || k == "androidtv" }
	was := cmp.Or(old.Value("kind"), "lg")
	return was != kind && controls(was) && controls(kind)
}

// AddTV saves a TV under name. It becomes the current one only when there's none.
func AddTV(name, kind, host string) error {
	if kind != "cec" && !hostRe.MatchString(host) { // cec: a port, /dev/ttyACM0
		return fmt.Errorf("not an address: %q", host)
	}
	return changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		if err := c.saveTV(name, NewTV(s, name, kind, host)); err != nil {
			return err
		}
		if s.Value("BEAM_TV") != "" {
			return nil
		}
		return c.save("BEAM_TV", name)
	})
}

// SpeakerSetting is how a speaker is saved: a Sonos as BEAM_SONOS_<name>=<address>, as always,
// unless that name is a BEAM_SPEAKER_ one's; the others as BEAM_SPEAKER_<name>="<kind> <address>".
func SpeakerSetting(s *Dict, name, kind, host string) (key, value string) {
	if kind == "sonos" && !s.Has(SpeakerPrefix+name) {
		return SonosPrefix + name, host
	}
	return SpeakerPrefix + name, kind + " " + host
}

// AddSpeaker saves a speaker under name.
func AddSpeaker(name, kind, host string) error {
	if !isName(name) {
		return fmt.Errorf("a speaker's name is lowercase letters, digits and _, not %q", name)
	}
	if !hostRe.MatchString(host) {
		return fmt.Errorf("not an address: %q", host)
	}
	return changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		return c.save(SpeakerSetting(s, name, kind, host))
	})
}

var castID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// SetCast notes a TV's Google Cast id (cast=).
func SetCast(tvName, id string) error {
	if !castID.MatchString(id) {
		return fmt.Errorf("cast= takes letters, digits and -, not %q", id)
	}
	_, err := changeTV(tvName, func(c *change, name string, s *Dict) error {
		_, all := TVs(s)
		tv := all[name]
		if tv.Value("cast") == id {
			return nil
		}
		if !ConfigWritable() {
			conf, err := ReadSettings(ConfigFile())
			if err != nil {
				return err
			}
			if ParseTV(conf.Value(TVPrefix + name)).Has("cast") { // it would win over the one saved
				return readOnly("sets cast= for " + name)
			}
		}
		tv.Set("cast", id)
		return c.saveTV(name, tv)
	})
	return err
}

// Before is the settings files and a TV's keys as they were before beam setup changed them.
type Before struct {
	name  string
	use   bool // which TV is the current one goes back too, when it's name now
	files []fileBefore
	keys  map[string]keyBefore
}

type fileBefore struct {
	path, text string
	mode       fs.FileMode
	there      bool
}

type keyBefore struct {
	data  []byte
	mode  fs.FileMode
	mtime time.Time
}

// Remember notes how things are before the TV name is saved and paired.
func Remember(name string) (*Before, error) {
	unlock, err := lockSettings()
	if err != nil {
		return nil, err
	}
	defer unlock()
	b := &Before{name: name}
	for _, p := range []string{ConfigFile(), LearnedFile()} {
		p = resolve(p)
		text, mode, err := readText(p)
		if err != nil {
			return nil, err
		}
		b.files = append(b.files, fileBefore{p, text, mode, exists(p)})
	}
	// AddTV makes it the current one only when there's none. Otherwise another command did, which
	// stays, unless the TV is new and goes away again
	s := merged(ParseSettings(b.files[1].text), ParseSettings(b.files[0].text))
	b.use = s.Value("BEAM_TV") == "" || !s.Has(TVPrefix+name)
	b.keys, err = keysOf(name)
	return b, err
}

// keysOf are a TV's own keys, keys/<name>.<kind>-<key>, by path.
func keysOf(name string) (map[string]keyBefore, error) {
	keys := map[string]keyBefore{}
	entries, err := os.ReadDir(KeysDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), name+".") || !e.Type().IsRegular() {
			continue
		}
		p := filepath.Join(KeysDir(), e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		keys[p] = keyBefore{data, st.Mode().Perm(), st.ModTime()}
	}
	return keys, nil
}

// Restore puts the TV's line, its keys, and which TV is the current one, back as they were.
// What other commands changed meanwhile stays.
func (b *Before) Restore() error {
	unlock, err := lockSettings()
	if err != nil {
		return err
	}
	defer unlock()
	var errs []error
	for _, f := range b.files {
		errs = append(errs, f.restore(b.name, b.use))
	}
	now, err := keysOf(b.name)
	errs = append(errs, err)
	for p := range now {
		if _, was := b.keys[p]; !was {
			errs = append(errs, os.Remove(p))
		}
	}
	for p, k := range b.keys {
		if n, there := now[p]; there && bytes.Equal(n.data, k.data) && n.mtime.Equal(k.mtime) {
			continue
		}
		err := WritePrivate(p, k.data)
		if err == nil {
			err = os.Chmod(p, k.mode)
		}
		if err == nil {
			err = os.Chtimes(p, k.mtime, k.mtime)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (f fileBefore) restore(tv string, use bool) error {
	text, mode, err := readText(f.path)
	if err != nil || text == f.text && exists(f.path) == f.there {
		return err
	}
	keys := []string{TVPrefix + tv}
	if use && ParseSettings(text).Value("BEAM_TV") == tv { // else another command has picked one since
		keys = append(keys, "BEAM_TV")
	}
	if slices.Equal(othersThan(keys, f.text), othersThan(keys, text)) { // nothing else changed it
		if !f.there {
			return os.Remove(f.path)
		}
		return put(f.path, f.text, f.mode)
	}
	now := &changed{path: f.path, old: text, mode: mode, lines: textLines(text), want: map[string]*string{}}
	if !now.plain() {
		return Unsafe{Path: f.path, Why: "something else changed it meanwhile; take " + TVPrefix + tv + " out yourself"}
	}
	var lines []string
	for _, l := range now.lines {
		lines = append(lines, l.text)
	}
	for _, k := range keys {
		sets := assigns("", k)
		at := slices.IndexFunc(lines, sets.MatchString)
		lines = slices.DeleteFunc(lines, sets.MatchString)
		var was []string
		for _, l := range textLines(f.text) {
			if sets.MatchString(l.text) {
				was = append(was, l.text)
			}
		}
		if at < 0 {
			at = len(lines)
		}
		lines = slices.Insert(lines, at, was...)
	}
	return put(f.path, strings.Join(lines, "\n")+"\n", mode)
}

// othersThan are the lines of text but for those that set one of keys, or would if they weren't comments.
func othersThan(keys []string, text string) []string {
	var left []string
	for _, l := range textLines(text) {
		if !slices.ContainsFunc(keys, func(k string) bool {
			return assigns(`(?:#`+space+`*)?`, k).MatchString(l.text)
		}) {
			left = append(left, l.text)
		}
	}
	return left
}

// put writes text to path, all of it or none.
func put(path, text string, mode fs.FileMode) error {
	tmp, err := beside(path, text, mode)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
