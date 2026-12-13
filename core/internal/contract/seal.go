//go:build linux || darwin

package contract

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// The seal. The tests run beam on a computer whose user has TVs, a config and a desktop of
// their own, so before every single run sealed checks that it can't reach them, and no run
// starts if it can: every folder it's told of is in the scratch home; its PATH is the
// home's bin folder, with plain tools and stand-ins; no variable leads to a desktop session;
// Beam's searches of the network are off; no link in the home leads out of it; and every
// address it's given, in its arguments, stdin, environment or files, is loopback. Where Beam
// expects a TV or a speaker only what's known to be safe is let through (safeHost): a name, or
// an address written another way (10.1, 0xc0a80101), would reach the network too.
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

// buses are the variables that say where D-Bus is.
var buses = []string{"DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"}

// unseals is a script that changes what is checked here, for what it runs.
var unseals = regexp.MustCompile(`\b(` + strings.Join(slices.Concat(folders, buses, leadsOut, []string{"BEAM_NO_DISCOVERY"}), "|") + `)\+?=`)

// realTools is where each of the plain tools really is.
var realTools = sync.OnceValue(func() map[string]string {
	at := map[string]string{}
	for _, tool := range tools {
		if path, err := exec.LookPath(tool); err == nil {
			at[tool], _ = filepath.EvalSymlinks(path)
		}
	}
	return at
})

