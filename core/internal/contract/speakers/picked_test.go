//go:build linux || darwin

package speakers

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// -s, --speaker, --sonos, BEAM_SPEAKER and BEAM_SONOS pick the speaker, whatever the TV's link.

// failsWith is beam <args> exiting code, printing nothing and saying err.
func (h *home) failsWith(code int, err string, args ...string) {
	h.t.Helper()
	h.Beam(args...).Want(code, "", err)
}

const sonosLine = "sonos:   volume 25, PLAYING\n"

func TestSonosPicked_WithoutALinkVolIsTheTVs(t *testing.T) {
	// (the TV's own volume, said as lgtv said it)
	h := newLinked(t, "")
	h.ok("volume:  12 \n", "vol")
	want(t, "actions", actions(h.sonos), []string{})
}

func TestSonosPicked_ByNamePrefixAndAddress(t *testing.T) {
	h := newLinked(t, "")
	for _, args := range [][]string{{"-s", "arc"}, {"-s", "ar"}, {"--speaker", "arc"}, {"--speaker=arc"}, {"--sonos", "arc"},
		{"--sonos=arc"}, {"-s", "127.0.0.1"}, {"-s", "sonos:127.0.0.1"}} {
		set(t, h.sonos, to{"clear": true})
		h.ok("25\n", append(args, "vol")...)
		want(t, name(args)+": actions", actions(h.sonos), []string{"GetVolume"})
	}
	h.tvUntouched()
}

func TestSonosPicked_FromTheEnvironment(t *testing.T) {
	h := newLinked(t, "")
	for _, v := range []string{"BEAM_SPEAKER", "BEAM_SONOS"} {
		h.with(v+"=arc").ok("", "vol", "33")
		want(t, v+": the volume", h.sonosVolume(), 33)
	}
	h.tvUntouched()
}

func TestSonosPicked_FromTheConfig(t *testing.T) {
	h := newLinked(t, "")
	h.configured("", h.speakerLines(), "[environment]\nBEAM_SPEAKER = 'arc'\n")
	h.ok("25\n", "vol")
	h.configured("", h.speakerLines(), "[environment]\nBEAM_SONOS = 'arc'\n")
	h.ok("", "mute")
	want(t, "muted", h.sonos.State().Muted, true)
}

func TestSonosPicked_SBeatsTheLink(t *testing.T) {
	h := newLinked(t, "")
	h.configured("den", h.speakerLines())
	h.ok("25\n", "-s", "arc", "vol")
	want(t, "the HEOS calls", calls(h.heos), []string{})
}

func TestSonosPicked_WithoutSTheLink(t *testing.T) {
	h := newLinked(t, "")
	h.configured("den", h.speakerLines())
	h.ok("30\n", "vol") // den's
}

func TestSonosPicked_AnAddressNotSetUpIsASonos(t *testing.T) {
	h := newLinked(t, "")
	h.configured("", nil)
	h.ok("25\n", "-s", "127.0.0.1", "vol")
}

func TestSonosPicked_ItsStatusLineToo(t *testing.T) {
	h := newLinked(t, "")
	h.configured("", nil)
	h.ok(tvStatus+sonosLine, "-s", "127.0.0.1", "status")
}

func TestSonosPicked_NoSuchSpeaker(t *testing.T) {
	h := newLinked(t, "")
	for _, cmd := range []string{"vol", "status"} {
		h.failsWith(2, "beam: no speaker called 'nosuch' (known: arc, den, study, upstairs)\n", "-s", "nosuch", cmd)
	}
	h.tvUntouched()
}

func TestSonosPicked_AStatusLineForThePickedSpeaker(t *testing.T) {
	h := newLinked(t, "")
	h.ok(tvStatus+sonosLine, "-s", "arc", "status")
	h.ok(tvStatus, "status")
}

// Two Sonos speakers: arc on 127.0.0.1 and kitchen on an address of its own, the same port.

// newSecondSonos is the home with kitchen too, at volume 40. With one loopback address (macOS,
// or RIMOKON_TEST_ONE_LOOPBACK=1) it's skipped, even under RIMOKON_CONTRACT_STRICT: there's no
// second address to have.
func newSecondSonos(t *testing.T) (*home, *sonos.Sim) {
	if contract.OneLoopback() { // not a test's want: the system's (as Python's skipUnless was)
		t.Skip(contract.TwoSimulators)
	}
	h := newHome(t)
	kitchen := startSonos(t, contract.Loopback(t, h.sonos.Port()), h.sonos.Port(), "Kitchen")
	set(t, kitchen, to{"volume": 40})
	h.configured(h.link, append(h.speakerLines(), speakerTable("kitchen", "sonos", kitchen.Host())))
	return h, kitchen
}

func TestSecondSonos_SPicksTheOther(t *testing.T) {
	h, kitchen := newSecondSonos(t)
	for _, args := range [][]string{{"-s", "kitchen"}, {"-s", "kit"}, {"-s", kitchen.Host()}} {
		h.ok("40\n", append(args, "vol")...)
	}
	h.ok("", "-s", "kitchen", "vol", "50")
	h.ok("", "-s", "kitchen", "mute")
	if s := kitchen.State(); s.Volume != 50 || !s.Muted {
		t.Errorf("kitchen's volume %d (muted %v), want 50, muted", s.Volume, s.Muted)
	}
	want(t, "arc's actions", actions(h.sonos), []string{})
	h.ok("PLAYING\n", "-s", "kitchen", "sonos", "playback")
	h.ok("25\n", "vol") // the link's
}

