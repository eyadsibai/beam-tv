//go:build linux || darwin

package settings

import (
	"regexp"
	"strings"
	"testing"
)

func TestUseAndForget_NoTVsOrUnknownNames(t *testing.T) {
	h := newHome(t)
	const config = "default = 'living'\n" +
		"[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n" +
		"[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.30'\n" +
		"[tv.bed2]\nkind = 'lg'\nhost = '127.0.0.31'\n"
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
	h.wantConf(strings.Replace(config, "default = 'living'", "default = 'bedroom'", 1))
	h.write(config, nil)
	h.Beam("forget", "bedr").Want(0, "forgot bedroom\n", "")
	h.wantConf(strings.Replace(config, "[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.30'\n", "", 1))
	h.wantKeys("bed2.lg-key")
	h.write("", nil)
	for _, cmd := range []string{"use", "forget"} {
		h.Beam(cmd, "living").Want(2, "", "beam: no TV called 'living' (known: none yet; run: rimokon setup)\n")
	}
}

func TestUseAndForget_RepairTheVanishedCurrentTV(t *testing.T) {
	h := newHome(t)
	h.write(strings.Replace(usual, "default = 'living'", "default = 'attic'", 1), nil)
	h.Beam("vol", "20").Want(2, "", "beam: no TV called 'attic' (known: living, bedroom, bed2)\n")
	h.Beam("forget", "bed2").Want(0, "forgot bed2\n", "")
	h.Beam("-t", "garage", "use", "living").Want(0, "commands now go to living\n", "")
	if got := h.conf(); !strings.Contains(got, "default = 'living'\n") || strings.Contains(got, "[tv.bed2]") {
		t.Errorf("settings were not repaired: %q", got)
	}
}

func TestSpeakers_KindsOfLinkedSpeakers(t *testing.T) {
	h := newHome(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\nspeaker = 'arc'\n[tv.den]\nspeaker = 'den'\nkind = 'lg'\nhost = '127.0.0.21'\n[tv.study]\nspeaker = 'study'\nkind = 'lg'\nhost = '127.0.0.22'\n[tv.desk]\nspeaker = 'den'\nkind = 'cec'\nhost = 'auto'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n[speaker.den]\nport = 1\nkind = 'heos'\nhost = '127.0.0.1'\n[speaker.study]\nport = 1\nkind = 'musiccast'\nhost = '127.0.0.1'\n")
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
