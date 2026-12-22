//go:build linux || darwin

package contract

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
	"github.com/pelletier/go-toml/v2"
)

// The seal, a second layer. What keeps a run from your TVs is that it has a network of its own,
// with only loopback in it (namespace_linux.go), and the suites don't run without one, but for
// GitHub's runners (namespace.go). This catches a test's mistake before it starts beam, and
// says which: every folder it's told of is in the scratch home; its PATH is the
// home's bin folder, with plain tools and stand-ins; no variable leads to a desktop session;
// Beam's searches of the network are off; no link in the home leads out of it; and every
// address it's given, in its arguments, stdin, environment or files, is loopback. Where Beam
// expects a TV or a speaker, which its own parsers are asked (safeSetting), only what's known to
// be safe is let through (safeHost): a name, or an address written another way (10.1,
// 0xc0a80101), would reach the network too.
//
// It can't be complete, and isn't meant to be. The bash beam sources the config, and a shell has
// endless ways to write a name or an address (a file it sources, eval, printf); this only reads
// the text. Nor does it see an address made up by the code under test, a bare name that's an
// argument or an answer (tv), or what a stand-in or a script runs by its whole path.

// deadProxy is where the web goes, nobody being there. (Beam talks to a TV directly.)
const deadProxy = "http://127.0.0.1:9"

// folders are the variables that must name a folder in the home.
var folders = []string{"HOME", "PATH", "TMPDIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
	"XDG_RUNTIME_DIR"}

