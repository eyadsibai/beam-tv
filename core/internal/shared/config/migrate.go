package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The move from the layout before Beam: ~/.config/media/config (MEDIA_*),
// ~/.config/media/scenes/, ~/.config/lgtv/{config.json,client-key,devmode-token} and
// ~/.config/samsungtv/{config.json,token}.

// oldDir is ~/.config/<name>, a tool's folder before Beam.
func oldDir(name string) string { return filepath.Join(filepath.Dir(ConfigDir()), name) }

// migratedMarker is there once the old layout has been brought over.
func migratedMarker() string { return filepath.Join(StateDir(), "migrated") }

// preparedMigration is the complete opaque config copy, staged only after
// keys, learned settings and scenes have been saved. It makes installation
// of the copy and the completion marker resumable across interruption.
func preparedMigration() string {
	return filepath.Join(ConfigDir(), ".migration-config-pending")
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func isLink(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&fs.ModeSymlink != 0
}

// NeedsMigration says whether there's a settings layout from before Beam (~/.config/media,
// lgtv or samsungtv) that hasn't been brought over yet.
func NeedsMigration() bool {
	if exists(migratedMarker()) {
		return false
	}
	return exists(preparedMigration()) || isLink(preparedMigration()) || exists(oldDir("media")) || exists(oldDir("lgtv")) || exists(oldDir("samsungtv"))
}

// savedTV is what a tool from before Beam kept in its config.json: none when it isn't there,
// or isn't an object.
func savedTV(dir string) *py.Object {
	if data, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		if v, err := py.Load(data); err == nil {
			if o := py.AsObject(v); o != nil {
				return o
			}
		}
	}
	return py.NewObject()
}

func savedField(o *py.Object, key string) string {
	if v := o.Get(key); py.Truthy(v) {
		return py.Str(v)
	}
	return ""
}

var oldSettingRe = regexp.MustCompile(`^` + space + `*#?` + space + `*(?:export` + space + `+)?(?:MEDIA_TV|MEDIA_SONOS|MEDIA_VIDEO_DIRS|CAST_HOST)=`)

