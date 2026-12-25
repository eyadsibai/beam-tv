package rimokonlog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/version"
)

// The log for a bug report (beam logs --bundle): tvcommon.log_bundle's replacements, and what it
// missed (docs/go-redesign.md, "The settings and the log").

// word is a character of a word, as re's \w for text.
const word = `\p{L}\p{N}_`

// between matches re where no character of class is next to it, but for the full stop of a
// sentence. RE2 has no look-around: the character on each side is in the match, and replaceWhole
// puts it back.
func between(class, re string) *regexp.Regexp {
	return regexp.MustCompile(`[^` + class + `](` + re + `)\.*(?:\z|[^` + class + `])`)
}

var (
	bundleIPv4 = between(word+`.`, `(?:\p{Nd}{1,3}\.){3}\p{Nd}{1,3}`)
	// IPv6: 2+ groups of hex with colons and a "::" or 8 groups; never a MAC (that's six pairs)
	bundleIPv6 = between(word+`:.`, `(?i)(?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}(?:%[`+word+`.-]+)?`)
	bundleHost = between(word+`.-`, `(?i)[a-z0-9_](?:[a-z0-9_-]*[a-z0-9_])?(?:\.[a-z0-9_-]+)*\.(?:`+
		`local|lan|home|arpa|internal|localdomain|intranet|corp|box|router|domain|com|net|org|io|tv|`+
		`me|co|info|app|dev|cloud|eu|us|uk|de|fr|nl|it|es|se|no|dk|fi|ch|at|be|pl|ca|au|jp|br|in)`)
	// a MAC with spaces (Redact has the others), and the TV or speaker a setting is named after
	spacedMAC     = between(word, `[0-9A-Fa-f]{2}(?: [0-9A-Fa-f]{2}){5}`)
	setting       = regexp.MustCompile(`BEAM_(TV|SPEAKER|SONOS)_([a-z0-9_]+)`)
	nativeComment = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*\[?(tv|speaker)\.["']?([a-z0-9_]+)["']?[.\]]`)
	wholeIPv4     = regexp.MustCompile(`^(?:\p{Nd}{1,3}\.){3}\p{Nd}{1,3}$`)
	// a time (12:30:45) isn't an address
	clockRe   = regexp.MustCompile(`^\p{Nd}{1,2}:\p{Nd}{2}(?::\p{Nd}{2})?$`)
	hexCharRe = regexp.MustCompile(`[0-9a-fA-F]`)
	entryRe   = regexp.MustCompile(`^(\S+) (\S+) (\S+) (\[\p{Nd}+\]) ?(.*)$`)
	// What beam web answers: the paths its log lines may name (internal/web's routes)
	webLineRe = regexp.MustCompile(`^(?:GET|POST|HEAD|PUT|DELETE|OPTIONS|PATCH|-) (?:/api/(?:app|cast|inputs|key|link|log|` +
		`media|move|power|present|scene|search|show|sleep|status|tvsearch|type|use|volume|youtube)|/manifest\.webmanifest|/icon\.svg|/fonts/(?:latin-500|latin-800|arabic)|` +
		`/guest(?:/owner|/api/(?:key|media|status|volume))?|/cast|/send|/tvs|/|\(a path\)|-) \p{Nd}{3} in `)
)

// replaceWhole replaces each match of re (made by between) in s with what by gives for it.
func replaceWhole(re *regexp.Regexp, s string, by func(string) string) string {
	s = " " + s // a character before the first one, for the one between wants there
	var out strings.Builder
	done, from := 1, 0 // what's written out, and where the next search starts: one character before it
	for {
		m := re.FindStringSubmatchIndex(s[from:])
		if m == nil {
			return out.String() + s[done:]
		}
		start, end := from+m[2], from+m[3]
		out.WriteString(s[done:start] + by(s[start:end]))
		_, n := utf8.DecodeLastRuneInString(s[:end])
		done, from = end, end-n
	}
}

// aliases are the stand-ins a bundle uses: ip1, ip2, host1, the same one each time.
type aliases struct {
	of    map[string]string
	count map[string]int
	taken map[string]bool // your own names, in lower case: none of them is a stand-in
}

// next is the next stand-in of a kind. Names are replaced one after another, so one that's
// also a name of yours would be replaced again: two TVs, one called tv1, would be one.
func (a *aliases) next(kind string) string {
	for {
		a.count[kind]++
		if as := fmt.Sprintf("%s%d", kind, a.count[kind]); !a.taken[as] {
			return as
		}
	}
}

func (a *aliases) sub(kind string) func(string) string {
	return func(what string) string {
		key := kind + " " + py.Lower(what)
		if a.of[key] == "" {
			a.of[key] = a.next(kind)
		}
		return a.of[key]
	}
}

// ipv6 is the stand-in for an IPv6 address, and what isn't one as it was: an address has
// "::", a hex letter or 4+ groups.
func (a *aliases) ipv6(s string) string {
	groups, _, _ := strings.Cut(s, "%")
	if clockRe.MatchString(s) || !hexCharRe.MatchString(s) ||
		!strings.Contains(s, "::") && !strings.ContainsAny(groups, "abcdefABCDEF") && strings.Count(s, ":") < 3 {
		return s
	}
	return a.sub("ipv6-")(s)
}

// bareHost is a configured address without its port: "receiver:8080" is "receiver".
func bareHost(h string) string {
	h = py.Strip(h)
	if rest, ok := strings.CutPrefix(h, "["); ok {
		h, _, _ = strings.Cut(rest, "]")
	} else if strings.Count(h, ":") == 1 {
		h, _, _ = strings.Cut(h, ":")
	}
	return h
}

// stand is a name of yours (a TV's, a speaker's, a host's) and what the bundle has for it.
type stand struct{ name, as string }

// Name scans are best effort. Accept regular files (including linked files),
// but do not wait for a writer when a settings path is a FIFO.
func settingNames(path string, pattern *regexp.Regexp) [][]string {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	text, _ := io.ReadAll(f)
	return pattern.FindAllStringSubmatch(string(text), -1)
}

// standIns are the TVs' and speakers' names and their addresses that aren't IPs, the longest
// first. A host name of one word ("receiver") has no domain for bundleHost to know it by; an
// IPv4 one is left to --keep-ips; localhost says nothing about you. Report why
// when the settings can't be read, even if some names can still be replaced.
// known is for the rest of the stand-ins.
func standIns() (names, hosts []stand, known *aliases, err error) {
	known = &aliases{map[string]string{}, map[string]int{}, map[string]bool{}}
	s, err := config.Settings()
	var historicalNames [][]string
	if err != nil {
		var legacy config.LegacyConfig
		if !errors.As(err, &legacy) {
			return nil, nil, known, err
		}
		// While migration is pending (#621), users may need a bundle even
		// when conversion fails. Scan names only, without using any old values.
		historicalNames = settingNames(config.LegacyFile(), setting)
		s = config.NewDict()
	} else {
		historicalNames = settingNames(config.ConfigFile(), nativeComment)
	}
	tvNames, tvs := config.TVs(s)
	spkNames, spks := config.Speakers(s)
	add := func(to *[]stand, name, kind string) {
		known.taken[py.Lower(name)] = true
		*to = append(*to, stand{name, kind})
	}
	// Old log entries can still name a device now commented out. Collect
	// only its name, never values from a commented setting.
	for _, m := range append(settingNames(config.LearnedFile(), setting), historicalNames...) {
		if strings.EqualFold(m[1], "tv") && tvs[m[2]] == nil && !known.taken[m[2]] {
			add(&names, m[2], "tv")
		} else if !strings.EqualFold(m[1], "tv") && spks[m[2]] == nil && !known.taken[m[2]] {
			add(&names, m[2], "speaker")
		}
	}
	var addresses []string
	for _, n := range tvNames {
		add(&names, tvs[n].Value("name"), "tv")
		addresses = append(addresses, tvs[n].Value("host"))
	}
	for _, n := range spkNames {
		add(&names, n, "speaker")
		addresses = append(addresses, spks[n].Value("host"))
	}
	for _, a := range addresses {
		h := py.Lower(bareHost(a))
		if h != "" && !wholeIPv4.MatchString(h) && !strings.Contains(h, ":") && h != "localhost" &&
			!slices.Contains(hosts, stand{h, "tvhost"}) {
			add(&hosts, h, "tvhost")
		}
	}
	for _, l := range [][]stand{names, hosts} { // once all the names are known
		for i := range l {
			l[i].as = known.next(l[i].as)
		}
	}
	for _, l := range [][]stand{names, hosts} {
		slices.SortStableFunc(l, func(a, b stand) int {
			return utf8.RuneCountInString(b.name) - utf8.RuneCountInString(a.name)
		})
	}
	return names, hosts, known, err
}

// userName is whoever runs this, as Python's getpass.getuser finds it.
func userName() string {
	for _, v := range []string{"LOGNAME", "USER", "LNAME", "USERNAME"} {
		if u := os.Getenv(v); u != "" {
			return u
		}
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// BundleLines is the log's text with each message redacted again (a line may be from before
// a rule), the home folder as ~, and your user name, IP addresses (but the IPv4 ones, with
// keepIPs), host names and the names of your TVs and speakers replaced (ip1, host1, tv1, ...).
//
// An error is why the settings couldn't be read: some names may still be in the lines.
func BundleLines(text string, keepIPs bool) ([]string, error) {
	type swap struct {
		re *regexp.Regexp
		as string
	}
	var swaps []swap
	names, hosts, known, err := standIns()
	for _, h := range hosts { // in any case, and before the names: one may have a name in it
		swaps = append(swaps, swap{between(word+`-`, `(?i)`+regexp.QuoteMeta(h.name)), h.as})
	}
	called := map[string]string{}
	for _, n := range names {
		swaps = append(swaps, swap{between(word+`-`, regexp.QuoteMeta(n.name)), n.as})
		called[n.name] = n.as
	}
	inSetting := func(s string) string {
		m := setting.FindStringSubmatch(s)
		as := called[m[2]]
		if as == "" { // gone from the config since, or it can't be read
			kind := "speaker"
			if m[1] == "TV" {
				kind = "tv"
			}
			as = known.sub(kind)(m[2])
		}
		return "BEAM_" + m[1] + "_" + as
	}
	home := strings.TrimRight(py.PathStr(py.ExpandUser("~")), "/")
	var me *regexp.Regexp
	you := "user"
	if u := userName(); utf8.RuneCountInString(u) > 1 {
		me = between(word+`-`, regexp.QuoteMeta(u))
		if known.taken[you] {
			you = known.next(you)
		}
	}
	var out []string
	for _, raw := range py.SplitLines(text) {
		line := ""
		if m := entryRe.FindStringSubmatch(raw); m != nil {
			msg, kept := m[5], ""
			if m[2] == "web" { // a request's path, which the web wrote from a fixed set, is kept
				kept = webLineRe.FindString(msg)
			}
			line = strings.Join(m[1:5], " ") + " " + kept + Redact(msg[len(kept):])
		} else {
			line = Redact(raw)
		}
		if home != "" {
			line = strings.ReplaceAll(line, home, "~")
		}
		if me != nil {
			line = replaceWhole(me, line, func(string) string { return you })
		}
		line = replaceWhole(spacedMAC, line, func(string) string { return "the MAC" })
		line = replaceWhole(bundleIPv6, line, known.ipv6)
		if !keepIPs {
			line = replaceWhole(bundleIPv4, line, known.sub("ip"))
		}
		line = replaceWhole(bundleHost, line, known.sub("host"))
		for _, s := range swaps {
			line = replaceWhole(s.re, line, func(string) string { return s.as })
		}
		out = append(out, setting.ReplaceAllStringFunc(line, inSetting))
	}
	return out, err
}

// BundleError is why a bundle wasn't written, for people.
type BundleError string

func (e BundleError) Error() string { return string(e) }

// Bundle writes the log, both files, as BundleLines has it, to the file out (""
// ~/beam-log-<time>.txt), which only you can read: its path.
func Bundle(out string, keepIPs bool) (string, error) {
	text := ""
	for _, p := range []string{Path() + ".1", Path()} {
		if b, err := os.ReadFile(p); err == nil {
			text += py.DecodeReplace(b)
		}
	}
	lines, unread := BundleLines(text, keepIPs)
	addresses, kept := "IP addresses", ""
	if keepIPs {
		addresses, kept = "IPv6 addresses", " (IPv4 addresses kept: --keep-ips)"
	}
	system := strings.ToUpper(runtime.GOOS[:1]) + runtime.GOOS[1:]
	goVersion, _, _ := strings.Cut(strings.TrimPrefix(runtime.Version(), "go"), " ")
	head := fmt.Sprintf("# Rimokon log bundle, %s\n# %s %s, Go %s\n# Rimokon version: %s\n# Messages redacted again; the home folder is ~; "+
		"your user name, %s, host names and TV and speaker names are replaced%s.\n",
		time.Now().Format("2006-01-02T15:04:05.000-0700"), system, osRelease(), goVersion, version.Current(), addresses, kept)
	var legacy config.LegacyConfig
	if errors.As(unread, &legacy) {
		head += "# The old settings have not been converted: TV and speaker names found in the old settings or learned file are replaced; other names and host names of one word may remain\n"
	} else if unread != nil {
		head += "# The settings couldn't be read: the names of TVs and speakers, and host names of one word, are NOT replaced\n"
	}
	if out == "" {
		out = filepath.Join(py.ExpandUser("~"), "beam-log-"+time.Now().Format("20060102-150405")+".txt")
	} else {
		out = py.PathStr(py.ExpandUser(out))
	}
	st, err := os.Stat(out)
	if err == nil && st.IsDir() {
		return "", BundleError(out + " is a folder; give a file name")
	}
	if dir, err := os.Stat(filepath.Dir(out)); err != nil || !dir.IsDir() {
		return "", BundleError(fmt.Sprintf("no folder %s to write the bundle in", filepath.Dir(out)))
	}
	for _, own := range []string{Path(), Path() + ".1"} { // truncating would empty it
		if o, oerr := os.Stat(own); err == nil && oerr == nil && os.SameFile(st, o) {
			return "", BundleError(out + " is Rimokon's own log; give another file for the bundle")
		}
	}
	if len(lines) > 0 {
		head += strings.Join(lines, "\n") + "\n"
	}
	if err := writeBundle(out, head); err != nil {
		why := err.Error()
		var errno syscall.Errno
		if errors.As(err, &errno) {
			why = py.Strerror(errno)
		}
		return "", BundleError(fmt.Sprintf("can't write the bundle to %s: %s", out, why))
	}
	return out, nil
}

func writeBundle(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil { // one already there keeps its mode otherwise
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		return err
	}
	return f.Close()
}