// leadsOut are variables that lead to a desktop session, or have a program run code of its own.
var leadsOut = []string{"DISPLAY", "WAYLAND_DISPLAY", "WAYLAND_SOCKET", "SWAYSOCK",
	"PULSE_SERVER", "PIPEWIRE_REMOTE", "PIPEWIRE_RUNTIME_DIR", "PULSE_RUNTIME_PATH", "SSH_AUTH_SOCK", "BASH_ENV", "ENV",
	"LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "PYTHONPATH", "PYTHONSTARTUP"}

// buses are the variables that say where D-Bus is.
var buses = []string{"DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"}

// unseals is a script that changes what is checked here, for what it runs.
var unseals = regexp.MustCompile(`\b(?:` + sealedNames + `)\+?=`)

var sealedNameList = slices.Concat(folders, buses, leadsOut, []string{"BEAM_NO_DISCOVERY", "RIMOKON_NO_DISCOVERY", hyprland, pretendDesktop})

var sealedNames = strings.Join(sealedNameList, "|")

// The wireless screen's tests run on a pretend desktop (contract/desktop): a Hyprland whose
// instance is named sim-<n>, and the folder its state is in, which is the home's.
const (
	hyprland       = "HYPRLAND_INSTANCE_SIGNATURE"
	pretendDesktop = "SCREEN_DESKTOP"
)

// changes is a line of settings that sets, unsets or exports one of those.
var changes = regexp.MustCompile(unseals.String() + `|\b(?:unset|export|declare|typeset|readonly)\b[^\n;]*\b(?:` + sealedNames + `)\b`)

// rules are what a run may reach. The zero value, ordinary, is the seal's own: loopback alone,
// with Beam's searches of the network off. A run in a lab whose check passed (lab_linux.go)
// may search, and may be given TEST-NET-1's addresses (192.0.2.0/24) and IPv6 link-local
// ones, which are all the lab's network has. Nothing else changes for it. Only sealed makes
// those rules: from the checked *Network that Lab(t) gives its test, or after EmulatorMain
// checks the external emulator namespace. The environment alone cannot grant network access.
type rules struct{ lab, localFixture bool }

var ordinary rules

var testNet = netip.MustParsePrefix("192.0.2.0/24")

// mayHave is whether a run may be given this address.
func (r rules) mayHave(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || r.lab && (testNet.Contains(ip) || ip.Is6() && ip.IsLinkLocalUnicast())
}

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

// asRead is the environment as beam reads it: RIMOKON_X is BEAM_X, and wins.
func asRead(env map[string]string) map[string]string {
	out := maps.Clone(env)
	for name, value := range env {
		if as := naming.Variable(name); as != name {
			delete(out, name)
			out[as] = value
		}
	}
	return out
}

// sealed is nil when a run in this home with these arguments, this on stdin and this
// environment can reach only the home and loopback. The run gets the variables by both names:
// beam reads the new one's (asRead), and a script or an older beam the old one's (raw).
func sealed(home string, args []string, input string, raw map[string]string, lab *Network) error {
	env := asRead(raw)
	r := rules{lab: lab != nil && lab.checked}
	if emulatorMode {
		if err := CheckEmulatorNetwork(); err != nil {
			return fmt.Errorf("emulator network: %w", err)
		}
		r.lab = true
	}
	// Only a single fixture name is allowed, and only with a verified isolated network,
	// exactly the in-home resolver script, and the expected environment for it.
	r.localFixture = lab == nil && env["HOME"] == home && env["PATH"] == filepath.Join(home, "bin") &&
		hasFixtureResolver(home) && resolverNetwork() == nil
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
	if sig, ok := env[hyprland]; ok && !strings.HasPrefix(sig, "sim-") {
		return fmt.Errorf("%s is %q, not a stand-in's: it may lead to the real one", hyprland, sig)
	}
	if dir, ok := env[pretendDesktop]; ok && !inside(home, dir) {
		return fmt.Errorf("%s is %q, outside the scratch home", pretendDesktop, dir)
	}
	searches := func(off string) bool { return off != "1" && !(r.lab && off == "") }
	off := env["BEAM_NO_DISCOVERY"]
	if old, set := raw["BEAM_NO_DISCOVERY"]; set && !searches(off) {
		off = old
	}
	if searches(off) {
		return fmt.Errorf("BEAM_NO_DISCOVERY is %q: beam would search the network", off)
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
	for name, value := range raw { // whichever of the two names is read
		if err := cmp.Or(r.onlyLoopback(value), r.safeSetting(naming.Variable(name), value)); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, arg := range args {
		if name := unseals.FindString(arg); name != "" {
			return fmt.Errorf("it sets %s for what it runs: use With", strings.TrimRight(name, "+="))
		}
		if err := r.safeInput(arg); err != nil {
			return err
		}
	}
	if err := r.safeStdin(input); err != nil {
		return fmt.Errorf("stdin: %w", err)
	}
	return r.sealedFiles(home)
}

// sealedFiles checks what's in the home: the config, and what beam has learned and kept.
func (r rules) sealedFiles(home string) error {
	// macOS commonly exposes the scratch root through a /var symlink.
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	programs := []string{filepath.Join(home, "bin"), filepath.Join(home, "install")} // checked above, or the checkout's
	path := filepath.Join(naming.Path(filepath.Join(home, "config")), "config.toml") // the one that beam reads
	target, _ := filepath.EvalSymlinks(path)
	err := filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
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
		// TOML table and dotted keys are names, not hostnames. Check
		// parsed values below, including the target of an in-home link.
		if path == target {
			return nil
		}
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) || os.IsPermission(err) {
			return nil
		}
		if err == nil {
			err = r.safeFile(string(b))
		}
		if name := filepath.Base(path); err == nil && (name == "config" || name == "learned") { // bash sources them
			if found := changes.FindString(string(b)); found != "" {
				err = fmt.Errorf("%q changes what is checked here: use With", found)
			} else {
				err = safeSourced(string(b))
			}
		}
		if err == nil && filepath.Base(filepath.Dir(path)) == "scenes" { // beam's arguments, a command a line
			err = r.safeInput(string(b))
		}
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The active TOML may itself be a symlink within the scratch home.
	// Read its typed records even when the target has another filename.
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() && !info.IsDir() {
		return fmt.Errorf("%s is not a regular settings file", path)
	}
	settings, err := config.ReadSettings(path)
	if err != nil {
		// A malformed fixture tests refusal, but the seal is independent
		// of Beam's schema validation. Do not permit real-network values
		// just because another setting in the document was rejected.
		data, readErr := os.ReadFile(path)
		if os.IsNotExist(readErr) || os.IsPermission(readErr) {
			return nil
		}
		if readErr != nil {
			// A directory in place of config is also an unreadable fixture.
			if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
				return nil
			}
			return readErr
		}
		return r.safeMalformedTOML(data)
	}
	for _, key := range settings.Keys() {
		if slices.Contains(sealedNameList, key) {
			return fmt.Errorf("%q changes what is checked here: use With", key)
		}
		value := settings.Value(key)
		if err := r.onlyLoopback(value); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		switch {
		case config.IsTVKey(key), strings.HasPrefix(key, config.SpeakerPrefix):
			record := settings.Record(key)
			safe := r.safeHost
			if record.Value("kind") == "cec" {
				safe = r.safeAdapter
			}
			if host := record.Value("host"); host != "" {
				if err := safe(host); err != nil {
					return fmt.Errorf("%s: %w", key, err)
				}
			}
		case strings.HasPrefix(key, config.LibraryPrefix):
			if address := settings.Record(key).Value("url"); address != "" {
				if err := r.safeURL(address); err != nil {
					return fmt.Errorf("%s: %w", key, err)
				}
			}
		default:
			if err := r.safeSetting(key, value); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	return nil
}

// Remove only the named table/key prefixes before scanning malformed text.
var tomlNamedKey = regexp.MustCompile(`(?m)^[ \t]*(?:\[(?:tv|speaker|library)\.[a-z0-9_]+(?:\.extra)?\]|(?:tv|speaker|library)\.[a-z0-9_]+\.)`)

// Even if a syntax error prevents the TOML decoder from seeing the environment
// table, reject recognisable assignments to sealed names.
var malformedSealedAssignment = regexp.MustCompile(`(?m)^[ \t]*(?:environment[ \t]*\.[ \t]*)?["']?(` + sealedNames + `)["']?[ \t]*=`)

func (r rules) safeMalformedTOML(data []byte) error {
	var doc map[string]any
	parseErr := toml.Unmarshal(data, &doc)
	if parseErr == nil {
		environment, _ := doc["environment"].(map[string]any)
		for name := range environment {
			if slices.Contains(sealedNameList, name) {
				return fmt.Errorf("%q changes what is checked here: use With", name)
			}
		}
	} else if assignment := malformedSealedAssignment.FindSubmatch(data); assignment != nil {
		return fmt.Errorf("%q changes what is checked here: use With", assignment[1])
	}

	if err := r.onlyLoopback(tomlNamedKey.ReplaceAllString(string(data), "")); err != nil {
		return err
	}
	if parseErr != nil {
		// Syntax-invalid documents cannot be read by Beam; the raw scan
		// above still protects numeric addresses and local-name suffixes.
		return nil
	}
	for _, table := range []string{"tv", "speaker", "library"} {
		records, _ := doc[table].(map[string]any)
		for _, value := range records {
			record, _ := value.(map[string]any)
			if host, ok := record["host"].(string); ok && host != "" {
				safe := r.safeHost
				if record["kind"] == "cec" {
					safe = r.safeAdapter
				}
				if err := safe(host); err != nil {
					return err
				}
			}
			if address, ok := record["url"].(string); ok && address != "" {
				if err := r.safeURL(address); err != nil {
					return err
				}
			}
		}
	}
	environment, _ := doc["environment"].(map[string]any)
	for name, value := range environment {
		if text, ok := value.(string); ok {
			if err := r.safeSetting(name, text); err != nil {
				return err
			}
		}
	}
	return nil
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

// safeFile checks a file of Beam's: settings, or JSON, or neither.
func (r rules) safeFile(text string) error {
	joined := strings.Join(shellLines(text), "\n") // as bash reads it: a line that ends in \ joined, no comments
	return cmp.Or(r.onlyLoopback(text), r.safeTVs(text), r.safeJSON(text), r.safeSettings(text), r.safeSettings(joined))
}

// assignments are the settings in a file, wherever in a line they are: an array's element
// (NAME[0]=) too, by a number. Bash works out any other subscript, which may set a host
// (X[(BEAM_TV_HOST=...)]): that's no setting here, so what's in it is read as one, and
// safeSourced refuses it in what bash sources.
var assignments = regexp.MustCompile(`(?m)(?:^|[\s;&|()<>!{}])([A-Za-z_]\w*(?:\[[0-9]+\])?\+?)=((?:"(?:[^"\\]|\\.)*"|'[^']*'|\\.|[^\s;<>|&()"'\\])*)`)

// subscript is an array's element by anything but a number: X[i]=, X[$(...)]=.
var subscript = regexp.MustCompile(`[A-Za-z_]\w*\[([^\]\n]*[^0-9\]\n][^\]\n]*|)\]\+?=`)

// safeSettings checks the hosts in a file of settings, read by Beam's own parser and then, in
// case that has a fault or the bash beam (which sources the file) sees more, by a rougher look.
func (r rules) safeSettings(text string) error {
	// A $ is kept, not replaced with this process's variables: safeSetting refuses it in a host
	const dollar = "\ue000"
	text = strings.ReplaceAll(text, "$", dollar)
	read := config.ParseSettings(text)
	for _, name := range read.Keys() {
		if err := r.safeSetting(name, strings.ReplaceAll(read.Value(name), dollar, "$")); err != nil {
			return err
		}
	}
	for _, at := range assignments.FindAllStringSubmatchIndex(text, -1) {
		m := []string{text[at[0]:at[1]], text[at[2]:at[3]], text[at[4]:at[5]]}
		name, adds := strings.CutSuffix(m[1], "+")
		name, _, _ = strings.Cut(name, "[") // an element is the setting: bash's NAME is NAME[0]
		if !namesHost(name) {
			continue
		}
		if adds {
			return fmt.Errorf("%s+= adds to a host", name)
		}
		if m[2] == "" && strings.HasPrefix(text[at[5]:], "(") && assigns(text, at[2]) {
			return fmt.Errorf("%s=(...) sets a host as an array", name)
		}
		// Decode the shell quoting with the same parser, with variables still masked.
		value := config.ParseSettings(name + "=" + m[2])
		if err := r.safeSetting(name, strings.ReplaceAll(value.Value(name), dollar, "$")); err != nil {
			return err
		}
	}
	return nil
}

// assignWord is a word bash may read as an assignment: NAME=, NAME+=, NAME[...]=.
var assignWord = regexp.MustCompile(`^[A-Za-z_]\w*(\[[^\]]*\])?\+?=`)

// redirection is a redirection's operator, at the start of what's left of a line.
var redirection = regexp.MustCompile(`^(&>>?|[<>]&|>>|>\||<<<|<<-?|<>|[<>])`)

// reserved are the words after which a command, or an assignment, still starts.
var reserved = []string{"!", "{", "}", "if", "then", "else", "elif", "fi", "do", "done", "while", "until", "time", "coproc", "esac"}

// declarers take assignments as arguments, NAME=(...) among them.
var declarers = []string{"declare", "typeset", "local", "export", "readonly"}

// assigns is whether the word at i in text is where bash reads an assignment, which is where
// NAME=(...) sets an array: a simple command's first word, or after other assignments,
// redirections, a reserved word or options, or any word after declare and the like. After a
// command's name it's an argument (and the ( a syntax error), and in quotes it's a string.
func assigns(text string, i int) bool {
	inCommand, declaring, target := false, false, false
	var word strings.Builder
	var quote byte
	end := func() {
		w := word.String()
		word.Reset()
		switch {
		case w == "":
		case target: // a redirection's file
			target = false
		case declaring, inCommand:
		case assignWord.MatchString(w), slices.Contains(reserved, w), strings.HasPrefix(w, "-"):
		case slices.Contains(declarers, w):
			inCommand, declaring = true, true
		default:
			inCommand = true
		}
	}
	for j := 0; j < i; j++ {
		c := text[j]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\' && j+1 < i:
			word.WriteByte(c)
			j++
		case quote == '"':
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && word.Len() == 0:
			for j+1 < i && text[j+1] != '\n' {
				j++
			}
			continue
		case redirection.MatchString(text[j:]) && (c != '&' || strings.HasPrefix(text[j:], "&>")):
			if strings.Trim(word.String(), "0123456789") != "" { // a word before it; digits are its fd
				end()
			}
			word.Reset()
			j += len(redirection.FindString(text[j:])) - 1
			target = true
			continue
		case strings.IndexByte(" \t", c) >= 0:
			end()
			continue
		case strings.IndexByte(";&|()\n", c) >= 0:
			end()
			inCommand, declaring, target = false, false, false
			continue
		}
		word.WriteByte(c)
	}
	end()
	return quote == 0 && !target && (!inCommand || declaring)
}

// safeSourced checks a file that the bash beam sources (the config, what it learned) for
// what safeSettings doesn't read as a setting but bash would still run (#369): a name that's
// a host's anywhere but where safeSettings read it as one (for NAME in, printf -v NAME,
// read NAME, declare -n R=NAME, ${NAME:=...}), however it's quoted, and eval, and $'...',
// which could spell either. A name made of other variables' values it can't see: the
// network the tests run in is the guard for that.
func safeSourced(text string) error {
	var b strings.Builder
	for _, line := range shellLines(text) { // as bash reads them: no comments
		if m := subscript.FindString(line); m != "" {
			return fmt.Errorf("%q: bash works out the subscript, which could set a host", m)
		}
		if strings.Contains(line, "$'") {
			return fmt.Errorf("%q: $'...' could spell a host's setting", strings.TrimSpace(line))
		}
		// The names safeSettings read, left out: what's left of each is checked as a word
		at := 0
		for _, m := range assignments.FindAllStringSubmatchIndex(line, -1) {
			b.WriteString(line[at:m[2]])
			at = m[3]
		}
		b.WriteString(line[at:])
		b.WriteString("\n")
	}
	unquoted := strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(b.String())
	for _, word := range shellWord.FindAllString(unquoted, -1) {
		if word == "eval" {
			return errors.New("eval could set a host's setting")
		}
		if namesHost(word) {
			return fmt.Errorf("%s is there, but not as a setting the seal can read", word)
		}
	}
	return nil
}

var shellWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// shellLines are text's lines as bash reads them: a line that ends in \ outside single quotes
// is joined to the next, a quoted value's newlines stay in its line, and comments are left out
// (a # that starts a word, outside quotes, to the end of its line, whatever ends it).
func shellLines(text string) []string {
	var lines []string
	var line strings.Builder
	var quote byte // ' or ", or 0 outside quotes
	wordStart := true
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\' && i+1 < len(text): // outside quotes, or in double ones
			if text[i+1] == '\n' {
				i++
				continue
			}
			line.WriteByte(c)
			i++
			line.WriteByte(text[i])
			wordStart = false // an escaped ; or space ends no word
			continue
		case quote == '"':
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && wordStart:
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
			continue
		case c == '\n':
			lines = append(lines, line.String())
			line.Reset()
			wordStart = true
			continue
		}
		line.WriteByte(c)
		wordStart = quote == 0 && strings.IndexByte(" \t;&|()<>", c) >= 0
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return lines
}

// The settings that are a host and nothing else, and those that are a URL.
func isHost(name string) bool {
	return strings.HasSuffix(name, "_HOST") || name == "MEDIA_SONOS" || // MEDIA_SONOS: before Beam
		strings.HasPrefix(name, config.SonosPrefix) && name != "BEAM_SONOS_NAME" && name != "BEAM_SONOS_PORT"
}

func isURL(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, "_url") || strings.HasSuffix(low, "_proxy") && low != "no_proxy"
}

// namesHost is whether a setting can have a host in it.
func namesHost(name string) bool {
	return isHost(name) || isURL(name) || name == "BEAM_SPEAKER" || name == "BEAM_SONOS" ||
		strings.HasPrefix(name, "BEAM_LIBRARY_") ||
		strings.HasPrefix(name, config.TVPrefix) || strings.HasPrefix(name, config.SpeakerPrefix)
}

// safeSetting checks the host in a setting that has one, found as Beam finds it:
// BEAM_TV_den="lg <host> ...", BEAM_SPEAKER_den, BEAM_SPEAKER=heos:<host>, LGTV_HOST, https_proxy.
func (r rules) safeSetting(name, value string) error {
	if value == "" || !namesHost(name) {
		return nil
	}
	if strings.HasPrefix(name, config.TVPrefix) { // its MAC from a setting before it: the host is still its own
		value = macFromSetting.ReplaceAllString(value, "${1}mac=${2}")
	}
	if strings.ContainsAny(value, "$`") {
		return fmt.Errorf("%s isn't a loopback address: the shell would change it", value)
	}
	var hosts []string
	safe := r.safeHost
	var plain []string // a rougher look at the same: kind, host
	for _, word := range strings.Fields(value) {
		if !strings.Contains(word, "=") {
			plain = append(plain, word)
		}
	}
	switch {
	case isHost(name):
		hosts = []string{value}
	case isURL(name):
		return r.safeURL(value)
	case strings.HasPrefix(name, "BEAM_LIBRARY_"): // "<kind> <url> [user=<id>]"
		for i, word := range strings.Fields(value) {
			if i == 1 || strings.Contains(word, "://") {
				if err := r.safeURL(word); err != nil {
					return err
				}
			}
		}
	case name == "BEAM_SPEAKER" || name == "BEAM_SONOS": // a speaker's name, or its address
		if speaker, err := config.ResolveSpeaker(value, nil, config.NewDict(), false); err == nil && speaker != nil {
			hosts = []string{speaker.Value("host")}
		}
	default:
		parse := config.ParseTV
		if strings.HasPrefix(name, config.SpeakerPrefix) {
			parse = config.ParseSpeaker
		}
		parsed := parse(value)
		hosts = []string{parsed.Value("host")}
		if len(plain) > 1 {
			hosts = append(hosts, plain[1])
		}
		if parsed.Value("kind") == "cec" {
			safe = r.safeAdapter
		}
	}
	for _, host := range hosts {
		if host != "" {
			if err := safe(host); err != nil {
				return err
			}
		}
	}
	return nil
}

// macFromSetting is a TV line's mac=$NAME or mac=${NAME}, a word of its own: all the shell
// may change in a TV's line here.
var macFromSetting = regexp.MustCompile(`(^|\s)mac=\$(?:[A-Za-z_]\w*|\{[A-Za-z_]\w*\})(\s|$)`)

// safeURL is safeHost for a URL's host. A proxy may be written without http://.
func (r rules) safeURL(text string) error {
	if !strings.Contains(text, "://") {
		text = "http://" + text
	}
	u, err := url.Parse(text)
	if err != nil {
		return fmt.Errorf("%s isn't a URL whose host is known to be safe", text)
	}
	return r.safeHost(u.Host)
}

// safeJSON checks each host in a JSON file, or in one with a JSON value a line.
func (r rules) safeJSON(text string) error {
	for _, part := range append(strings.Split(text, "\n"), text) {
		var v any
		if json.Unmarshal([]byte(part), &v) == nil {
			if err := r.safeValue(v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r rules) safeValue(v any) error {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			if err := r.safeValue(x); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, x := range v {
			switch strings.ToLower(k) {
			case "host", "hostname", "ip", "addr", "address":
				if x != nil && x != "" {
					if err := r.safeHost(fmt.Sprint(x)); err != nil {
						return err
					}
				}
			}
			if err := r.safeValue(x); err != nil {
				return err
			}
		}
	}
	return nil
}

// safeAdapter is an error unless host is what a TV over HDMI-CEC has for one: "auto" or an
// adapter (/dev/cec0). One that begins with - is a test's: a name that looks like an option,
// which no host does.
func (r rules) safeAdapter(host string) error {
	if host == "auto" || strings.HasPrefix(host, "/dev/") || strings.HasPrefix(host, "-") {
		return nil
	}
	return r.safeHost(host)
}

// safeHost is an error unless host is a loopback address, with a port or not: written as
// Go writes one, or as the C library reads numbers (inetAton: 127.1, 2130706433).
func (r rules) safeHost(host string) error {
	if r.localFixture {
		name, port, present := strings.Cut(host, ":")
		if n, err := strconv.ParseUint(port, 10, 16); name == localFixtureName && (!present || err == nil && n > 0 && port[0] != '0') {
			return nil
		}
	}
	ip, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	if err != nil {
		var with netip.AddrPort
		with, err = netip.ParseAddrPort(host)
		ip = with.Addr()
	}
	if err != nil {
		name, port, found := strings.Cut(host, ":")
		if n, perr := strconv.ParseUint(port, 10, 16); !found || perr == nil && n > 0 && port[0] != '0' {
			if aton, ok := inetAton(name); ok {
				ip, err = aton, nil
			}
		}
	}
	if err != nil || !r.mayHave(ip) {
		return fmt.Errorf("%s isn't a loopback address", host)
	}
	return nil
}

// kindAndHost is a TV or a speaker as an argument names one: lg:<host>.
var kindAndHost = regexp.MustCompile(`(?i)(?:^|[\s"'=])(` + strings.Join(slices.Concat(slices.Collect(maps.Keys(config.TVKinds)),
	slices.Collect(maps.Keys(config.SpeakerKinds))), "|") + `):([^\s"';|&)]+)`)

// safeTVs checks the host of each TV or speaker that text names as lg:<host>: an argument, or
// a scene's line.
func (r rules) safeTVs(text string) error {
	for _, m := range kindAndHost.FindAllStringSubmatch(ascii(text), -1) {
		safe := r.safeHost
		if config.TVKinds[strings.ToLower(m[1])] == "cec" {
			safe = r.safeAdapter
		}
		if err := safe(m[2]); err != nil {
			return err
		}
	}
	return nil
}

// safeInput is onlyLoopback for what a run is told, its arguments and stdin. There a TV may be
// lg:<host>, and a number may be an address.
func (r rules) safeInput(text string) error {
	if err := cmp.Or(r.onlyLoopback(text), r.safeTVs(text)); err != nil {
		return err
	}
	for _, word := range words(ascii(text)) {
		for _, part := range strings.Split(word, ":") {
			if ip, ok := numeric(part); ok && !r.mayHave(ip) {
				return fmt.Errorf("%s is %s, which isn't a loopback address", part, ip)
			}
		}
	}
	return nil
}

// safeStdin is safeInput for what a run reads, where an answer to a question can be a host: a
// line that's only a name with a dot in it is refused. A name without one (tv) isn't: it can't
// be told from what tests do type (a command, a name, a code), so there a test has to take care.
func (r rules) safeStdin(text string) error {
	if err := r.safeInput(text); err != nil {
		return err
	}
	for _, line := range strings.FieldsFunc(ascii(text), func(r rune) bool { return r == '\n' || r == '\r' }) {
		name := strings.Trim(strings.TrimSpace(line), ".")
		if !strings.Contains(name, ".") || strings.ContainsAny(name, " \t/") || r.safeHost(name) == nil {
			continue
		}
		if ip, ok := numeric(name); !ok || !r.mayHave(ip) { // 127.0.0 is, while 127.0.0.1 is being typed
			return fmt.Errorf("%s may be a host that isn't a loopback address", name)
		}
	}
	return nil
}

// ascii is text with digits, letters and dots of other scripts and widths as a resolver may
// take them (192 in full width is 192), and without characters that don't show.
func ascii(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < 0x80:
			return r
		case py.DigitValue(r) >= 0:
			return '0' + rune(py.DigitValue(r))
		case r == '\u3002' || r == '\uff61': // full stops
			return '.'
		case r >= '\uff01' && r <= '\uff5e':
			return r - 0xfee0
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, text)
}

// numeric is the IPv4 address a system's resolver takes text for, when it isn't written as
// four decimal numbers: 10.1, 0xc0a80101, 3232235777. One that's too small to lead anywhere
// (0.0.0.0/8: a plain number, 0.5) isn't one here.
func numeric(text string) (netip.Addr, bool) {
	parts := strings.Split(strings.TrimSuffix(text, "."), ".")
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

// lgHomeScreen is an LG TV's Home screen, an app, which Beam notes as what a TV showed
// (~/.local/state/beam/lg-previous.json): its name ends as a local one's does, but nothing
// looks it up.
const lgHomeScreen = "com.webos.app.home"

func words(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("\"'=/@,;()<>[]", r)
	})
}

// onlyLoopback is an error when text has an IP address that isn't loopback, or a name that
// would be looked up on the local network.
func (r rules) onlyLoopback(text string) error {
	text = ascii(text)
	found := ipv4.FindAllString(text, -1)
	for _, word := range words(text) {
		for _, part := range strings.Split(word, ":") {
			if r.localFixture && part == localFixtureName {
				continue
			}
			name := strings.ToLower(strings.TrimSuffix(part, "."))
			for _, ending := range localNames {
				if strings.HasSuffix(name, ending) && name != ending && name != lgHomeScreen {
					return fmt.Errorf("%s would be looked up on the local network", part)
				}
			}
		}
		// An IPv6 address, perhaps, after a kind (lg:fe80::1) or not. The first that reads as one,
		// whole, is the address: the groups after its own colons (1::2 of fe80:1::2) aren't others
		for more := true; more; _, word, more = strings.Cut(word, ":") {
			found = append(found, word)
			if ip, err := netip.ParseAddr(word); err == nil && ip.Is6() {
				break
			}
		}
	}
	for _, f := range found {
		if ip, err := netip.ParseAddr(f); err == nil && !r.mayHave(ip) {
			return fmt.Errorf("%s isn't a loopback address", ip)
		}
	}
	return nil
}

// inetAton is host as the C library's inet_aton reads it, which getaddrinfo tries before it
// looks a name up: one to four numbers between dots, each decimal, 0x hex or 0 octal, the
// last filling the bytes left. Anything else (a dot at the end, 08, a number too big for its
// bytes) isn't an address to it but a name, so it's false here: never taken for loopback.
// (inet_aton takes white space and what follows after the address too; this doesn't.)
//
// It isn't netdial's reading (netdial.Literal and its inetAton), though that's the same: the
// seal stays apart from the code it checks, so a fault there can't open it too.
func inetAton(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	var all uint64
	for i, part := range parts {
		n, ok := atonPart(part)
		left := uint(8 * (4 - i)) // bits: the last number fills what's left
		if i < len(parts)-1 {
			left = 8
		}
		if !ok || n >= 1<<left {
			return netip.Addr{}, false
		}
		if i < len(parts)-1 {
			all |= n << (24 - 8*i)
		} else {
			all |= n
		}
	}
	return netip.AddrFrom4([4]byte{byte(all >> 24), byte(all >> 16), byte(all >> 8), byte(all)}), true
}

// atonPart is one of inet_aton's numbers: 0x (or 0X) and hex digits, 0 and octal ones, or
// decimal; at least one digit, and nothing else.
func atonPart(s string) (uint64, bool) {
	base, digits := uint64(10), s
	switch {
	case len(s) >= 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X'):
		base, digits = 16, s[2:]
	case len(s) >= 1 && s[0] == '0':
		base, digits = 8, s // "0" alone is octal 0
	}
	if digits == "" {
		return 0, false
	}
	var n uint64
	for _, c := range []byte(digits) {
		var d uint64
		switch {
		case c >= '0' && c <= '9':
			d = uint64(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint64(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint64(c-'A') + 10
		default:
			return 0, false
		}
		if d >= base {
			return 0, false
		}
		n = n*base + d
		if n > 1<<32 { // too big for any part: stop before it can wrap
			return 0, false
		}
	}
	return n, true
}
