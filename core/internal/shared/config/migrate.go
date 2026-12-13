package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The move from the layout before Beam: ~/.config/media/config (MEDIA_*),
// ~/.config/media/scenes/, ~/.config/lgtv/{config.json,client-key,devmode-token} and
// ~/.config/samsungtv/{config.json,token}.

// oldDir is ~/.config/<name>, a tool's folder before Beam.
func oldDir(name string) string { return filepath.Join(filepath.Dir(ConfigDir()), name) }

// migratedMarker is there once the old layout has been brought over.
func migratedMarker() string { return filepath.Join(StateDir(), "migrated") }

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
	return exists(oldDir("media")) || exists(oldDir("lgtv")) || exists(oldDir("samsungtv"))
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
	if !NeedsMigration() {
		return nil
	}
	unlock, err := lockSettings()
	if err != nil {
		return err
	}
	defer unlock()
	if !NeedsMigration() { // another command just did
		return nil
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
	old, err := ReadSettings(oldConf)
	if err != nil {
		return err
	}
	current, err := ReadSettings(LearnedFile())
	if err != nil {
		return err
	}
	conf, err := ReadSettings(ConfigFile())
	if err != nil {
		return err
	}
	current.Update(conf)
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

	managed := isLink(oldConf) && !writable(resolve(oldConf))
	target := LearnedFile()
	if !confExists && !managed && ConfigWritable() {
		target = ConfigFile()
	}
	switch {
	case exists(oldConf) && !managed && !confExists:
		// Keep the user's comments and other settings; the old TV lines become the new ones
		text, _, err := readText(oldConf)
		if err != nil {
			return err
		}
		if err := os.WriteFile(ConfigFile(), []byte(withoutOldSettings(text)), 0o666); err != nil {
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
	save := func(target string) error {
		return changeHeld(func(c *change) error {
			f, err := c.file(target)
			for _, k := range entries.Keys() {
				if err == nil {
					f.set(k, entries.Value(k))
				}
			}
			return err
		})
	}
	err = save(target)
	if unsafe := (Unsafe{}); errors.As(err, &unsafe) { // beside shell code it can't go into safely
		err = save(LearnedFile())
	}
	if err != nil {
		return err
	}

	scenes := filepath.Join(media, "scenes")
	if st, err := os.Stat(scenes); err == nil && st.IsDir() && !exists(filepath.Join(ConfigDir(), "scenes")) {
		if err := copyScenes(scenes, filepath.Join(ConfigDir(), "scenes"), say); err != nil {
			return err
		}
	}
	if err := os.WriteFile(migratedMarker(), []byte("settings copied from ~/.config/media, lgtv and samsungtv\n"), 0o666); err != nil {
		return err
	}
	fmt.Fprintf(say, "beam: settings are now in %s; the old ~/.config/media, lgtv and samsungtv folders "+
		"aren't used any more\n", ConfigDir())
	return nil
}

// withoutOldSettings is an old config's text without the lines that set what Beam has its own
// settings for. One that can't go without breaking the shell code it's part of (a value over
// two lines, the only line of a branch) stays.
func withoutOldSettings(text string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	f := &changed{old: text}
	for i, l := range py.SplitLines(text) {
		f.lines = append(f.lines, line{l, i})
	}
	all, plain := slices.Clone(f.lines), f.plain()
	without := func(i int) string {
		var b strings.Builder
		for _, l := range f.lines {
			if l.was != i {
				b.WriteString(l.text + "\n")
			}
		}
		return b.String()
	}
	for i, l := range all {
		if !oldSettingRe.MatchString(l.text) {
			continue
		}
		_, _, own := plainLine(l.text)
		if plain || own && f.notACommand(all, []int{i}, false) < 0 && parses(without(i)) {
			f.lines = slices.DeleteFunc(f.lines, func(l line) bool { return l.was == i })
		}
	}
	return without(-1)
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
