//go:build linux || darwin

package logs

// beam logs --bundle: both logs, with names and addresses replaced, to attach to an issue.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// head is the bundle's first four lines. The second names the system and what made the
// bundle; the third, what was replaced (%s: which addresses, and a note when IPv4 ones are kept).
const head = `# Rimokon log bundle, \d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000\n` +
	`# (Linux|Darwin) \S+, Go \S+\n` +
	`# Rimokon version: \S+\n` +
	`# Messages redacted again; the home folder is ~; your user name, %s, host names and TV and speaker ` +
	`names are replaced%s\.\n`

// withBundle is a home with two TVs and a speaker set up, and both logs naming them. The seal
// takes loopback addresses only, in the config and the logs (test_beam_logs.py had TEST-NET's,
// a TV whose host was the name Receiver, tv.lan and fe80::1c2b). So these are proven only by
// unit tests (internal/shared/rimokonlog's TestBundleLines), not end to end here: a TV's host name
// from the config as tvhost1, a zoned link-local IPv6 address (fe80::1%eth0), .lan and .local
// names, and IPv4 addresses that aren't loopback (a LAN's own, 192.168.x, 10.x, ...).
func withBundle(t *testing.T) *home {
	h := newHome(t)
	h.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.30'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.40'\n")
	h.put([]string{entry(2, "beam", "ERROR", "living at 127.0.0.20 doesn't answer"),
		entry(3, "cast", "INFO", "crashed in "+h.Dir+"/Videos at 12:30:45"),
		entry(4, "web", "INFO", "POST /api/key 200 in 0.01s from 127.0.0.9"),
		entry(5, "cast", "WARN", "tv.router and ::1; aa:bb:cc:dd:ee:ff")},
		entry(1, "beam", "INFO", "arc at 127.0.0.40"))
	return h
}

// past is text without its first n lines.
func past(text string, n int) string {
	return strings.Join(strings.SplitAfter(text, "\n")[n:], "")
}

func TestBundle_NamesAndAddressesAreReplaced(t *testing.T) {
	h := withBundle(t)
	out := h.Path("b.txt")
	h.File("b.txt", "what was there", 0o644)
	h.Beam("logs", "--bundle", out).Want(0, "wrote "+out+": look it over, then attach it\n", "")
	if m := h.mode("b.txt"); m != 0o600 {
		t.Errorf("the bundle's mode is %o, want 600", m)
	}
	text := h.read("b.txt")
	if !regexp.MustCompile(`\A` + fmt.Sprintf(head, "IP addresses", "")).MatchString(text) {
		t.Errorf("the bundle begins %q", text[:min(len(text), 300)])
	}
	want := entry(1, "beam", "INFO", "speaker1 at ip1") + entry(2, "beam", "ERROR", "tv1 at ip2 doesn't answer") +
		entry(3, "cast", "INFO", "crashed in a file at 12:30:45") + entry(4, "web", "INFO", "POST /api/key 200 in 0.01s from ip3") +
		entry(5, "cast", "WARN", "host1 and ipv6-1; the MAC")
	if got := past(text, 4); got != want {
		t.Errorf("the bundle's lines are\n%s\nwant\n%s", got, want)
	}
}

func TestBundle_KeepingTheAddresses(t *testing.T) {
	h := withBundle(t)
	out := h.Path("b.txt")
	h.Beam("logs", "--bundle", out, "--keep-ips").WantMatch(0, `^wrote .*\n$`, "")
	text := h.read("b.txt")
	if !regexp.MustCompile(`\A` + fmt.Sprintf(head, "IPv6 addresses", ` \(IPv4 addresses kept: --keep-ips\)`)).MatchString(text) {
		t.Errorf("the bundle begins %q", text[:min(len(text), 300)])
	}
	for _, want := range []string{"] tv1 at 127.0.0.20 doesn't answer\n", "] host1 and ipv6-1; the MAC\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the bundle hasn't %q", want)
		}
	}
}

