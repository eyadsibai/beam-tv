package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// beam use, link and forget: tvcommon.py's use_tv, link_sonos and forget_tv. The same lines,
// files and lock, as tvcommon.py goes on changing the same settings until it's gone. A whole
// change holds the lock here (tvcommon's holds it for each write): what it read can't have
// changed by the time it writes.

// ReadOnlyConfig is tvcommon's ReadOnlyConfig: the config can't be changed, and sets what
// the command would.
type ReadOnlyConfig string

func (e ReadOnlyConfig) Error() string { return string(e) }

func readOnly(sets string) error {
	return ReadOnlyConfig(fmt.Sprintf("your config (%s) is read-only (e.g. managed by home-manager) and %s; edit it there",
		ConfigFile(), sets))
}

// Unreadable is the error for a config or a learned file that's there and can't be opened.
// ReadSettings takes one for empty, as tvcommon does; the bash beam stopped at it.
type Unreadable struct {
	Path string
	Err  error
}

func (e Unreadable) Error() string {
	why := e.Err.Error()
	var pe *fs.PathError
	if errors.As(e.Err, &pe) {
		why = pe.Err.Error()
	}
	return fmt.Sprintf("can't read %s: %s", e.Path, why)
}

// Readable says whether the settings files can be read: nil, or an Unreadable.
func Readable() error {
	for _, p := range []string{LearnedFile(), ConfigFile()} {
		f, err := os.Open(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return Unreadable{p, err}
		}
		f.Close()
	}
	return nil
}

// requireEditable fails, before anything is changed, when the read-only config itself sets
// one of keys: what's saved in the learned file instead can't override or remove it.
func requireEditable(keys ...string) error {
	if ConfigWritable() {
		return nil
	}
	conf, err := ReadSettings(ConfigFile())
	if err != nil {
		return err
	}
	for _, k := range keys {
		if conf.Has(k) {
			return readOnly("sets this")
		}
	}
	return nil
}

// UseTV makes the TV want names (or starts the name of) the current one: its name.
func UseTV(want string) (string, error) {
	return changeTV(want, func(name string, _ *Dict) error {
		if err := requireEditable("BEAM_TV"); err != nil {
			return err
		}
		return saveSettingHeld("BEAM_TV", name)
	})
}

// changeTV runs change on the TV want names, with the settings, under the settings lock.
func changeTV(want string, change func(name string, s *Dict) error) (string, error) {
	unlock, err := lockSettings()
	if err != nil {
		return "", err
	}
	defer unlock()
	s, err := Settings()
	if err != nil {
		return "", err
	}
	names, _ := TVs(s)
	name, err := Pick(want, names, "TV")
	if err != nil {
		return "", err
	}
	return name, change(name, s)
}

// LinkSpeaker sends the TV's volume to this speaker ("": the TV's own). A Sonos is written
// sonos=<name>, as always, any other speaker speaker=<name>.
func LinkSpeaker(tvName, speaker string) error {
	_, err := changeTV(tvName, func(name string, s *Dict) error {
		_, all := TVs(s)
		tv := all[name]
		field := ""
		if speaker != "" {
			names, spk := Speakers(s)
			var err error
			if speaker, err = Pick(speaker, names, "speaker"); err != nil {
				return err
			}
			field = "speaker"
			if spk[speaker].Value("kind") == "sonos" {
				field = "sonos"
			}
		}
		linked := NewDict() // a link keeps the place the line's own field has; a new one goes last
		for _, k := range tv.Keys() {
			v := tv.Value(k)
			if k == "sonos" || k == "speaker" {
				v = ""
				if k == field {
					v = speaker
				}
			}
			if v != "" {
				linked.Set(k, v)
			}
		}
		if field != "" {
			linked.Set(field, speaker)
		}
		conf, err := ReadSettings(ConfigFile())
		if err != nil {
			return err
		}
		if !ConfigWritable() {
			// The learned file loses to the read-only config field by field: a speaker= or sonos=
			// there would still pick the speaker, whatever is saved here
			confTV := ParseTV(conf.Value(TVPrefix + name))
			if LinkedSpeaker(MergeTV(linked, confTV)) != LinkedSpeaker(linked) {
				return readOnly(fmt.Sprintf("links %s to %s", name, LinkedSpeaker(confTV)))
			}
		} else if speaker == "" {
			if err := unlearnLink(name); err != nil {
				return err
			}
		}
		return saveSettingHeld(TVPrefix+name, FormatTV(linked))
	})
	return err
}

