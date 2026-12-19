//go:build linux || darwin

package settings

import (
	"regexp"
	"strings"
	"testing"
)

func TestUseAndForget_NoTVsOrUnknownNames(t *testing.T) {
	h := newHome(t)
	const config = "BEAM_TV=living\n" +
		"BEAM_TV_living=\"lg 127.0.0.20\"\n" +
		"BEAM_TV_bedroom=\"lg 127.0.0.30\"\n" +
		"BEAM_TV_bed2=\"lg 127.0.0.31\"\n"
	h.write(config, nil)
	h.mkdir(keys, 0o700)
	h.File(keys+"/bedroom.lg-key", "k", 0o600)
	h.File(keys+"/bed2.lg-key", "k", 0o600)
	for _, c := range []struct{ name, reason string }{
		{"kitchen", "known: living, bedroom, bed2"},
		{"be", "several match: bedroom, bed2"},
	} {
		for _, cmd := range []string{"use", "forget"} {
			h.Beam(cmd, c.name).Want(2, "", "beam: no TV called '"+c.name+"' ("+c.reason+")\n")
			h.wantConf(config)
			h.wantKeys("bed2.lg-key", "bedroom.lg-key")
		}
	}
	h.Beam("use", "bedr").Want(0, "commands now go to bedroom\n", "")
	h.wantConf(strings.Replace(config, "BEAM_TV=living", "BEAM_TV=bedroom", 1))
	h.write(config, nil)
	h.Beam("forget", "bedr").Want(0, "forgot bedroom\n", "")
	h.wantConf(strings.Replace(config, "BEAM_TV_bedroom=\"lg 127.0.0.30\"\n", "", 1))
	h.wantKeys("bed2.lg-key")
	h.write("", nil)
	for _, cmd := range []string{"use", "forget"} {
		h.Beam(cmd, "living").Want(2, "", "beam: no TV called 'living' (known: none yet; run: beam setup)\n")
	}
}

func TestUseAndForget_RepairTheVanishedCurrentTV(t *testing.T) {
	h := newHome(t)
	h.write(strings.Replace(usual, "BEAM_TV=living", "BEAM_TV=attic", 1), nil)
	h.Beam("vol", "20").Want(2, "", "beam: no TV called 'attic' (known: living, bedroom, bed2)\n")
	h.Beam("forget", "bed2").Want(0, "forgot bed2\n", "")
	h.Beam("-t", "garage", "use", "living").Want(0, "commands now go to living\n", "")
	if got := h.conf(); !strings.Contains(got, "BEAM_TV=living\n") || strings.Contains(got, "BEAM_TV_bed2=") {
		t.Errorf("settings were not repaired: %q", got)
	}
}

func TestSpeakers_KindsOfLinkedSpeakers(t *testing.T) {
	h := newHome(t)
	h.Config("BEAM_TV=living",
		`BEAM_TV_living="lg 127.0.0.20 sonos=arc"`,
		`BEAM_TV_den="lg 127.0.0.21 speaker=den"`,
		`BEAM_TV_study="lg 127.0.0.22 speaker=study"`,
		`BEAM_TV_desk="cec auto speaker=den"`,
		"BEAM_SONOS_arc=127.0.0.1",
		`BEAM_SPEAKER_den="heos 127.0.0.1 port=1"`,
		`BEAM_SPEAKER_study="musiccast 127.0.0.1 port=1"`)
	r := h.Beam("speakers")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("speakers: exit %d, stderr %q", r.Code, r.Err)
	}
	for _, pattern := range []string{`den\s+heos\s+127\.0\.0\.1`, `arc\s+sonos\s+127\.0\.0\.1`, `study\s+musiccast\s+127\.0\.0\.1`} {
		if !regexp.MustCompile(pattern).MatchString(r.Out) {
			t.Errorf("speakers: %q does not match %q", r.Out, pattern)
		}
	}
}
