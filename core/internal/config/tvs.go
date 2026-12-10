package config

import (
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// ParseTV reads "lg 192.168.1.20 mac=... sonos=..." into kind, host and the key=value fields.
func ParseTV(value string) *Dict {
	out := NewDict()
	var plain []string
	for _, word := range py.Fields(value) {
		if k, v, ok := strings.Cut(word, "="); ok {
			out.Set(k, v)
		} else {
			plain = append(plain, word)
		}
	}
	if len(plain) > 0 {
		kind := py.Lower(plain[0])
		if k, ok := TVKinds[kind]; ok {
			kind = k
		}
		out.Set("kind", kind)
	}
	if len(plain) > 1 {
		out.Set("host", plain[1])
	}
	return out
}

// FormatTV is the reverse of ParseTV.
func FormatTV(tv *Dict) string {
	kind := tv.Value("kind")
	if kind == "" {
		kind = "lg"
	}
	fields := []string{kind, tv.Value("host")}
	for _, k := range tv.Keys() {
		if k != "kind" && k != "host" && k != "name" && tv.Value(k) != "" {
			fields = append(fields, k+"="+tv.Value(k))
		}
	}
	var out []string
	for _, f := range fields {
		if f != "" {
			out = append(out, f)
		}
	}
	return strings.Join(out, " ")
}

// TVs are the TVs set up, by name, each with "name" first.
func TVs(s *Dict) (names []string, tvs map[string]*Dict) {
	tvs = map[string]*Dict{}
	for _, k := range s.Keys() {
		if IsTVKey(k) {
			name := k[len(TVPrefix):]
			tv := NewDict()
			tv.Set("name", name)
			tv.Update(ParseTV(s.Value(k)))
			names = append(names, name)
			tvs[name] = tv
		}
	}
	return names, tvs
}

// Speakers are the Sonos speakers: names in order, and each one's address.
func Speakers(s *Dict) (names []string, hosts map[string]string) {
	hosts = map[string]string{}
	for _, k := range s.Keys() {
		if strings.HasPrefix(k, SonosPrefix) && isName(k[len(SonosPrefix):]) {
			name := k[len(SonosPrefix):]
			names = append(names, name)
			hosts[name] = s.Value(k)
		}
	}
	return names, hosts
}

// Slug makes a TV or speaker name from free text: "Living Room" -> living_room.
func Slug(text, def string) string {
	var b strings.Builder
	run := false
	for _, r := range py.Lower(text) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			run = false
		} else if !run {
			b.WriteByte('_')
			run = true
		}
	}
	s := strings.Trim(b.String(), "_")
	if len(s) > 24 {
		s = s[:24]
	}
	s = strings.Trim(s, "_")
	if s == "" {
		return def
	}
	return s
}

// LookupError is tvcommon's LookupError: a name that isn't there.
type LookupError string

func (e LookupError) Error() string { return string(e) }

// Pick finds want among names by exact name, then by unique prefix.
func Pick(want string, names []string, what string) (string, error) {
	for _, n := range names {
		if n == want {
			return n, nil
		}
	}
	w := Slug(want, "")
	var starts []string
	if w != "" {
		for _, n := range names {
			if strings.HasPrefix(n, w) {
				starts = append(starts, n)
			}
		}
	}
	if len(starts) == 1 {
		return starts[0], nil
	}
	why := "several match"
	if len(starts) == 0 {
		known := strings.Join(names, ", ")
		if known == "" {
			known = "none yet; run: beam setup"
		}
		why = "known: " + known
	}
	return "", LookupError(fmt.Sprintf("no %s called %s (%s)", what, py.Repr(want), why))
}

// ResolveTV is the TV to use: want, else $BEAM_TV, else the config's BEAM_TV, else the
// first. nil when none is set up. A kind picks the only TV of that kind.
func ResolveTV(want string, s *Dict) (*Dict, error) {
	names, tvs := TVs(s)
	if want == "" {
		want = os.Getenv("BEAM_TV")
	}
	if want == "" {
		want = s.Value("BEAM_TV")
	}
	if len(names) == 0 {
		return nil, nil
	}
	if want == "" {
		return tvs[names[0]], nil
	}
	if kind, ok := TVKinds[py.Lower(want)]; ok && tvs[want] == nil {
		var of []*Dict
		for _, n := range names {
			if tvs[n].Value("kind") == kind {
				of = append(of, tvs[n])
			}
		}
		if len(of) == 1 {
			return of[0], nil
		}
	}
	name, err := Pick(want, names, "TV")
	if err != nil {
		return nil, err
	}
	return tvs[name], nil
}

// ResolveSonos is the speaker to use: want (a name or an address), else $BEAM_SONOS,
// else the TV's sonos=, else with onlyIfOne the only one. Empty strings for none.
func ResolveSonos(want string, tv *Dict, s *Dict, onlyIfOne bool) (name, host string, err error) {
	names, hosts := Speakers(s)
	if want == "" {
		want = os.Getenv("BEAM_SONOS")
	}
	if want != "" {
		if looksLikeAddress(want) {
			for _, n := range names {
				if hosts[n] == want {
					return n, want, nil
				}
			}
			return "", want, nil
		}
		n, err := Pick(want, names, "Sonos speaker")
		if err != nil {
			return "", "", err
		}
		return n, hosts[n], nil
	}
	if tv != nil {
		if linked, ok := tv.Get("sonos"); ok {
			if h, ok := hosts[linked]; ok {
				return linked, h, nil
			}
		}
	}
	if onlyIfOne && len(names) == 1 {
		return names[0], hosts[names[0]], nil
	}
	return "", "", nil
}

// looksLikeAddress is re.fullmatch(r"[\d.]+|[\w.-]+\.local", s).
func looksLikeAddress(s string) bool {
	digits := true
	for _, r := range s {
		if r != '.' && py.DigitValue(r) < 0 {
			digits = false
			break
		}
	}
	if digits && s != "" {
		return true
	}
	stem, ok := strings.CutSuffix(s, ".local")
	if !ok || stem == "" {
		return false
	}
	for _, r := range stem {
		if !(py.IsWordChar(r) || r == '.' || r == '-') {
			return false
		}
	}
	return utf8.ValidString(s)
}