// Migrate brings the old layout's settings over, once, filling in only what Beam doesn't have
// yet (a config, keys or scenes that dotfiles put in place first are kept), as
// tvcommon.migrate. The old files are copied, not removed. What it did is said on say. It
// holds the settings lock throughout, so of two commands only one does it.
func Migrate(say io.Writer) error {
	if !NeedsMigration() && !exists(preparedMigration()) && !isLink(preparedMigration()) {
		return nil
	}
	unlock, err := lockSettings()
	if err != nil {
		return err
	}
	defer unlock()
	if !NeedsMigration() { // another command just did, or left only cleanup
		return removePreparedMigration()
	}
	if _, err := os.Lstat(preparedMigration()); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return finishPreparedMigration(say)
	}
	media, lg, samsung := oldDir("media"), oldDir("lgtv"), oldDir("samsungtv")
	oldConf := filepath.Join(media, "config")
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		return err
	}
	confExists := exists(ConfigFile()) || isLink(ConfigFile())
	if _, _, err := readText(oldConf); confExists && errors.Is(err, fs.ErrPermission) {
		// Nothing is moved until all of it can be, and Beam goes on with the config there is
		fmt.Fprintf(say, "beam: can't read %s, so your settings from before Beam aren't moved yet. Before anything else, "+
			"make it readable (chmod u+r) or, if you don't need them, remove it\n", oldConf)
		return nil
	}
	oldText, oldMode, err := readText(oldConf)
	if err != nil {
		return err
	}
	managed := isLink(oldConf) && !writable(resolve(oldConf))
	copyOld := exists(oldConf) && !managed && !confExists
	oldLine, oldWhy := firstNotPlain(oldText, map[string]string{})
	oldPlain := oldText
	if oldWhy != "" {
		if !copyOld || !ConfigWritable() || opaqueSelection(linesAsRead(oldText)[oldLine:]) {
			// A managed old file or an existing new config has no safe place to
			// copy unparsed shell text. Nor may we guess the device or speaker
			// when its selector occurs in that opaque portion. Identify the
			// line to repair before changing anything.
			return NotPlain{oldConf, oldLine + 1, oldWhy}
		}
		// Only the unambiguous prefix supplies values to migration. Preserve the
		// rest in the copy for the user to edit after Beam refuses it.
		oldPlain = strings.Join(linesAsRead(oldText)[:oldLine], "\n")
	}
	old := ParseSettings(oldPlain)
	// With opaque shell and a saved Samsung device, the absence of a
	// proven explicit selector cannot safely be interpreted as the LG
	// default. Require the owner to write the intended selector out.
	if _, known := TVKinds[py.Lower(old.Value("MEDIA_TV"))]; oldWhy != "" && !known &&
		(savedField(savedTV(samsung), "host") != "" || isFile(filepath.Join(samsung, "token"))) {
		return NotPlain{oldConf, oldLine + 1, oldWhy + "; write your intended MEDIA_TV as a plain value before migrating"}
	}
	snapshot, err := ReadDispatchSettings()
	if err != nil {
		return err
	}
	current := snapshot.Environment
	var learned *changed
	if oldWhy != "" {
		// Arbitrary shell text can prevent appended assignments from taking
		// effect. Keep generated settings in the validated learned file.
		learned, err = migrationLearned()
		if err != nil {
			return err
		}
		current = ParseSettings(learned.old)
	}
	kind := "lg"
	if v := old.Value("MEDIA_TV"); v != "" {
		if k, ok := TVKinds[py.Lower(v)]; ok {
			kind = k
		}
	}
	// The keys go to the TV of that kind the config names, if it already names one
	name := kind
	if kind == "dlna" {
		name = "tv"
	}
	haveTVs := false
	for _, k := range current.Keys() {
		if IsTVKey(k) {
			haveTVs = true
			if ParseTV(current.Value(k)).Value("kind") == kind {
				name = k[len(TVPrefix):]
				break
			}
		}
	}
	dir := lg
	if kind == "samsung" {
		dir = samsung
	}
	saved := savedTV(dir)
	host := savedField(saved, "host")
	if kind == "dlna" {
		host = old.Value("CAST_HOST")
	}
	entries := NewDict()
	sonos := old.Value("MEDIA_SONOS")
	if host != "" && !haveTVs {
		tv := NewDict()
		tv.Set("kind", kind)
		tv.Set("host", host)
		tv.Set("mac", savedField(saved, "mac"))
		if sonos != "" {
			tv.Set("sonos", "sonos")
		}
		entries.Set("BEAM_TV", name)
		entries.Set(TVPrefix+name, FormatTV(tv))
	}
	if spk, _ := Speakers(current); sonos != "" && len(spk) == 0 {
		entries.Set(SonosPrefix+"sonos", sonos)
	}
	if v := old.Value("MEDIA_VIDEO_DIRS"); v != "" && !current.Has("BEAM_VIDEO_DIRS") {
		entries.Set("BEAM_VIDEO_DIRS", v)
	}

	keys := map[string][][2]string{
		"lg": {{filepath.Join(lg, "client-key"), "lg-client-key"},
			{filepath.Join(lg, "devmode-token"), "lg-devmode-token"}},
		"samsung": {{filepath.Join(samsung, "token"), "samsung-token"}}}[kind]
	for _, k := range keys {
		target := filepath.Join(KeysDir(), name+"."+k[1])
		if isFile(k[0]) && !exists(target) {
			if err := CopyPrivate(k[0], target); err != nil {
				return err
			}
		}
	}

	target := LearnedFile()
	if !confExists && !managed && ConfigWritable() {
		target = ConfigFile()
	}
	switch {
	case copyOld:
		if learned != nil {
			// Save generated entries first. A failure before preparing the
			// opaque copy leaves the old config available for a clean retry.
			if err := saveMigrationLearned(learned, entries); err != nil {
				return err
			}
			break // install the opaque copy only after scenes have been copied
		}
		// Install the plain copy without overriding a config created meanwhile.
		tmp, err := beside(ConfigFile(), withoutOldSettings(oldText), (oldMode&0o644)|0o600)
		if err != nil {
			return err
		}
		defer os.Remove(tmp)
		if err := os.Link(tmp, ConfigFile()); err != nil {
			return err
		}
	case managed && !confExists:
		for _, k := range old.Keys() { // the rest of a managed file, so nothing stops working
			if !strings.HasPrefix(k, "MEDIA_") && k != "CAST_HOST" && !entries.Has(k) {
				entries.Set(k, old.Value(k))
			}
		}
		fmt.Fprintf(say, "beam: %s is managed by another tool; move it to %s there\n"+
			"      (see `beam tvs` and %s for the new lines)\n", oldConf, ConfigFile(), LearnedFile())
	}
	if oldWhy == "" {
		err = changeHeld(func(c *change) error {
			f, err := c.file(target)
			if err != nil {
				return err
			}
			for _, k := range entries.Keys() {
				f.set(k, entries.Value(k))
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	scenes := filepath.Join(media, "scenes")
	if st, err := os.Stat(scenes); err == nil && st.IsDir() && !exists(filepath.Join(ConfigDir(), "scenes")) {
		if err := copyScenes(scenes, filepath.Join(ConfigDir(), "scenes"), say); err != nil {
			return err
		}
	}
	if learned != nil {
		// The prepared file is on the config filesystem, so it can be
		// linked into place without replacing a config created meanwhile.
		tmp, err := beside(preparedMigration(), withoutOldSettings(oldText), (oldMode&0o644)|0o600)
		if err != nil {
			return err
		}
		defer os.Remove(tmp)
		if err := os.Link(tmp, preparedMigration()); err != nil {
			return err
		}
		return finishPreparedMigration(say)
	}
	return markMigration(say)
}

// opaqueSelection reports a reference to a legacy device or speaker choice
// in shell text whose execution we cannot establish. Do not select a key
// or mark the old layout retired based on a guessed value.
var legacySelection = regexp.MustCompile(`\b(?:MEDIA_TV|CAST_HOST|MEDIA_SONOS)\b`)

func opaqueSelection(lines []string) bool {
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") && legacySelection.MatchString(line) {
			return true
		}
	}
	return false
}

func finishPreparedMigration(say io.Writer) error {
	pending := preparedMigration()
	st, err := os.Lstat(pending)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return Unsafe{Path: pending, Why: "the prepared migration copy is not a regular file"}
	}
	if !exists(ConfigFile()) && !isLink(ConfigFile()) {
		if err := os.Link(pending, ConfigFile()); err != nil {
			return err
		}
	}
	// A user may have repaired or replaced the installed config since the
	// interruption. All other migration writes already succeeded; keep it.
	if err := Readable(); err != nil {
		return err
	}
	if err := markMigration(say); err != nil {
		return err
	}
	return removePreparedMigration()
}

