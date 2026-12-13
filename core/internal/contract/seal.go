//go:build linux || darwin

package contract

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The seal. The tests run beam on a computer whose user has TVs, a config and a desktop of
// their own, so before every single run sealed checks that it can't reach them, and no run
// starts if it can: every folder it's told of is in the scratch home; its PATH is the
// home's bin folder, with plain tools and stand-ins; no variable leads to a desktop session;
// Beam's searches of the network are off; and every address it's given is loopback.
//
// What it can't see is an address made up by the code under test. On Linux the run is also in
// a network of its own, where the system allows one (namespace_linux.go): nothing is there
// but loopback.

// deadProxy is where the web goes, nobody being there. (Beam talks to a TV directly.)
const deadProxy = "http://127.0.0.1:9"

// folders are the variables that must name a folder in the home.
var folders = []string{"HOME", "PATH", "TMPDIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
	"XDG_RUNTIME_DIR"}

// leadsOut are variables that lead to a desktop session, or have a program run code of its own.
var leadsOut = []string{"DISPLAY", "WAYLAND_DISPLAY", "WAYLAND_SOCKET", "HYPRLAND_INSTANCE_SIGNATURE", "SWAYSOCK",
	"PULSE_SERVER", "PIPEWIRE_REMOTE", "PIPEWIRE_RUNTIME_DIR", "PULSE_RUNTIME_PATH", "SSH_AUTH_SOCK", "BASH_ENV", "ENV",
	"LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "PYTHONPATH", "PYTHONSTARTUP"}

// sealed is nil when a run in this home with these arguments and this environment can reach
// only the home and loopback.
func sealed(home string, args []string, env map[string]string) error {
	for _, name := range folders {
		if !inside(home, env[name]) || strings.Contains(env[name], ":") {
			return fmt.Errorf("%s is %q, outside the scratch home", name, env[name])
		}
	}
	for _, name := range []string{"DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"} {
		path, ok := strings.CutPrefix(env[name], "unix:path=")
		if !ok || strings.ContainsAny(path, ";,%") || !inside(home, path) {
			return fmt.Errorf("%s is %q: it may lead to the real one", name, env[name])
		}
	}
	for _, name := range leadsOut {
		if _, ok := env[name]; ok {
			return fmt.Errorf("%s is set: it leads out of the scratch home", name)
		}
	}
	if env["BEAM_NO_DISCOVERY"] != "1" {
		return fmt.Errorf("BEAM_NO_DISCOVERY is %q: beam would search the network", env["BEAM_NO_DISCOVERY"])
	}
	programs, err := os.ReadDir(env["PATH"])
	if err != nil {
		return err
	}
	for _, p := range programs {
		path, err := filepath.EvalSymlinks(filepath.Join(env["PATH"], p.Name()))
		if err != nil || path == run.self || inside(home, path) || slices.Contains(tools, p.Name()) {
			continue
		}
		return fmt.Errorf("%s on the PATH is the real one (%s)", p.Name(), path)
	}
	for name, value := range env {
		if err := onlyLoopback(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, arg := range args {
		if err := onlyLoopback(arg); err != nil {
			return err
		}
	}
	// The config, and whatever else beam keeps beside it
	return filepath.WalkDir(env["XDG_CONFIG_HOME"], func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if os.IsPermission(err) { // a test of one that can't be read
			return nil
		}
		if err == nil {
			err = onlyLoopback(string(b))
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	})
}

// inside is whether path is in home, links followed (as far as the path exists).
func inside(home, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	rest := ""
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			real = filepath.Join(real, rest)
			return real == home || strings.HasPrefix(real, home+"/")
		}
		if p == "/" {
			return false
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

var ipv4 = regexp.MustCompile(`[0-9]+(\.[0-9]+){3,}`)

// onlyLoopback is an error when text has an IP address that isn't loopback, or a name that
// would be looked up on the local network.
func onlyLoopback(text string) error {
	found := ipv4.FindAllString(text, -1)
	for _, word := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\n\r\"'=/@,;()<>[]", r) }) {
		found = append(found, word) // an IPv6 address, perhaps
		host, _, _ := strings.Cut(word, ":")
		if name, ok := strings.CutSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".local"); ok && name != "" {
			return fmt.Errorf("%s would be looked up on the local network", host)
		}
	}
	for _, f := range found {
		if ip, err := netip.ParseAddr(f); err == nil && !ip.Unmap().IsLoopback() {
			return fmt.Errorf("%s isn't a loopback address", ip)
		}
	}
	return nil
}