// unlearnLink takes the speaker off a TV's line in the learned file: one saved there while the
// config was read-only would come back now that the config's own line has none (tvcommon's link
// none left it there, and the TV linked).
func unlearnLink(name string) error {
	learned, err := ReadSettings(LearnedFile())
	if err != nil {
		return err
	}
	tv := ParseTV(learned.Value(TVPrefix + name))
	if LinkedSpeaker(tv) == "" {
		return nil
	}
	for _, k := range linkFields {
		tv.Delete(k)
	}
	return writeSettingHeld(LearnedFile(), TVPrefix+name, FormatTV(tv))
}

// ForgetTV removes a TV's line and its pairing keys; the first TV left becomes the current
// one when it was: its name.
func ForgetTV(want string) (string, error) {
	return changeTV(want, func(name string, s *Dict) error {
		if err := requireEditable(TVPrefix + name); err != nil {
			return err
		}
		if s.Value("BEAM_TV") == name {
			if err := requireEditable("BEAM_TV"); err != nil {
				return err
			}
		}
		if err := removeSetting(TVPrefix+name, ""); err != nil {
			return err
		}
		keys, _ := os.ReadDir(KeysDir())
		for _, k := range keys { // <name>.<kind>-<key>: never living_room's when living goes
			if strings.HasPrefix(k.Name(), name+".") {
				if err := os.Remove(filepath.Join(KeysDir(), k.Name())); err != nil {
					return err
				}
			}
		}
		s, err := Settings()
		if err != nil || s.Value("BEAM_TV") != name {
			return err
		}
		if rest, _ := TVs(s); len(rest) > 0 {
			return saveSettingHeld("BEAM_TV", rest[0])
		}
		return removeSetting("BEAM_TV", name)
	})
}

// removeSetting takes key out of the config, or the learned file when the config is
// read-only; and, when the config can be changed, out of the learned file too (only is the
// value it must have there, "" any): it's under the config, so what was learned while the
// config was read-only would come back (tvcommon's forget left such a TV set up).
func removeSetting(key, only string) error {
	files := []string{LearnedFile()}
	if ConfigWritable() {
		files = []string{ConfigFile(), LearnedFile()}
	}
	for _, f := range files {
		have, err := ReadSettings(f)
		if err != nil {
			return err
		}
		if v, ok := have.Get(key); !ok || only != "" && v != only {
			continue
		}
		if err := unsetLines(f, key); err != nil {
			return err
		}
	}
	return nil
}

// SetLogDebug keeps DEBUG lines in the log on or off, in the config.
func SetLogDebug(on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return saveSetting("BEAM_LOG_DEBUG", v)
}

// unsetLines removes every assignment of key from the file at path, as
// tvcommon._write_setting does for None. Its caller holds the settings lock.
func unsetLines(path, key string) error {
	path = resolve(path)
	lines, mode, err := linesToChange(path, key)
	if err != nil {
		return err
	}
	real := assigns("", key)
	var kept []string
	for _, l := range lines {
		if !real.MatchString(l) {
			kept = append(kept, l)
		}
	}
	if len(kept) == len(lines) {
		return nil
	}
	return replaceText(path, strings.Join(kept, "\n")+"\n", mode)
}

// readText is a settings file's text and mode: none, and a new file's mode, when it isn't
// there. One that can't be read, or isn't text, is an error: it's never written over.
func readText(path string) (string, fs.FileMode, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0o644, nil
	}
	if err != nil {
		return "", 0, err
	}
	if start, _, _ := utf8Error(data); start < len(data) {
		return "", 0, NotUTF8{path, data}
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	return string(data), st.Mode().Perm(), nil
}

// linesToChange are the lines of a settings file about to have key changed, and its mode: an
// error when it can't be changed safely.
func linesToChange(path, key string) ([]string, fs.FileMode, error) {
	text, mode, err := readText(path)
	if err == nil {
		err = editable(path, text, key)
	}
	return py.SplitLines(text), mode, err
}
