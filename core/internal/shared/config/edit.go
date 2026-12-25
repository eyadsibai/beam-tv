package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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

// Unreadable is the error for a file or folder that's there and can't be read.
// ReadSettings takes a config or learned file that can't be read for empty, as tvcommon does;
// the bash beam stopped at it.
type Unreadable struct {
	Path string
	Err  error
}

func (e Unreadable) Error() string {
	return fmt.Sprintf("can't read %s: %s", e.Path, pathErr(e.Err))
}

func (e Unreadable) Unwrap() error { return e.Err }

// Unremovable is the error for a pairing key that couldn't be removed, with any error from
// putting the settings back.
type Unremovable struct {
	Path     string
	Err      error
	Rollback error
}

func (e Unremovable) Error() string {
	if e.Rollback != nil {
		return fmt.Sprintf("can't remove %s: %s (and couldn't put the settings back: %s; remove %s yourself before setting up a TV with that name)",
			e.Path, pathErr(e.Err), e.Rollback, e.Path)
	}
	return fmt.Sprintf("can't remove %s: %s; fix that and run rimokon forget again", e.Path, pathErr(e.Err))
}

func (e Unremovable) Unwrap() []error {
	if e.Rollback != nil {
		return []error{e.Err, e.Rollback}
	}
	return []error{e.Err}
}

// ForLog is the error without paths or key filenames, for beam.log.
func (e Unremovable) ForLog() string {
	if e.Rollback != nil {
		return fmt.Sprintf("can't remove a pairing key: %s (and couldn't put the settings back)", pathErr(e.Err))
	}
	return fmt.Sprintf("can't remove a pairing key: %s", pathErr(e.Err))
}

// pathErr is the underlying reason of a *fs.PathError, or err itself.
func pathErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// Readable says whether the settings files can be read: nil, or an Unreadable. Each is read,
// not only opened: a folder where one should be opens, but can't be read (#387).
func Readable() error {
	if err := requireTOML(); err != nil {
		return err
	}
	for _, p := range []string{LearnedFile(), ConfigFile()} {
		if _, err := os.ReadFile(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Unreadable{p, err}
		}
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
	return changeTV(want, func(c *change, name string, _ *Dict) error {
		if err := requireEditable("BEAM_TV"); err != nil {
			return err
		}
		return c.save("BEAM_TV", name)
	})
}

// changeTV makes the change do works out for the TV want names, with the settings, under the settings lock.
func changeTV(want string, do func(c *change, name string, s *Dict) error) (name string, err error) {
	err = changeSettings(func(c *change) error {
		s, err := c.settings()
		if err != nil {
			return err
		}
		names, devices := TVs(s)
		if exact, ok := strings.CutPrefix(want, "="); ok {
			if _, err = exactDevice(exact, names, devices, "TV"); err != nil {
				return err
			}
			name = exact
		} else if name, err = Pick(want, names, "TV"); err != nil {
			return err
		}
		return do(c, name, s)
	})
	return name, err
}

// LinkSpeaker sends the TV's volume to this speaker ("": the TV's own). A Sonos is written
// sonos=<name>, as always, any other speaker speaker=<name>.
func LinkSpeaker(tvName, speaker string) error {
	_, err := changeTV(tvName, func(c *change, name string, s *Dict) error {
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
		linked := tv.Copy() // a link keeps the place the line's own field has; a new one goes last
		for _, k := range linkFields {
			if k != field {
				linked.Delete(k)
			}
		}
		if field != "" {
			linked.Set(field, speaker)
		}
		// The old link's opt-in only authorized that receiver. Link changes
		// made for volume alone must never transfer power authorization.
		changed := LinkedSpeaker(tv) != LinkedSpeaker(linked)
		if changed && tv.Has("speaker_power") {
			linked.Set("speaker_power", "0")
		}
		conf, err := ReadSettings(ConfigFile())
		if err != nil {
			return err
		}
		if !ConfigWritable() {
			// The learned file loses to the read-only config field by field: a speaker= or sonos=
			// there would still pick the speaker, whatever is saved here
			confTV := conf.Record(TVPrefix + name)
			if LinkedSpeaker(MergeTV(linked, confTV)) != LinkedSpeaker(linked) {
				return readOnly(fmt.Sprintf("links %s to %s", name, LinkedSpeaker(confTV)))
			}
			if changed && confTV.Value("speaker_power") == "1" {
				return readOnly(fmt.Sprintf("enables receiver power for %s", name))
			}
		} else if speaker == "" {
			if err := c.unlearnLink(name); err != nil {
				return err
			}
		}
		return c.saveTV(name, linked)
	})
	return err
}

// unlearnLink takes the speaker off a TV's line in the learned file: one saved there while the
// config was read-only would come back now that the config's own line has none (tvcommon's link
// none left it there, and the TV linked).
func (c *change) unlearnLink(name string) error {
	f, err := c.file(LearnedFile())
	if err != nil {
		return err
	}
	tv := ParseTV(ParseSettings(f.text()).Value(TVPrefix + name))
	if LinkedSpeaker(tv) == "" {
		return nil
	}
	for _, k := range linkFields {
		tv.Delete(k)
	}
	f.set(TVPrefix+name, FormatTV(tv))
	return nil
}

// removeFile is os.Remove, but in the tests of a key that can't be removed.
var removeFile = os.Remove

// tvKeys are a TV's pairing keys (<name>.<kind>-<key>) in KeysDir(). A folder that isn't
// there counts as empty; one that can't be listed is an Unreadable.
func tvKeys(name string) ([]string, error) {
	dir := KeysDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, Unreadable{dir, err}
	}
	var dirs, files []string
	for _, e := range entries { // <name>.<kind>-<key>: never den_2's or living_room's when den or living goes
		if strings.HasPrefix(e.Name(), name+".") {
			p := filepath.Join(dir, e.Name())
			if e.IsDir() {
				dirs = append(dirs, p) // try directories first so a non-empty dir fails before unlinking a sibling key
			} else {
				files = append(files, p)
			}
		}
	}
	return append(dirs, files...), nil
}