func removePreparedMigration() error {
	pending := preparedMigration()
	st, err := os.Lstat(pending)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return Unsafe{Path: pending, Why: "the prepared migration copy is not a regular file"}
	}
	return os.Remove(pending)
}

func markMigration(say io.Writer) error {
	marker := migratedMarker()
	tmp, err := beside(marker, "settings copied from ~/.config/media, lgtv and samsungtv\n", 0o644)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := rename(tmp, marker); err != nil {
		return err
	}
	fmt.Fprintf(say, "beam: settings are now in %s; the old ~/.config/media, lgtv and samsungtv folders "+
		"aren't used any more\n", ConfigDir())
	return nil
}

// migrationLearned is the learned source before copying a legacy config that may stop
// before its end. Its copied config will be deliberately nonplain, so the ordinary
// settings change machinery cannot be used to save the generated learned entries.
func migrationLearned() (*changed, error) {
	path := resolve(LearnedFile())
	text, mode, there, err := readFileText(path)
	if err != nil {
		return nil, err
	}
	if line, why := firstNotPlain(text, map[string]string{}); why != "" {
		return nil, NotPlain{LearnedFile(), line + 1, why}
	}
	return &changed{path: path, old: text, mode: mode, there: there, lines: textLines(text), want: map[string]*string{}}, nil
}

