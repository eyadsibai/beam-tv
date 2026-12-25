//go:build linux || darwin

package demo

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/pelletier/go-toml/v2"
)

// profile creates and owns a private settings and runtime tree. It never
// discovers the normal profile or inherits the caller's settings environment.
type profile struct {
	root          string
	identity      os.FileInfo
	mediaIdentity os.FileInfo
}

func newProfile(base string) (*profile, error) {
	root, err := os.MkdirTemp(base, "rimokon-demo-")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*profile, error) {
		return nil, errors.Join(err, os.RemoveAll(root))
	}
	if err := os.Chmod(root, 0700); err != nil {
		return fail(err)
	}
	id, err := os.Lstat(root)
	if err != nil {
		return fail(err)
	}
	p := &profile{root: root, identity: id}
	for _, dir := range []string{"home", "config", "state", "cache", "data", "runtime", "tmp", "bin", "media", "config/rimokon"} {
		path := filepath.Join(root, dir)
		if err := os.Mkdir(path, 0700); err != nil {
			return fail(err)
		}
		if err := os.Chmod(path, 0700); err != nil {
			return fail(err)
		}
	}
	p.mediaIdentity, err = os.Lstat(p.mediaDir())
	if err != nil {
		return fail(err)
	}
	return p, nil
}

func (p *profile) ownsMedia() bool {
	root, err := os.Lstat(p.root)
	if err != nil || !root.IsDir() || !os.SameFile(root, p.identity) {
		return false
	}
	media, err := os.Lstat(p.mediaDir())
	return err == nil && media.IsDir() && os.SameFile(media, p.mediaIdentity)
}

func (p *profile) mediaDir() string { return filepath.Join(p.root, "media") }

func (p *profile) writeSettings(endpoints demomode.Endpoints) error {
	settings := map[string]any{
		"default":    "demo_tv",
		"apps":       []string{"YouTube", "Netflix", "Plex"},
		"video_dirs": []string{p.mediaDir()},
		"tv": map[string]any{"demo_tv": map[string]any{
			"kind": "lg", "host": endpoints.LGTLS.Addr().String(), "speaker": "demo_speaker",
		}},
		"speaker": map[string]any{"demo_speaker": map[string]any{
			"kind": "sonos", "host": endpoints.Speaker.Addr().String(), "port": endpoints.Speaker.Port(),
		}},
		"discovery": map[string]any{"disabled": true},
		"cast":      map[string]any{"dlna_port": 0, "hwenc": "off"},
	}
	data, err := toml.Marshal(settings)
	if err != nil {
		return err
	}
	file := filepath.Join(p.root, "config", "rimokon", "config.toml")
	return os.WriteFile(file, data, 0600)
}

// environment copies only terminal/locale settings. All tool lookups and Rimokon
// profile paths point inside the privately provisioned tree. No ambient PATH,
// proxy, discovery, target or test environment is carried into a demo child.
func (p *profile) environment(parent []string) []string {
	values := map[string]string{}
	for _, kv := range parent {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch key {
		case "LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "LC_COLLATE", "LC_MESSAGES", "LC_MONETARY", "LC_NUMERIC", "LC_TIME",
			"TERM", "COLORTERM", "NO_COLOR", "COLUMNS", "LINES":
			values[key] = value
		}
	}
	for key, dir := range map[string]string{
		"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache", "XDG_DATA_HOME": "data",
		"XDG_RUNTIME_DIR": "runtime", "TMPDIR": "tmp", "PATH": "bin",
	} {
		values[key] = filepath.Join(p.root, dir)
	}
	values["BEAM_NO_DISCOVERY"] = "1"
	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	sort.Strings(env)
	return env
}

func (p *profile) Close() error {
	info, err := os.Lstat(p.root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || !os.SameFile(info, p.identity) {
		return errors.New("demo profile was replaced; refusing to remove it")
	}
	return os.RemoveAll(p.root)
}