// ForgetTV removes a TV's line and its pairing keys; the first TV left becomes the current
// one when it was: its name. The keys folder is read before anything changes, and if a key
// can't be removed the settings are put back so the same command can finish the job later.
func ForgetTV(want string) (string, error) {
	unlock, err := lockSettings()
	if err != nil {
		return "", err
	}
	defer unlock()
	c, err := beginChange()
	if err != nil {
		return "", err
	}
	s, err := c.settings()
	if err != nil {
		return "", err
	}
	names, _ := TVs(s)
	name, err := Pick(want, names, "TV")
	if err != nil {
		return "", err
	}
	if err := requireEditable(TVPrefix + name); err != nil {
		return "", err
	}
	if s.Value("BEAM_TV") == name {
		if err := requireEditable("BEAM_TV"); err != nil {
			return "", err
		}
	}
	keys, err := tvKeys(name)
	if err != nil {
		return "", err
	}
	if err := c.remove(TVPrefix+name, ""); err != nil {
		return "", err
	}
	s, err = c.settings()
	if err != nil {
		return "", err
	}
	if s.Value("BEAM_TV") == name {
		if rest, _ := TVs(s); len(rest) > 0 {
			err = c.save("BEAM_TV", rest[0])
		} else {
			err = c.remove("BEAM_TV", name)
		}
		if err != nil {
			return "", err
		}
	}
	if err := c.commit(); err != nil {
		return "", err
	}
	for _, p := range keys {
		if err := removeFile(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", Unremovable{Path: p, Err: err, Rollback: c.rollback()}
		}
	}
	return name, nil
}

// remove takes key out of the config, or the learned file when the config is read-only; and,
// when the config can be changed, out of the learned file too (only is the value it must have
// there, "" any): it's under the config, so what was learned while the config was read-only
// would come back (tvcommon's forget left such a TV set up).
func (c *change) remove(key, only string) error {
	files := []string{LearnedFile()}
	if ConfigWritable() {
		files = []string{ConfigFile(), LearnedFile()}
	}
	for _, path := range files {
		f, err := c.file(path)
		if err != nil {
			return err
		}
		d, err := f.dict()
		if err != nil {
			return err
		}
		if v, ok := d.Get(key); ok && (only == "" || v == only) {
			f.unset(key)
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
