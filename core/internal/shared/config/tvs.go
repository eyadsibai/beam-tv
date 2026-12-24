package config

import (
	"fmt"
	"net/netip"
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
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
		kind = DefaultKind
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

// formatLearned is FormatTV for the learned file. A TV whose kind nobody has given says none there either:
// its address is a field then, as the first plain word is the kind.
func formatLearned(tv *Dict) string {
	if tv.Value("kind") != "" && !tv.kindTaken {
		return FormatTV(tv)
	}
	var out []string
	for _, k := range tv.Keys() {
		if k != "kind" && k != "name" && tv.Value(k) != "" {
			out = append(out, k+"="+tv.Value(k))
		}
	}
	return strings.Join(out, " ")
}

// TVs are the TVs set up, by name, each with "name" first. One with an address and no kind, as
// only a file written by hand has, is an LG at that address (KindTaken). One with neither stays
// without a kind: like no TV at all, it's the LG that's found.
func TVs(s *Dict) (names []string, tvs map[string]*Dict) {
	tvs = map[string]*Dict{}
	for _, k := range s.Keys() {
		if IsTVKey(k) {
			name := k[len(TVPrefix):]
			tv := NewDict()
			tv.Set("name", name)
			tv.Update(s.Record(k))
			if tv.Value("kind") == "" && tv.Value("host") != "" {
				tv.Set("kind", DefaultKind)
				tv.kindTaken = true
			}
			names = append(names, name)
			tvs[name] = tv
		}
	}
	return names, tvs
}

// ParseSpeaker reads "heos 192.168.1.41 pid=5" into kind, host and fields; a bare
// address is a Sonos.
func ParseSpeaker(value string) *Dict {
	words := py.Fields(value)
	if len(words) == 1 && !strings.Contains(words[0], "=") {
		if _, ok := SpeakerKinds[py.Lower(words[0])]; !ok {
			out := NewDict()
			out.Set("kind", DefaultSpeakerKind)
			out.Set("host", words[0])
			return out
		}
	}
	spk := ParseTV(value)
	kind := spk.Value("kind")
	if k, ok := SpeakerKinds[kind]; ok {
		kind = k
	}
	spk.Set("kind", kind) // "" when there's none, as Python's spk.get("kind", "")
	return spk
}

// Speakers are every speaker, by name, each with "name" first: BEAM_SONOS_<name>=<address>
// (a Sonos) and BEAM_SPEAKER_<name>="<kind> <address> ...". When both name the same
// speaker, BEAM_SPEAKER_ wins, in the place the first one took.
func Speakers(s *Dict) (names []string, spk map[string]*Dict) {
	spk = map[string]*Dict{}
	for _, prefix := range []string{SonosPrefix, SpeakerPrefix} {
		for _, k := range s.Keys() {
			name, ok := strings.CutPrefix(k, prefix)
			if !ok || !isName(name) {
				continue
			}
			d := NewDict()
			d.Set("name", name)
			if prefix == SonosPrefix {
				d.Set("kind", "sonos")
				d.Set("host", s.Value(k))
			} else {
				d.Update(s.Record(k))
			}
			if _, seen := spk[name]; !seen {
				names = append(names, name)
			}
			spk[name] = d
		}
	}
	return names, spk
}

// LinkedSpeaker is the name of the speaker a TV's volume goes to: its speaker=, else its sonos=.
func LinkedSpeaker(tv *Dict) string {
	if tv == nil {
		return ""
	}
	if v := tv.Value("speaker"); v != "" {
		return v
	}
	return tv.Value("sonos")
}

func slugRaw(text string) string {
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
	return strings.Trim(b.String(), "_")
}

// Slug makes a TV or speaker name from free text: "Living Room" -> living_room,
// "Salon d'été" -> salon_d_ete.
func Slug(text, def string) string {
	plain, _, _ := FoldName(text)
	s := slugRaw(plain)
	if len(s) > 24 {
		s = strings.Trim(s[:24], "_")
	}
	if s == "" {
		return def
	}
	return s
}

// unfoldedSlug is how Slug used to spell a name before accent folding ("Küche" -> "k_che",
// "Salon d'été" -> "salon_d_t"), so Pick still finds TVs and speakers saved earlier.
func unfoldedSlug(text string) string {
	s := slugRaw(text)
	if len(s) > 24 {
		s = strings.Trim(s[:24], "_")
	}
	return s
}

// SlugInfo is Slug with no fallback, plus whether letters were folded, non-ASCII characters
// were dropped, or the result was cut to 24 characters.
func SlugInfo(text string) (name string, folded, dropped, truncated bool) {
	plain, folded, dropped := FoldName(text)
	full := slugRaw(plain)
	if len(full) > 24 {
		return strings.Trim(full[:24], "_"), folded, dropped, true
	}
	return full, folded, dropped, false
}

// LookupError is tvcommon's LookupError: a name that isn't there. With What, it's "no <What>
// called <Name> (<Why>)"; without, Text says it all.
type LookupError struct {
	What string // TV or speaker
	Name string // the word given, quoted as Python's repr quotes it
	Why  string // "known: ..." or "several match: ..."
	Text string
}

func (e LookupError) Error() string {
	if e.What == "" {
		return e.Text
	}
	return fmt.Sprintf("no %s called %s (%s)", e.What, e.Name, e.Why)
}

// ForLog is what the log's line says: the name given as one whole quoted string, which the
// log's redaction takes whole, and never those there are. (Cutting Error at " (" would cut a
// name with one in it, and leave the rest of the name unquoted, so in the clear.)
func (e LookupError) ForLog() string {
	if e.What == "" {
		return e.Text
	}
	return "no " + e.What + " called " + e.Name
}

// Pick finds want among names by exact name, then by unique prefix (trying the old
// unfolded slug too, so a TV saved earlier as k_che still answers to "Küche").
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
	if len(starts) == 0 {
		if old := unfoldedSlug(want); old != "" && old != w {
			for _, n := range names {
				if strings.HasPrefix(n, old) {
					starts = append(starts, n)
				}
			}
		}
	}
	if len(starts) == 1 {
		return starts[0], nil
	}
	why := "several match: " + strings.Join(starts, ", ")
	if len(starts) == 0 {
		known := strings.Join(names, ", ")
		if known == "" {
			known = "none yet; run: rimokon setup"
		}
		why = "known: " + known
	}
	return "", LookupError{What: what, Name: py.Repr(want), Why: why}
}

