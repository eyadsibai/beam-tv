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

// TVSetup supplies the driver facts used when comparing a discovery result
// to an existing record. Keep the comparison inside the settings write lock.
type TVSetup struct {
	NetworkRemote func(kind string) bool
	EndpointPort  func(kind string) int // zero unless discovery identifies the endpoint by its port
}

// NewTV is what AddTV saves for a TV at host under name, over the one saved there (if any):
// that one's MAC, speaker and the rest while it's the same TV, its speaker alone when it's at
// another address or turned out to be another one (OtherTV). For a user-confirmed
// replacement of a port-specific profile, pass true to clear its saved identity.
func (p TVSetup) NewTV(s *Dict, name, kind, host string, replaceIdentity ...bool) *Dict {
	_, all := TVs(s)
	old := all[name]
	if old != nil && (old.Value("host") != host || p.OtherTV(old, kind)) {
		link := NewDict()
		for _, k := range linkFields {
			if v, present := old.Get(k); present {
				link.Set(k, v)
			}
		}
		if old.Has("speaker_power") {
			link.Set("speaker_power", "0")
		}
		old = link
	}
	if port := p.EndpointPort(kind); old != nil && port != 0 && (!DefaultAPIPort(old, port) || len(replaceIdentity) != 0 && replaceIdentity[0]) {
		// Discovery selected the standard endpoint, or the owner chose
		// to replace the profile. Keep the speaker but discard old identity.
		old = old.Copy()
		old.Delete("api_port")
		old.Delete("mac")
		// A same-address replacement may have no saved port or MAC to
		// distinguish it. Keep the link, not permission to wake the receiver.
		if old.Has("speaker_power") {
			old.Set("speaker_power", "0")
		}
	}
	return newTV(old, kind, host)
}

// OtherTV says whether a TV of this kind can't be the one saved as old, whatever its address:
// Beam controls both, each in its own way. One saved for casting only (dlna, chromecast) may
// well be the same TV, better recognised now. One saved without a kind is an LG, as everywhere.
func (p TVSetup) OtherTV(old *Dict, kind string) bool {
	was := cmp.Or(old.Value("kind"), DefaultKind)
	return was != kind && p.NetworkRemote(was) && p.NetworkRemote(kind)
}

// AddTV saves a TV under name. It becomes the current one only when there's none.
func (p TVSetup) AddTV(name, kind, host string, replaceIdentity ...bool) error {
	if kind != "cec" && !hostRe.MatchString(host) { // cec: a port, /dev/ttyACM0
		return fmt.Errorf("not an address: %q", host)
	}
	return p.addTV(name, kind, host, false, replaceIdentity...)
}

// AddRemoteTV stores the exact owner-specified endpoint. Never carry a
// neighbour or broadcast wake address across the route boundary.
func (p TVSetup) AddRemoteTV(name, kind, host string) error {
	if !hostRe.MatchString(host) {
		return fmt.Errorf("not an address: %q", host)
	}
	return p.addTV(name, kind, host, true)
}