// sealed is nil when a run in this home with these arguments, this on stdin and this
// environment can reach only the home and loopback.
func sealed(home string, args []string, input string, env map[string]string) error {
	for _, name := range folders {
		if !inside(home, env[name]) || strings.Contains(env[name], ":") {
			return fmt.Errorf("%s is %q, outside the scratch home", name, env[name])
		}
	}
	for _, name := range buses {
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
		if err != nil || path == run.self || inside(home, path) || path == realTools()[p.Name()] {
			continue
		}
		return fmt.Errorf("%s on the PATH is %s, neither the plain tool of that name nor a stand-in", p.Name(), path)
	}
	for name, value := range env {
		if err := cmp.Or(onlyLoopback(value), safeSetting(name, value)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, arg := range args {
		if name := unseals.FindString(arg); name != "" {
			return fmt.Errorf("it sets %s for what it runs: use With", strings.TrimRight(name, "+="))
		}
		if err := safeInput(arg); err != nil {
			return err
		}
	}
	if err := safeInput(input); err != nil {
		return fmt.Errorf("stdin: %w", err)
	}
	return sealedFiles(home)
}

// sealedFiles checks what's in the home: the config, and what beam has learned and kept.
func sealedFiles(home string) error {
	programs := []string{filepath.Join(home, "bin"), filepath.Join(home, "install")} // checked above, or the checkout's
	return filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		switch {
		case os.IsNotExist(err) || os.IsPermission(err): // gone since, or a test of one that can't be read
			return nil
		case err != nil:
			return err
		case slices.Contains(programs, path):
			return filepath.SkipDir
		case d.Type()&os.ModeSymlink != 0:
			// One to elsewhere in the home is fine: what's there is looked at as well
			if !inside(home, path) || slices.ContainsFunc(programs, func(dir string) bool { return inside(dir, path) }) {
				return fmt.Errorf("%s is a link that leads out of the scratch home", path)
			}
			return nil
		case !d.Type().IsRegular():
			return nil
		}
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) || os.IsPermission(err) {
			return nil
		}
		if err == nil {
			err = cmp.Or(onlyLoopback(string(b)), safeTVs(string(b)))
		}
		if err == nil {
			for _, m := range hostLines.FindAllStringSubmatch(string(b), -1) {
				if err = safeSetting(m[1], strings.Trim(m[2], `"'`)); err != nil {
					break
				}
			}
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

// hostLines are the lines of a config, or of what beam has learned, that can name a TV or a speaker.
var hostLines = regexp.MustCompile(`(?m)(?:^|[\s;])(BEAM_(?:TV|SPEAKER|SONOS)_[^\s=]*|\w*_HOST)=("[^"]*"|'[^']*'|[^\s;]*)`)

// safeSetting checks the host in a setting that has one: BEAM_TV_den="lg <host> ...",
// BEAM_SPEAKER_den, BEAM_SONOS_den, LGTV_HOST.
func safeSetting(name, value string) error {
	host := ""
	if words := strings.Fields(value); strings.HasSuffix(name, "_HOST") || strings.HasPrefix(name, "BEAM_SONOS_") {
		host = value
	} else if (strings.HasPrefix(name, "BEAM_TV_") || strings.HasPrefix(name, "BEAM_SPEAKER_")) && len(words) > 1 {
		host = words[1]
		if config.TVKinds[strings.ToLower(words[0])] == "cec" {
			host = "" // an adapter's name, whatever it is: it only goes to cec-client, a stand-in here
		}
	}
	if host == "" {
		return nil
	}
	return safeHost(host)
}

// safeHost is an error unless host is a loopback address, with a port or not, "auto" or an
// adapter (/dev/cec0).
func safeHost(host string) error {
	if host == "auto" || strings.HasPrefix(host, "/dev/") {
		return nil
	}
	ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	if err != nil {
		var with netip.AddrPort
		with, err = netip.ParseAddrPort(host)
		ip = with.Addr()
	}
	if err != nil || !ip.Unmap().IsLoopback() {
		return fmt.Errorf("%s isn't a loopback address, auto or an adapter", host)
	}
	return nil
}

// kindAndHost is a TV or a speaker as an argument names one: lg:<host>.
var kindAndHost = regexp.MustCompile(`(?i)(?:^|[\s"'=])(?:` + strings.Join(slices.Concat(slices.Collect(maps.Keys(config.TVKinds)),
	slices.Collect(maps.Keys(config.SpeakerKinds))), "|") + `):([^\s"';|&)]+)`)

// safeTVs checks the host of each TV or speaker that text names as lg:<host>: an argument, or
// a scene's line.
func safeTVs(text string) error {
	for _, m := range kindAndHost.FindAllStringSubmatch(text, -1) {
		if err := safeHost(m[1]); err != nil {
			return err
		}
	}
	return nil
}

// safeInput is onlyLoopback for what a run is told, its arguments and stdin. There a TV may be
// lg:<host>, and a number may be an address.
func safeInput(text string) error {
	if err := cmp.Or(onlyLoopback(text), safeTVs(text)); err != nil {
		return err
	}
	for _, word := range words(text) {
		for _, part := range strings.Split(word, ":") {
			if ip, ok := numeric(part); ok && !ip.IsLoopback() {
				return fmt.Errorf("%s is %s, which isn't a loopback address", part, ip)
			}
		}
	}
	return nil
}

// numeric is the IPv4 address a system's resolver takes text for, when it isn't written as
// four decimal numbers: 10.1, 0xc0a80101, 3232235777. One that's too small to lead anywhere
// (0.0.0.0/8: a plain number, 0.5) isn't one here.
func numeric(text string) (netip.Addr, bool) {
	parts := strings.Split(text, ".")
	if len(parts) > 4 || strings.Contains(text, "_") {
		return netip.Addr{}, false
	}
	var all uint64
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 0, 32) // 0x and 0 as the resolver has them
		left := 8 * (4 - i)                      // bits: the last number fills what's left
		if i < len(parts)-1 {
			left = 8
		}
		if err != nil || n >= 1<<left {
			return netip.Addr{}, false
		}
		if i < len(parts)-1 {
			all |= n << (24 - 8*i)
		} else {
			all |= n
		}
	}
	ip := netip.AddrFrom4([4]byte{byte(all >> 24), byte(all >> 16), byte(all >> 8), byte(all)})
	return ip, all>>24 != 0
}

// localNames are the endings of names that a local network's own name service answers for.
var localNames = []string{".local", ".lan", ".home", ".internal", ".localdomain", ".home.arpa", ".box"}

func words(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\n\r\"'=/@,;()<>[]", r) })
}

// onlyLoopback is an error when text has an IP address that isn't loopback, or a name that
// would be looked up on the local network.
func onlyLoopback(text string) error {
	found := ipv4.FindAllString(text, -1)
	for _, word := range words(text) {
		for _, part := range strings.Split(word, ":") {
			name := strings.ToLower(strings.TrimSuffix(part, "."))
			for _, ending := range localNames {
				if strings.HasSuffix(name, ending) && name != ending {
					return fmt.Errorf("%s would be looked up on the local network", part)
				}
			}
		}
		// An IPv6 address, perhaps, after a kind (lg:fe80::1) or not
		for more := true; more; _, word, more = strings.Cut(word, ":") {
			found = append(found, word)
		}
	}
	for _, f := range found {
		if ip, err := netip.ParseAddr(f); err == nil && !ip.Unmap().IsLoopback() {
			return fmt.Errorf("%s isn't a loopback address", ip)
		}
	}
	return nil
}