// exactDevice finds a configured name without accepting its prefix or an address.
// Desktop clients use =name to keep a saved selection from reaching another device.
func exactDevice(name string, names []string, devices map[string]*Dict, what string) (*Dict, error) {
	if d := devices[name]; d != nil {
		return d, nil
	}
	known := strings.Join(names, ", ")
	if known == "" {
		known = "none yet; run: rimokon setup"
	}
	return nil, LookupError{What: what, Name: py.Repr(name), Why: "known: " + known}
}

// TVNamed is the TV word names, exactly or by a unique prefix (beam bedroom vol 20, beam
// bed off); false when it names none. Unlike ResolveTV, a kind doesn't count: only names.
func TVNamed(word string, s *Dict) (string, bool) {
	names, _ := TVs(s)
	name, err := Pick(word, names, "TV")
	return name, err == nil
}

// ResolveTV is the TV to use: want, else $BEAM_TV, else the config's BEAM_TV, else the
// first. nil when none is set up. A kind picks the only TV of that kind.
// An =name always requires a configured exact name.
func ResolveTV(want string, s *Dict) (*Dict, error) {
	names, tvs := TVs(s)
	if want == "" {
		want = os.Getenv("BEAM_TV")
	}
	if want == "" {
		want = s.Value("BEAM_TV")
	}
	if name, exact := strings.CutPrefix(want, "="); exact {
		return exactDevice(name, names, tvs, "TV")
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

// ResolveSpeaker is the speaker to use: want (a name, an address, or kind:address such
// as heos:192.168.1.41), else $BEAM_SPEAKER or $BEAM_SONOS, else the TV's speaker= (or
// sonos=), else with onlyIfOne the only one. nil for none. An address that isn't set up
// is taken as a Sonos unless its kind is given; its "name" is then "".
// An =name always requires a configured exact name.
func ResolveSpeaker(want string, tv *Dict, s *Dict, onlyIfOne bool) (*Dict, error) {
	names, spk := Speakers(s)
	if want == "" {
		want = os.Getenv("BEAM_SPEAKER")
	}
	if want == "" {
		want = os.Getenv("BEAM_SONOS")
	}
	if name, exact := strings.CutPrefix(want, "="); exact {
		return exactDevice(name, names, spk, "speaker")
	}
	if want != "" {
		if d, ok := spk[want]; ok { // a name first, even one that looks like an address
			return d, nil
		}
		kind, host, isAddr, err := speakerAddress(want)
		if err != nil {
			return nil, err
		}
		if isAddr {
			for _, n := range names {
				if spk[n].Value("host") == host && (kind == "" || spk[n].Value("kind") == kind) {
					d := spk[n].Copy()
					d.byAddress = true
					return d, nil
				}
			}
			if kind == "" {
				kind = DefaultSpeakerKind
			}
			d := NewDict()
			d.Set("name", "")
			d.Set("kind", kind)
			d.Set("host", host)
			return d, nil
		}
		n, err := Pick(want, names, "speaker")
		if err != nil {
			return nil, err
		}
		return spk[n], nil
	}
	if d, ok := spk[LinkedSpeaker(tv)]; ok {
		return d, nil
	}
	if onlyIfOne && len(names) == 1 {
		return spk[names[0]], nil
	}
	return nil, nil
}

// SpeakerIsAddress reports whether the speaker selector is an address according
// to ResolveSpeaker's grammar, including normalized IPv6 and kind:address.
func SpeakerIsAddress(want string) bool {
	_, _, isAddr, err := speakerAddress(want)
	return err == nil && isAddr
}

// speakerAddress is tvcommon.speaker_address: want as an address (-s 192.168.1.41,
// -s den.local), kind "" then, or as kind:address (-s heos:192.168.1.41). isAddr is
// false when it's neither (a name, then); err when a kind's address isn't a host.
func speakerAddress(want string) (kind, host string, isAddr bool, err error) {
	k, h, colon := strings.Cut(want, ":")
	if colon {
		kind = SpeakerKinds[py.Lower(k)]
	}
	if kind != "" {
		if a, err := netip.ParseAddr(h); err == nil {
			return kind, a.String(), true, nil
		}
		if isHostname(h) && !strings.Contains(h, "..") {
			return kind, h, true, nil
		}
		return "", "", false, LookupError{Text: "not a host name or IP address: " + py.Repr(h)}
	}
	if looksLikeAddress(want) {
		return "", want, true, nil
	}
	return "", "", false, nil
}

// isHostname is re.fullmatch(r"[A-Za-z0-9](?:[A-Za-z0-9.-]{0,252})", s).
func isHostname(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || c != '.' && c != '-') {
			return false
		}
	}
	return true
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
	return true
}