func (p TVSetup) addTV(name, kind, host string, remote bool, replaceIdentity ...bool) error {
	return changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		// A managed power opt-in cannot be masked by a learned false value.
		// Refuse an address change until the owner updates the managed link.
		_, tvs := TVs(s)
		if old := tvs[name]; old != nil && (old.Value("host") != host || p.OtherTV(old, kind)) && old.Value("speaker_power") == "1" && !ConfigWritable() {
			conf, err := ReadSettings(ConfigFile())
			if err != nil {
				return err
			}
			if conf.Record(TVPrefix+name).Value("speaker_power") == "1" {
				return readOnly(fmt.Sprintf("enables receiver power for %s", name))
			}
		}
		tv := p.NewTV(s, name, kind, host, replaceIdentity...)
		if remote {
			tv.Delete("mac")
			tv.Set("remote", "1")
		}
		if err := c.saveTV(name, tv); err != nil {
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
		_, before := Speakers(s)
		file, err := c.file(target())
		if err != nil {
			return err
		}
		saved, err := file.dict()
		if err != nil {
			return err
		}
		_, savedBefore := Speakers(saved)
		if err := c.save(SpeakerSetting(s, name, kind, host)); err != nil {
			return err
		}
		// Compare the effective records after the staged edit. A managed
		// table may still override a learned value. Keep a saved opt-in
		// only when the same receiver endpoint is actually retained.
		next, err := c.settings()
		if err != nil {
			return err
		}
		_, after := Speakers(next)
		saved, err = file.dict()
		if err != nil {
			return err
		}
		_, savedAfter := Speakers(saved)
		sameEffective := sameReceiverEndpoint(before[name], after[name])
		sameSaved := sameReceiverEndpoint(savedBefore[name], savedAfter[name])
		// A managed speaker may mask a learned replacement until its
		// configuration is removed. A newly saved copy of the same
		// effective endpoint is the only harmless addition under a mask.
		if sameEffective && (sameSaved || savedBefore[name] == nil && sameReceiverEndpoint(after[name], savedAfter[name])) {
			return nil
		}
		names, tvs := TVs(next)
		for _, tvName := range names {
			tv := tvs[tvName]
			if LinkedSpeaker(tv) != name {
				continue
			}
			if tv.Value("speaker_power") == "1" {
				tv.Set("speaker_power", "0")
				if err := c.saveTV(tvName, tv); err != nil {
					return err
				}
			} else if err := c.clearLearnedReceiverConsent(tvName); err != nil {
				return err
			}
		}
		// A TV's learned link can also be masked by a different explicit
		// link. Do not let the former consent reappear after replacement.
		learned, err := c.file(LearnedFile())
		if err != nil {
			return err
		}
		learnedNames, learnedTVs := TVs(ParseSettings(learned.text()))
		for _, tvName := range learnedNames {
			if LinkedSpeaker(learnedTVs[tvName]) == name {
				if err := c.clearLearnedReceiverConsent(tvName); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func sameReceiverEndpoint(a, b *Dict) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Value("kind") != b.Value("kind") || a.Value("host") != b.Value("host") {
		return false
	}
	port := func(sp *Dict) string {
		return cmp.Or(sp.Value("port"), defaultSpeakerPorts[sp.Value("kind")])
	}
	return port(a) == port(b)
}

var castID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// SetCast notes a TV's Google Cast ID (cast field).
func SetCast(tvName, id string) error {
	if !castID.MatchString(id) {
		return fmt.Errorf("cast field takes letters, digits and -, not %q", id)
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
			if conf.Record(TVPrefix + name).Has("cast") { // it would win over the one saved
				return readOnly("sets the cast field for " + name)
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
	toml       bool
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
	c, err := beginChange()
	if err != nil {
		return nil, err
	}
	b := &Before{name: name}
	for _, path := range []string{ConfigFile(), LearnedFile()} {
		f := c.sources[path]
		b.files = append(b.files, fileBefore{f.path, f.old, f.mode, f.there, f.toml})
	}
	// AddTV makes it the current one only when there's none. Otherwise another command did, which
	// stays, unless the TV is new and goes away again
	s, err := c.settings()
	if err != nil {
		return nil, err
	}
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
	if f.toml {
		return f.restoreTOML(tv, use, text, mode)
	}
	if _, why := firstNotPlain(text, map[string]string{}); why != "" {
		label := TVPrefix + tv
		return Unsafe{Path: f.path, Why: "something else changed it meanwhile; take " + label + " out yourself", Setting: label}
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
	var lines []string
	for _, l := range textLines(text) {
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
	if err := rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// restoreTOML restores only the TV and default changed by setup. Unrelated
// edits made during pairing, including comments, remain in their original form.
func (f fileBefore) restoreTOML(tv string, use bool, text string, mode fs.FileMode) error {
	previous, err := parseTOML(f.path, f.text)
	if err != nil {
		return err
	}
	current, err := parseTOML(f.path, text)
	if err != nil {
		label := tomlSettingLabel(TVPrefix + tv)
		return Unsafe{Path: f.path, Why: "something else changed it meanwhile; take " + label + " out yourself", Setting: label}
	}
	key := TVPrefix + tv
	parent := []string{"tv", tv}
	restoreDefault := use && current.Value("BEAM_TV") == tv
	// When no unrelated bytes changed, restore the whole original snapshot.
	// That also restores an owned field's exact spelling, order and comments.
	strip := func(source string, d *Dict) (string, error) {
		next, err := checkedTOMLRecord(source, parent, d.Record(key), NewDict(), true)
		if err == nil && restoreDefault {
			next, err = editTOMLSetting(next, "BEAM_TV", "", true)
		}
		return next, err
	}
	oldOther, oldErr := strip(f.text, previous)
	newOther, newErr := strip(text, current)
	if oldErr == nil && newErr == nil && oldOther == newOther {
		if !f.there {
			return os.Remove(f.path)
		}
		return put(f.path, f.text, f.mode)
	}
	restored, err := checkedTOMLRecord(text, parent, current.Record(key), previous.Record(key), !previous.Has(key))
	if err != nil {
		return err
	}
	// For a contiguous named table with unchanged comments, restore its
	// original bytes even if another command changed a different table.
	if previous.Has(key) && current.Has(key) {
		if oldStart, oldEnd, ok := tomlRecordBlock(f.text, parent); ok {
			if newStart, newEnd, ok := tomlRecordBlock(text, parent); ok {
				oldBlock, newBlock := f.text[oldStart:oldEnd], text[newStart:newEnd]
				oldComments, e1 := checkedTOMLRecord(oldBlock, parent, previous.Record(key), NewDict(), true)
				newComments, e2 := checkedTOMLRecord(newBlock, parent, current.Record(key), NewDict(), true)
				if e1 == nil && e2 == nil && oldComments == newComments {
					restored = text[:newStart] + oldBlock + text[newEnd:]
				}
			}
		}
	}
	if restoreDefault {
		restored, err = editTOMLSetting(restored, "BEAM_TV", previous.Value("BEAM_TV"), !previous.Has("BEAM_TV"))
		if err != nil {
			return err
		}
	}
	if _, err := parseTOML(f.path, restored); err != nil {
		return err
	}
	if restored == f.text || strings.TrimSpace(restored) == "" && !f.there {
		if !f.there {
			return os.Remove(f.path)
		}
		return put(f.path, f.text, f.mode)
	}
	return put(f.path, restored, mode)
}

// tomlRecordBlock locates a contiguous record beginning at its own table
// header. Dotted, inline and interleaved table forms use the field editor.
func tomlRecordBlock(text string, parent []string) (int, int, bool) {
	idx, err := indexTOML(text)
	if err != nil {
		return 0, 0, false
	}
	start, end := -1, 0
	ended := false
	for _, x := range idx {
		owned := len(x.path) >= len(parent) && slices.Equal(x.path[:len(parent)], parent)
		if start < 0 {
			if !owned {
				continue
			}
			if !x.header || !slices.Equal(x.path, parent) {
				return 0, 0, false
			}
			start, end = x.start, x.end
			continue
		}
		if !owned {
			ended = true
			continue
		}
		if ended {
			return 0, 0, false
		}
		if x.header {
			end = x.end
		} else {
			end = lineEnd(text, x.end)
		}
	}
	return start, end, start >= 0
}
