package beamlog

import (
	"errors"
	"fmt"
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

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// The log for a bug report (beam logs --bundle), as tvcommon.log_bundle made it: the same
// replacements, in the same order, so a bundle says what it did whichever Beam wrote it.

// word is a character of a word, as re's \w for text.
const word = `\p{L}\p{N}_`

// between matches re where no character of class is next to it. RE2 has no look-around: the
// character on each side is in the match, and replaceWhole puts it back.
func between(class, re string) *regexp.Regexp {
	return regexp.MustCompile(`[^` + class + `](` + re + `)(?:\z|[^` + class + `])`)
}

var (
	bundleIPv4 = between(word+`.`, `(?:\p{Nd}{1,3}\.){3}\p{Nd}{1,3}`)
	// IPv6: 2+ groups of hex with colons and a "::" or 8 groups; never a MAC (that's six pairs)
	bundleIPv6 = between(word+`:.`, `(?i)(?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}(?:%[`+word+`.-]+)?`)
	bundleHost = between(word+`.-`, `[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9-]+)*\.(?:`+
		`local|lan|home|arpa|internal|localdomain|intranet|corp|box|router|domain|com|net|org|io|tv|`+
		`me|co|info|app|dev|cloud|eu|us|uk|de|fr|nl|it|es|se|no|dk|fi|ch|at|be|pl|ca|au|jp|br|in)`)
	wholeIPv4 = regexp.MustCompile(`^(?:\p{Nd}{1,3}\.){3}\p{Nd}{1,3}$`)
	// a time (12:30:45) isn't an address
	clockRe   = regexp.MustCompile(`^\p{Nd}{1,2}:\p{Nd}{2}(?::\p{Nd}{2})?$`)
	hexCharRe = regexp.MustCompile(`[0-9a-fA-F]`)
	entryRe   = regexp.MustCompile(`^(\S+) (\S+) (\S+) (\[\p{Nd}+\]) ?(.*)$`)
	// What beam web answers: the paths its log lines may name (tvcommon.WEB_ROUTES)
	webLineRe = regexp.MustCompile(`^(?:GET|POST|HEAD|PUT|DELETE|OPTIONS|PATCH|-) (?:/api/(?:app|cast|key|link|log|` +
		`media|power|scene|search|sleep|status|tvsearch|type|use|volume|youtube)|/manifest\.webmanifest|/icon\.svg|` +
		`/cast|/send|/tvs|/|\(a path\)|-) \p{Nd}{3} in `)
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
}

func (a *aliases) sub(kind string) func(string) string {
	return func(what string) string {
		key := kind + " " + py.Lower(what)
		if a.of[key] == "" {
			a.count[kind]++
			a.of[key] = fmt.Sprintf("%s%d", kind, a.count[kind])
		}
		return a.of[key]
	}
}

// ipv6 is the stand-in for an IPv6 address, "" for what isn't one: an address has "::", a hex letter or 4+ groups.
func (a *aliases) ipv6(s string) string {
	groups, _, _ := strings.Cut(s, "%")
	if clockRe.MatchString(s) || !hexCharRe.MatchString(s) ||
		!strings.Contains(s, "::") && !strings.ContainsAny(groups, "abcdefABCDEF") && strings.Count(s, ":") < 3 {
		return ""
	}
	return a.sub("ipv6-")(s)
}

// standIn is how a line has a stand-in while the rest of it is gone over: a mark no name or
// address has in it, and which of the line's stand-ins it is. So a TV called tv1 isn't taken
// for what another became (tvcommon's bundle had two TVs as one then).
var standIn = regexp.MustCompile(string(standInMark) + `[\x{F0000}-\x{FFFFD}]`)

var markRe = regexp.MustCompile(string(standInMark))

const standInMark, firstStandIn = '\uE000', 0xF0000

// replaced is a line in which what's been replaced is left alone by what comes after.
type replaced struct {
	line string
	by   []string
}

func (r *replaced) mark(as string) string {
	if len(r.by) > 0xFFFD {
		return as
	}
	r.by = append(r.by, as)
	return string([]rune{standInMark, rune(firstStandIn + len(r.by) - 1)})
}

// whole replaces each match of re (made by between) with what as gives for it, or leaves
// it, for "".
func (r *replaced) whole(re *regexp.Regexp, as func(string) string) {
	r.line = replaceWhole(re, r.line, func(s string) string {
		if to := as(s); to != "" {
			return r.mark(to)
		}
		return s
	})
}

func (r *replaced) String() string {
	return standIn.ReplaceAllStringFunc(r.line, func(s string) string { return r.by[[]rune(s)[1]-firstStandIn] })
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

// standIns are the TVs' and speakers' names and their addresses that aren't IPs, the longest
// first. A host name of one word ("receiver") has no domain for bundleHost to know it by; an
// IPv4 one is left to --keep-ips; localhost says nothing about you. None of them with a
// config that can't be read.
func standIns() (names, hosts []stand) {
	s, err := config.Settings()
	if err != nil {
		return nil, nil
	}
	tvNames, tvs := config.TVs(s)
	spkNames, spks := config.Speakers(s)
	add := func(to *[]stand, name, as string) {
		if !slices.ContainsFunc(*to, func(x stand) bool { return x.name == name }) {
			*to = append(*to, stand{name, as})
		}
	}
	var addresses []string
	for i, n := range tvNames {
		add(&names, tvs[n].Value("name"), fmt.Sprintf("tv%d", i+1))
		addresses = append(addresses, tvs[n].Value("host"))
	}
	for i, n := range spkNames {
		add(&names, n, fmt.Sprintf("speaker%d", i+1))
		addresses = append(addresses, spks[n].Value("host"))
	}
	for _, a := range addresses {
		h := py.Lower(bareHost(a))
		if h != "" && !wholeIPv4.MatchString(h) && !strings.Contains(h, ":") && h != "localhost" {
			add(&hosts, h, fmt.Sprintf("tvhost%d", len(hosts)+1))
		}
	}
	for _, l := range [][]stand{names, hosts} {
		slices.SortStableFunc(l, func(a, b stand) int {
			return utf8.RuneCountInString(b.name) - utf8.RuneCountInString(a.name)
		})
	}
	return names, hosts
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
func BundleLines(text string, keepIPs bool) []string {
	type swap struct {
		re *regexp.Regexp
		as string
	}
	var swaps []swap
	names, hosts := standIns()
	for _, n := range names {
		swaps = append(swaps, swap{between(word+`-`, regexp.QuoteMeta(n.name)), n.as})
	}
	for _, h := range hosts { // a host name in any case
		swaps = append(swaps, swap{between(word+`-`, `(?i)`+regexp.QuoteMeta(h.name)), h.as})
	}
	home := strings.TrimRight(py.PathStr(py.ExpandUser("~")), "/")
	var me *regexp.Regexp
	if u := userName(); utf8.RuneCountInString(u) > 1 {
		me = between(word+`-`, regexp.QuoteMeta(u))
	}
	known := &aliases{map[string]string{}, map[string]int{}}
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
		r := &replaced{}
		r.line = markRe.ReplaceAllStringFunc(line, r.mark) // the mark itself, if a line has it
		if me != nil {
			r.whole(me, func(string) string { return "user" })
		}
		r.whole(bundleIPv6, known.ipv6)
		if !keepIPs {
			r.whole(bundleIPv4, known.sub("ip"))
		}
		r.whole(bundleHost, known.sub("host"))
		for _, s := range swaps {
			r.whole(s.re, func(string) string { return s.as })
		}
		out = append(out, r.String())
	}
	return out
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
	lines := BundleLines(text, keepIPs)
	addresses, kept := "IP addresses", ""
	if keepIPs {
		addresses, kept = "IPv6 addresses", " (IPv4 addresses kept: --keep-ips)"
	}
	system := strings.ToUpper(runtime.GOOS[:1]) + runtime.GOOS[1:]
	goVersion, _, _ := strings.Cut(strings.TrimPrefix(runtime.Version(), "go"), " ")
	head := fmt.Sprintf("# Beam log bundle, %s\n# %s %s, Go %s\n# Messages redacted again; the home folder is ~; "+
		"your user name, %s, host names and TV and speaker names are replaced%s.\n",
		time.Now().Format("2006-01-02T15:04:05.000-0700"), system, osRelease(), goVersion, addresses, kept)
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
			return "", BundleError(out + " is Beam's own log; give another file for the bundle")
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
