//go:build linux || darwin

package settings

import (
	"os"
	"sort"
	"strings"
	"testing"
)

func TestLink_ASpeakerOfEitherSpellingOrNone(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	for _, c := range []struct{ word, speaker string }{{"den", "den"}, {"arc", "arc"},
		{"de", "den"}, {"none", ""}, {"Arc", "arc"}, {"-", ""}, {"", ""}} {
		h.Beam("link", c.word).Want(0, "", "")
		replacement := ""
		if c.speaker != "" {
			replacement = "speaker = '" + c.speaker + "'\n"
		}
		// Only the link changes (after removing it, reinsertion goes at the end of the table).
		want := strings.Replace(usual, "speaker = 'arc'\n", replacement, 1)
		if c.word == "Arc" {
			want = strings.Replace(usual, "speaker = 'arc'\n", "", 1)
			want = strings.Replace(want, "host = '127.0.0.20'\n\n", "host = '127.0.0.20'\n\nspeaker = 'arc'\n", 1)
		}
		h.wantConf(want)
	}
}

func TestLink_TheTVIsTheCurrentOneOrTheOneNamed(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	h.Beam("-t", "bedr", "link", "den").Want(0, "", "")
	h.wantConf(strings.Replace(usual, bedroomTable, bedroomTable+"speaker = 'den'\n", 1))
	h.With("BEAM_TV=bed2").Beam("link", "arc").Want(0, "", "")
	if !strings.Contains(h.conf(), "\n[tv.bed2]\nkind = 'samsung'\nhost = '127.0.0.31'\nspeaker = 'arc'\n# [tv.attic]\n") {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestLink_WhatsRefused(t *testing.T) {
	h := newHome(t)
	h.write(usual, nil)
	h.Beam("link", "attic").Want(2, "", "beam: no speaker called 'attic' (known: arc, den)\n")
	h.Beam("-t", "garage", "link", "den").Want(2, "", "beam: no TV called 'garage' ("+known+")\n")
	for _, args := range [][]string{{"link"}, {"link", "den", "arc"}} {
		h.Beam(args...).Want(1, "", "beam: usage: rimokon link <speaker|none>   (see: rimokon speakers)\n")
	}
	h.wantConf(usual)
	h.write("[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.40'\n", nil)
	h.Beam("link", "arc").Want(1, "", "beam: no TV set up yet; run: rimokon setup\n")
}

func TestLink_AReadOnlyConfig(t *testing.T) {
	h := newHome(t)
	text := strings.Replace(usual, "speaker = 'arc'\n", "", 1)
	real := h.readOnly(text, nil)
	h.Beam("link", "den").Want(0, "", "") // the config says nothing of a speaker: it's learned
	if got := h.read(learnedFile); got != "BEAM_TV_living='lg 127.0.0.20 mac=aa:bb:cc:dd:ee:ff speaker=den'\n" {
		t.Errorf("learned %q", got)
	}
	if r := h.Beam("tvs"); !strings.Contains(r.Out, "speaker=den") {
		t.Errorf("beam tvs: %q", r.Out)
	}
	if got := readAbs(t, real); got != text {
		t.Errorf("the read-only file is now %q", got)
	}
}

func TestLink_AReadOnlyConfigWithALinkOfItsOwn(t *testing.T) {
	h := newHome(t)
	real := h.readOnly(usual, nil)
	for _, word := range []string{"den", "none"} {
		h.Beam("link", word).Want(2, "", h.readOnlyWhy("links living to arc"))
	}
	if got := readAbs(t, real); got != usual {
		t.Errorf("the read-only file is now %q", got)
	}
	if h.exists(learnedFile) {
		t.Error("something was learned")
	}
}

// forgetHome has keys for living, bedroom and bed2, and for living_room, a TV whose name only
// starts like living's, whose never go.
func forgetHome(t *testing.T) *home {
	t.Helper()
	h := newHome(t)
	h.mkdir(keys, 0o700)
	for _, name := range []string{"living.lg-client-key", "living.lg-devmode-token", "bedroom.androidtv-cert.pem",
		"bed2.samsung-token", "living_room.lg-client-key"} {
		h.File(keys+"/"+name, "secret", 0o600)
	}
	return h
}

func (h *home) keyFiles() []string {
	h.t.Helper()
	entries, err := os.ReadDir(h.Path(keys))
	must(h.t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func (h *home) wantKeys(want ...string) {
	h.t.Helper()
	if got := h.keyFiles(); strings.Join(got, " ") != strings.Join(want, " ") {
		h.t.Errorf("the keys are %q, want %q", got, want)
	}
}

func TestForget_ItsLineAndItsKeysGo(t *testing.T) {
	h := forgetHome(t)
	h.write(usual, nil)
	h.Beam("forget", "bedr").Want(0, "forgot bedroom\n", "")
	h.wantConf(strings.Replace(usual, bedroomTable, "", 1))
	h.wantKeys("bed2.samsung-token", "living.lg-client-key", "living.lg-devmode-token", "living_room.lg-client-key")
}

func TestForget_ForgettingTheCurrentOneMovesOnAndTheLastLeavesNone(t *testing.T) {
	h := forgetHome(t)
	h.write(usual, nil)
	h.Beam("forget", "living").Want(0, "forgot living\n", "")
	if !strings.Contains(h.conf(), "default = 'bedroom'\n") {
		t.Errorf("the config is %q", h.conf())
	}
	h.Beam("forget", "bedroom").Want(0, "forgot bedroom\n", "")
	if !strings.Contains(h.conf(), "default = 'bed2'\n") {
		t.Errorf("the config is %q", h.conf())
	}
	h.Beam("forget", "bed2").Want(0, "forgot bed2\n", "")
	h.wantConf("# The TVs at home\n# the big one\n\n# [tv.attic]\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.40'\n[speaker.den]\npid = '5'\nkind = 'heos'\nhost = '127.0.0.41'\n[cast]\ndlna_port = 8765\n")
	h.wantKeys("living_room.lg-client-key")
	h.Beam("tvs", "--json").Want(0, "[]\n", "")
}

func TestForget_WhatsRefusedChangesNothing(t *testing.T) {
	h := forgetHome(t)
	h.write(usual, nil)
	before := h.keyFiles()
	for _, c := range []struct{ word, why string }{{"garage", known}, {"be", "several match: bedroom, bed2"}, {"lg", known}} {
		h.Beam("forget", c.word).Want(2, "", "beam: no TV called '"+c.word+"' ("+c.why+")\n")
	}
	for _, args := range [][]string{{"forget"}, {"forget", "living", "bed2"}} {
		h.Beam(args...).Want(1, "", "beam: usage: rimokon forget <tv>\n")
	}
	h.wantConf(usual)
	h.wantKeys(before...)
}

func TestForget_ACurrentTVThatsGoneDoesntStopIt(t *testing.T) {
	h := forgetHome(t)
	h.write(strings.Replace(usual, "default = 'living'", "default = 'garage'", 1), nil)
	h.Beam("forget", "bed2").Want(0, "forgot bed2\n", "")
	if !strings.Contains(h.conf(), "\ndefault = 'garage'\n") { // nothing but the TV asked for changed
		t.Errorf("the config is %q", h.conf())
	}
}

func TestForget_AReadOnlyConfigKeepsTheKeysToo(t *testing.T) {
	h := forgetHome(t)
	before := h.keyFiles()
	real := h.readOnly(usual, ptr(`BEAM_TV_den="dlna 127.0.0.50"`+"\n"))
	for _, tv := range []string{"living", "bedroom"} { // the current one, and another
		h.Beam("forget", tv).Want(2, "", h.readOnlyWhy("sets this"))
	}
	if got := readAbs(t, real); got != usual {
		t.Errorf("the read-only file is now %q", got)
	}
	h.wantKeys(before...)
	h.Beam("forget", "den").Want(0, "forgot den\n", "") // what was learned can go
	if got := h.read(learnedFile); got != "\n" {
		t.Errorf("learned %q", got)
	}
}

func TestForget_ALearnedTVAReadOnlyConfigMakesTheCurrentOne(t *testing.T) {
	h := forgetHome(t)
	learned := "BEAM_TV_living='lg 127.0.0.20'\n"
	h.readOnly("default = 'living'\n", &learned)
	h.Beam("forget", "living").Want(2, "", h.readOnlyWhy("sets this"))
	if got := h.read(learnedFile); got != learned {
		t.Errorf("learned %q", got)
	}
	if !strings.Contains(strings.Join(h.keyFiles(), " "), "living.lg-client-key") {
		t.Errorf("living's key went: %q", h.keyFiles())
	}
}

// Clearing a TV's link must leave an explicit empty MAC alone: it masks the
// previously learned MAC and is not a field owned by the link command.
func TestLink_PreservesAnExplicitEmptyMAC(t *testing.T) {
	h := newHome(t)
	text := "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.50'\nmac = ''\nspeaker = 'arc'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.60'\n"
	learned := "BEAM_TV_den='lg 127.0.0.50 mac=aa:bb:cc:dd:ee:ff'\n"
	h.write(text, &learned)
	h.Beam("link", "none").Want(0, "", "")
	h.wantConf(strings.Replace(text, "speaker = 'arc'\n", "", 1))
	h.Beam("tvs", "--json").WantMatch(0, `(?s).*"mac": "".*`, "")
	if h.read(learnedFile) != learned {
		t.Error("unlink changed an unrelated learned value")
	}
}

// A managed TOML file can explicitly select the TV's own audio. A named
// Sonos learned as the legacy sonos= spelling cannot replace that choice.
func TestLink_AReadOnlyConfigThatExplicitlyClearsSpeaker(t *testing.T) {
	h := newHome(t)
	text := "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.50'\nspeaker = ''\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.60'\n"
	real := h.readOnly(text, nil)
	got := h.Beam("link", "arc")
	if got.Code != 2 || !strings.Contains(got.Err, "read-only") {
		t.Errorf("link accepted an overridden speaker: exit %d, %q", got.Code, got.Err)
	}
	if h.exists(learnedFile) {
		t.Error("learned a link that cannot take effect")
	}
	if readAbs(t, real) != text {
		t.Error("managed config changed")
	}
}