func TestSecondSonos_StatusSaysWhich(t *testing.T) {
	h, kitchen := newSecondSonos(t)
	set(t, kitchen, to{"volume": 50, "muted": true})
	h.ok(tvStatus+"sonos:   volume 50, muted, PLAYING\n", "-s", "kitchen", "status")
}

func TestSecondSonos_JSONSaysWhich(t *testing.T) {
	h, kitchen := newSecondSonos(t)
	j := h.status(speaker("kitchen", "sonos", 40, false, "PLAYING"))
	j.Speaker.Host, j.Sonos.Host = kitchen.Host(), kitchen.Host()
	// Native tables retain source order. The kitchen was appended last.
	j.Speakers = append(j.Speakers, speakerEntry{ID: "kitchen", Kind: "sonos", Host: kitchen.Host(), Current: true})
	h.ok(jq(t, j), "-s", "kitchen", "status", "--json")
}

// The speaker needs no TV of Go's kind, nor any TV: vol, mute and unmute through a speaker
// linked to a Samsung TV (samsungtv mustn't run: it's gone, and the home's is a tripwire), or
// picked with -s when no TV is set up; beam sonos with no TV.

func (h *home) heosVolume() (int, bool) {
	s := h.heos.State()
	return s.Volume[pid], s.Muted[pid]
}

func TestOtherTVs_ASamsungTV(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'living'", "[tv.living]\nkind = 'samsung'\nhost = '127.0.0.9'\nspeaker = 'den'\n"}, h.speakerLines()...), "\n") + "\n")
	h.ok("30\n", "vol")
	h.ok("", "vol", "20")
	h.ok("", "vol", "up")
	h.ok("", "mute")
	if v, m := h.heosVolume(); v != 25 || !m {
		t.Errorf("den's volume %d (muted %v), want 25, muted", v, m)
	}
	h.ok("", "unmute")
	if _, m := h.heosVolume(); m {
		t.Error("den is still muted")
	}
	h.tvUntouched()
}

func TestOtherTVs_ASamsungTVAndASonos(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'living'", "[tv.living]\nkind = 'samsung'\nhost = '127.0.0.9'\nspeaker = 'arc'\n"}, h.speakerLines()...), "\n") + "\n")
	h.ok("", "vol", "40")
	h.ok("40\n", "vol")
	h.ok("", "vol", "up")
	h.ok("", "mute")
	if s := h.sonos.State(); s.Volume != 45 || !s.Muted {
		t.Errorf("the Sonos's volume %d (muted %v), want 45, muted", s.Volume, s.Muted)
	}
	h.ok("", "unmute")
	h.ok("45\n", "sonos", "volume")
	want(t, "muted", h.sonos.State().Muted, false)
	h.tvUntouched()
}

func TestOtherTVs_EachTVHasItsOwnSpeaker(t *testing.T) {
	// a TV over HDMI-CEC too: its volume is the speaker's, not the TV's own over CEC
	h := newHome(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'living'", "[tv.living]\nkind = 'samsung'\nhost = '127.0.0.9'\nspeaker = 'arc'\n",
		"[tv.den]\nkind = 'samsung'\nhost = '127.0.0.9'\nspeaker = 'study'\n", "[tv.desk]\nkind = 'cec'\nhost = 'auto'\nspeaker = 'den'\n"}, h.speakerLines()...), "\n") + "\n")
	h.ok("25\n", "vol")
	h.ok("50\n", "-t", "den", "vol")
	h.ok("", "-t", "desk", "vol", "12")
	h.ok("12\n", "-t", "desk", "vol")
	h.ok("25\n", "-t", "desk", "-s", "arc", "vol") // -s, whatever the TV's link
	if v, _ := h.heosVolume(); v != 12 {
		t.Errorf("den's volume %d, want 12", v)
	}
	h.tvUntouched()
}

func TestOtherTVs_NoTVSetUp(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n") + "\n")
	h.ok("30\n", "-s", "den", "vol")
	h.ok("", "-s", "den", "vol", "20")
	h.ok("", "-s", "den", "mute")
	h.ok("50\n", "--speaker", "study", "vol")
	if v, m := h.heosVolume(); v != 20 || !m {
		t.Errorf("den's volume %d (muted %v), want 20, muted", v, m)
	}
	h.tvUntouched()
}

func TestOtherTVs_NoTVSetUpAndASonos(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n") + "\n")
	set(t, h.sonos, to{"muted": true})
	h.ok("", "-s", "arc", "unmute")
	h.ok("25\n", "-s", "arc", "sonos", "volume")
	h.with("BEAM_SPEAKER=arc").ok("", "vol", "35")
	h.ok("35\n", "-s", "127.0.0.1", "vol")
	if s := h.sonos.State(); s.Volume != 35 || s.Muted {
		t.Errorf("the Sonos's volume %d (muted %v), want 35, not muted", s.Volume, s.Muted)
	}
	h.tvUntouched()
}

func TestOtherTVs_BeamSonosWithNoTV(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML("[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h.ok("25\n", "sonos", "volume")
	h.ok("", "sonos", "mute", "on")
	want(t, "muted", h.sonos.State().Muted, true)
	h.fails(sonosUsage, "sonos")
	h.ConfigTOML("")
	h.fails("beam: no speaker set up (rimokon setup finds them)\n", "sonos", "volume")
	h.tvUntouched()
}
