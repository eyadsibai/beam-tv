package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Choosing the settings files: where they are, and which of them a setting is saved in.

func home() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return "/"
}

// folder is Beam's in what the variable says, or in this one of the home folder's:
// naming.Path says by which name.
func folder(variable string, orInHome ...string) string {
	base := os.Getenv(variable)
	if base == "" {
		base = filepath.Join(append([]string{home()}, orInHome...)...)
	}
	return naming.Path(base)
}

// ConfigDir is $XDG_CONFIG_HOME/rimokon, or ~/.config/rimokon; beam there before the rename.
func ConfigDir() string { return folder("XDG_CONFIG_HOME", ".config") }

// StateDir is ~/.local/state/rimokon, or beam: what the tools learn and remember between runs.
func StateDir() string { return folder("XDG_STATE_HOME", ".local", "state") }

// ProfilePath identifies a settings or state profile by its resolved XDG
// parent. Moving the managed folder inside it doesn't change that identity.
func ProfilePath(parent string) string { return resolve(parent) }

// CacheDir is ~/.cache/rimokon, or beam: pictures, which can go at any time.
func CacheDir() string { return folder("XDG_CACHE_HOME", ".cache") }

// ConfigFile is the user settings file, config.toml in ConfigDir.
func ConfigFile() string { return filepath.Join(ConfigDir(), "config.toml") }

// LearnedFile is where what the tools learn goes when the config is read-only.
func LearnedFile() string { return filepath.Join(StateDir(), "learned") }

// settingsFiles are the two that every setting comes from, in the order they're read: the config wins.
func settingsFiles() [2]string { return [2]string{LearnedFile(), ConfigFile()} }

// target is the file a setting is saved in: the config, or the learned file when it's read-only.
func target() string {
	if ConfigWritable() {
		return ConfigFile()
	}
	return LearnedFile()
}

// ConfigWritable says whether the config can be changed. A link (from home-manager, say)
// is written through, so this asks about the file it points to and its folder.
func ConfigWritable() bool {
	f := resolve(ConfigFile())
	if inNixStore(f) || f == resolve(legacyFile()) || f == resolve(LearnedFile()) {
		return false
	}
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

func inNixStore(path string) bool {
	p := resolve(path)
	return p == "/nix/store" || strings.HasPrefix(p, "/nix/store/")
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

// writable is os.access(path, W_OK).
func writable(path string) bool { return syscall.Access(path, 2) == nil }

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func isLink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}