func TestBundle_WithoutANameItGoesHome(t *testing.T) {
	h := withBundle(t)
	r := h.Beam("logs", "--bundle")
	r.WantMatch(0, `^wrote .*/beam-log-\d{8}-\d{6}\.txt: look it over, then attach it\n$`, "")
	made, _ := filepath.Glob(h.Path("beam-log-*.txt"))
	if len(made) != 1 || !strings.Contains(r.Out, "wrote "+made[0]+":") {
		t.Errorf("made %q in the home; rimokon said %q", made, r.Out)
	}
}

func TestBundle_WhatsRefused(t *testing.T) {
	h := withBundle(t)
	was, before := h.read(log), h.read(older)
	for _, c := range []struct{ where, why string }{
		{h.Dir, h.Dir + " is a folder; give a file name"},
		{"/missing/dir/x", "no folder /missing/dir to write the bundle in"},
		{h.Path(log), h.Path(log) + " is Rimokon's own log; give another file for the bundle"},
		{h.Path(older), h.Path(older) + " is Rimokon's own log; give another file for the bundle"},
	} {
		t.Run(c.where, func(t *testing.T) {
			h.Beam("logs", "--bundle", c.where).Want(2, "", "beam: "+c.why+"\n")
		})
	}
	if !strings.HasPrefix(h.read(log), was) {
		t.Error("the log lost lines")
	}
	if h.read(older) != before {
		t.Error("beam.log.1 changed")
	}
}

func TestBundle_ATildeTheShellLeftAndSettingsFromBeforeBeam(t *testing.T) {
	// It reads the settings for their names, and is no reason to bring old ones over
	h := withBundle(t)
	must(t, os.MkdirAll(h.Path("config/media"), 0o700))
	h.File("config/media/config", "MEDIA_SONOS=127.0.0.40\n", 0o600)
	made := h.Path("b.txt")
	h.Beam("logs", "--bundle", "~/b.txt").Want(0, "wrote "+made+": look it over, then attach it\n", "")
	if !h.exists("b.txt") {
		t.Error("no bundle at ~/b.txt")
	}
	if h.exists(learned) {
		t.Error("it brought the old settings over (the learned file)")
	}
}

func TestBundle_YourNameAndNamesInOtherWords(t *testing.T) {
	// A name is replaced where it's a word of its own: "den" in "identity" tells nobody anything
	h := withBundle(t)
	h.put([]string{entry(1, "cast", "INFO", "pat and patio"), entry(2, "cast", "INFO", "den, identity, garden and den-2"),
		entry(3, "cast", "INFO", "Den in arc's search"), "Traceback: https://example.com/v\n"})
	out := h.Path("b.txt")
	h.with("LOGNAME=pat", "USER=pat").Beam("logs", "--bundle", out).WantMatch(0, `^wrote .*\n$`, "")
	want := entry(1, "cast", "INFO", "user and patio") + entry(2, "cast", "INFO", "tv2, identity, garden and den-2") +
		entry(3, "cast", "INFO", "Den in speaker1's search") + "Traceback: the link\n"
	if got := past(h.read("b.txt"), 5); got != want { // past the head and beam.log.1's line
		t.Errorf("the bundle's lines are\n%s\nwant\n%s", got, want)
	}
}

func TestBundle_RedactsNamesBeforeMigration(t *testing.T) {
	h := newHome(t)
	const oldPath = "config/beam/config"
	const old = "BEAM_TV_old_room='lg 127.0.0.20'\nBEAM_SPEAKER_old_amp='heos 127.0.0.30'\nBEAM_SONOS_old_arc=127.0.0.40\n"
	h.File(oldPath, old, 0o600)
	h.put([]string{entry(1, "cast", "INFO", "old_room old_amp old_arc at 127.0.0.20")})
	out := h.Path("b.txt")
	h.Beam("logs", "--bundle", out).Want(0, "wrote "+out+": look it over, then attach it\n", "")
	text := h.read("b.txt")
	if got, want := past(text, 5), entry(1, "cast", "INFO", "tv1 speaker1 speaker2 at ip1"); got != want {
		t.Errorf("the bundle's lines are\n%s\nwant\n%s", got, want)
	}
	if !strings.Contains(text, "other names and host names of one word may remain") {
		t.Error("the bundle omitted the warning about partial redaction")
	}
	if h.exists(config) || h.read(oldPath) != old {
		t.Error("writing the bundle migrated the settings")
	}
}