// saveMigrationLearned saves just the generated plain settings. It never asks the old
// config to run, preserves the learned file's other lines and mode, and refuses to
// overwrite a file that has changed since the migration worked out those settings.
func saveMigrationLearned(f *changed, entries *Dict) error {
	for _, k := range entries.Keys() {
		f.set(k, entries.Value(k))
	}
	text := f.text()
	if text == f.old {
		return nil
	}
	if !utf8.ValidString(text) {
		return NotUTF8{LearnedFile(), []byte(text)}
	}
	if line, why := firstNotPlain(text, map[string]string{}); why != "" {
		return NotPlain{LearnedFile(), line + 1, why}
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o777); err != nil {
		return err
	}
	tmp, err := beside(f.path, text, f.mode)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	now, mode, there, err := readFileText(LearnedFile())
	if err != nil || now != f.old || mode != f.mode || there != f.there || resolve(LearnedFile()) != f.path {
		return Unsafe{Path: LearnedFile(), Why: "something else changed it meanwhile; try again"}
	}
	return rename(tmp, f.path)
}

// withoutOldSettings removes obsolete assignments from the proven plain prefix of the
// old config. The rest may contain multiline values or commands; copy it unchanged apart
// from the line-ending normalization used for migrated settings.
func withoutOldSettings(text string) string {
	lines := linesAsRead(text)
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	end, why := firstNotPlain(text, map[string]string{})
	if why == "" {
		end = len(lines)
	}
	var out strings.Builder
	for i, l := range lines {
		if i < end && oldSettingRe.MatchString(l) {
			continue
		}
		out.WriteString(l + "\n")
	}
	return out.String()
}

// copyScenes copies the scenes folder, and moves the copy into place once it's whole: one that
// was cut short (a full disk) is made again. What can't be read is left out, and said once.
func copyScenes(src, dst string, say io.Writer) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".scenes.")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	var left []string
	if err := copyTree(src, tmp, &left); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	if len(left) > 0 {
		fmt.Fprintf(say, "beam: can't read %s, so it isn't copied; to keep it, copy it into %s yourself\n",
			strings.Join(left, ", "), dst)
	}
	return nil
}

// copyTree copies a folder into dst, which is there: its links as links, with the modes and
// times, as Python's shutil.copytree(symlinks=True). What can't be read is added to left.
func copyTree(src, dst string, left *[]string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		*left = append(*left, src)
		return nil
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(from)
			if err != nil {
				*left = append(*left, from)
			} else if err := os.Symlink(link, to); err != nil {
				return err
			}
		case e.IsDir():
			err := os.Mkdir(to, 0o777)
			if err == nil {
				err = copyTree(from, to, left)
			}
			if err != nil {
				return err
			}
		case e.Type().IsRegular():
			data, err := os.ReadFile(from)
			if err != nil {
				*left = append(*left, from)
				continue
			}
			err = os.WriteFile(to, data, 0o666)
			if err == nil {
				err = likeSource(from, to)
			}
			if err != nil {
				return err
			}
		}
	}
	return likeSource(src, dst)
}

// likeSource gives a copy its source's mode and time.
func likeSource(src, dst string) error {
	st, err := os.Stat(src)
	if err == nil {
		err = os.Chmod(dst, st.Mode().Perm())
	}
	if err == nil {
		err = os.Chtimes(dst, st.ModTime(), st.ModTime())
	}
	return err
}
