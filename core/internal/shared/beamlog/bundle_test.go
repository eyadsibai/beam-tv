package beamlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bundled is BundleLines with settings that can be read, or aren't there.
func bundled(text string, keepIPs bool) []string {
	lines, err := BundleLines(text, keepIPs)
	if err != nil {
		panic(err)
	}
	return lines
}

func TestBundleLines(t *testing.T) {
	home := sandbox(t)
	t.Setenv("LOGNAME", "pat")
	conf := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "config"), []byte("BEAM_TV_living=\"lg 192.0.2.20\"\n"+
		"BEAM_TV_living_room=\"lg Receiver:80\"\nBEAM_TV_v=\"lg [fe80::2]:80\"\nBEAM_TV_l=\"lg localhost\"\n"+
		"BEAM_SONOS_arc=big-receiver\nBEAM_SONOS_living=192.0.2.40\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const head = "2026-12-11T10:00:00.000+0000 cast INFO [7] "
	for _, c := range []struct{ in, want string }{
		{"living living_room livings arc", "tv1 tv2 livings speaker1"},
		{"receiver RECEIVER big-receiver xreceiver localhost", "tvhost1 tvhost1 tvhost2 xreceiver localhost"},
		{"192.0.2.9,192.0.2.9:80 192.0.2.8", "ip1,ip1:80 ip2"},
		// a LAN's own: what the contract suite can't log (its seal takes loopback only)
		{"192.168.1.20 10.0.0.5 172.16.4.2 100.64.0.1", "ip1 ip2 ip3 ip4"},
		{"1.2.3.4.5 v1.2.3.4 1.2.3.4567", "1.2.3.4.5 v1.2.3.4 1.2.3.4567"},
		{"fe80::1 FE80::1 1:2:3:4 :: ::1", "ipv6-1 ipv6-1 ipv6-2 :: ipv6-3"},
		{"12:30:45 12:30 1:2:3", "12:30:45 12:30 1:2:3"},
		{"fe80::1%eth0 fe80::1%wl-:", "ipv6-1 ipv6-2-:"},
		{"tv.lan,TV.LAN my.example.com a.tvx _b.tv", "host1,host1 host2 a.tvx host3"},
		{"pat patio pat-2 Pat", "user patio pat-2 Pat"},
		{"at 192.0.2.9. And fe80::1. On my_tv.local... to TV.Lan.", "at ip1. And ipv6-1. On host1... to host2."},
		{"living.smith.lan. living.smith living", "host1. tv1.smith tv1"},
		{"02 00 00 aB 0c 1D, 02 00 00", "the MAC, 02 00 00"},
		{"BEAM_TV_living_room, BEAM_SONOS_arc+= BEAM_SPEAKER_gone BEAM_TV_gone $BEAM_TV_gone_x BEAM_TV_HOST BEAM_TV",
			"BEAM_TV_tv2, BEAM_SONOS_speaker1+= BEAM_SPEAKER_speaker3 BEAM_TV_tv5 $BEAM_TV_tv6 BEAM_TV_HOST BEAM_TV"},
	} {
		if got := bundled(head+c.in, false); len(got) != 1 || got[0] != head+c.want {
			t.Errorf("%q\n got %q\nwant %q", c.in, got, head+c.want)
		}
	}
	for in, want := range map[string]string{"192.0.2.9 and fe80::1": "192.0.2.9 and ipv6-1",
		"192.168.1.20 and fe80::1c2b%en0": "192.168.1.20 and ipv6-1"} {
		if got := bundled(head+in, true)[0]; got != head+want {
			t.Errorf("--keep-ips: %q, want %q", got, head+want)
		}
	}
	// A web request's path is the web's own words; anywhere else it's a file
	for part, want := range map[string]string{"web": "GET /api/key 200 in a file", "cast": "GET a file 200 in a file"} {
		in := "2026-12-11T10:00:00.000+0000 " + part + " INFO [7] "
		if got := bundled(in+"GET /api/key 200 in /x/y", false)[0]; got != in+want {
			t.Errorf("%s: %q", part, got)
		}
	}
	if got := bundled(strings.TrimSuffix(head, "cast INFO [7] ")+"web INFO [7] GET /secret 200 in 0.1s", false)[0]; strings.Contains(got, "secret") {
		t.Errorf("a path that isn't the web's own: %q", got)
	}
	if got := bundled("", false); len(got) != 0 {
		t.Errorf("an empty log: %q", got)
	}
}

func TestBundleNamesInsideOthers(t *testing.T) {
	home := sandbox(t)
	t.Setenv("LOGNAME", "p") // one letter isn't taken for a name: it's in too much
	conf := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "config"), []byte("BEAM_TV_a=\"lg den\"\nBEAM_TV_b=\"lg den\"\n"+
		"BEAM_TV_c=\"lg den.a1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const head = "2026-12-11T10:00:00.000+0000 cast INFO [7] "
	if got := bundled(head+"den den.a1 p", false)[0]; got != head+"tvhost1 tvhost2 p" {
		t.Errorf("%q", got)
	}
}

// TestBundleNamesLikeStandIns: a TV, a speaker or a user called what a bundle calls another.
func TestBundleNamesLikeStandIns(t *testing.T) {
	home := sandbox(t)
	t.Setenv("LOGNAME", "ip1")
	conf := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "config"), []byte("BEAM_TV_tv2=\"lg tv1\"\nBEAM_TV_living=\"lg 192.0.2.2\"\n"+
		"BEAM_TV_user=\"lg 192.0.2.3\"\nBEAM_TV_host1=\"lg 192.0.2.4\"\nBEAM_SONOS_tvhost1=192.0.2.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const head = "2026-12-11T10:00:00.000+0000 cast INFO [7] "
	for in, want := range map[string]string{
		"living then tv2":              "tv4 then tv3",
		"tv1 tv2":                      "tvhost2 tv3",
		"192.0.2.9 ip1 user":           "ip1 user1 tv5",
		"den.lan host1 tvhost1 fe80::": "host2 tv6 speaker1 ipv6-1",
		"192.0.2.9-TV.lan":             "host2", // what's left of a name beside an address goes, too
	} {
		if got := bundled(head+in, false)[0]; got != head+want {
			t.Errorf("%q: got %q, want %q", in, got, head+want)
		}
	}
}

// TestLongTextWithoutSpaces: the bash beam's redaction takes 25 s for some of these.
func TestLongTextWithoutSpaces(t *testing.T) {
	sandbox(t)
	for _, unit := range []string{"0", "a/", "a.", "a:", "'", "/", "x", "ab:", "1.1.1.1.", "http://a", "~/", "a@", "\"a", "token=", "é", "%2"} {
		in := strings.Repeat(unit, 200_000/len(unit))
		for name, do := range map[string]func(){
			"Redact": func() { Redact(in) },
			"bundle": func() { bundled("2026-12-11T10:00:00.000+0000 cast INFO [7] "+in, false) },
		} {
			start := time.Now()
			do()
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("%s of %q, 200,000 bytes: %s", name, unit, took)
			}
		}
	}
}

func TestBundleHomeIsATilde(t *testing.T) {
	// Redaction takes out every path, so it takes a home whose name isn't one to show it
	sandbox(t)
	t.Setenv("HOME", "homeword")
	if got := bundled("in homeword now", false)[0]; got != "in ~ now" {
		t.Errorf("%q", got)
	}
}

func TestBundleOverALinkToTheLog(t *testing.T) {
	home := sandbox(t)
	Log("cast", "INFO", "hello")
	link := filepath.Join(home, "link")
	if err := os.Symlink(Path(), link); err != nil {
		t.Fatal(err)
	}
	if _, err := Bundle(link, false); err == nil || !strings.Contains(err.Error(), "Beam's own log") {
		t.Errorf("a link to the log was written over: %v", err)
	}
	if !strings.Contains(read(t, Path()), "hello") {
		t.Error("the log was emptied")
	}
	if os.Getuid() != 0 {
		dir := filepath.Join(home, "ro")
		os.Mkdir(dir, 0o555)
		if _, err := Bundle(filepath.Join(dir, "b"), false); err == nil ||
			err.Error() != "can't write the bundle to "+dir+"/b: Permission denied" {
			t.Errorf("a folder nobody may write in: %v", err)
		}
	}
}

// TestBundleOfAHostWithANameInIt, which the TV's own name mustn't take a part of.
func TestBundleOfAHostWithANameInIt(t *testing.T) {
	home := sandbox(t)
	if err := os.MkdirAll(filepath.Join(home, "config", "beam"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "config", "beam", "config"), "BEAM_TV_living=\"lg living.smith\"\n")
	const head = "2026-12-11T10:00:00.000+0000 cast INFO [7] "
	if got := bundled(head+"living.smith living", false)[0]; got != head+"tvhost1 tv1" {
		t.Errorf("%q", got)
	}
}

// TestBundleWithoutTheSettings: it says the names are still in it, but a setting's goes.
// TestBundleNamesInShellCode: only a shell knows when these are set, but they're names all the same.
func TestBundleNamesInShellCode(t *testing.T) {
	home := sandbox(t)
	if err := os.MkdirAll(filepath.Join(home, "config", "beam"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "config", "beam", "config"),
		"if true; then BEAM_TV_den='lg x'; fi\ndeclare BEAM_SPEAKER_attic='heos y'\n")
	if got, err := BundleLines("den to attic, denim", false); err != nil || len(got) != 1 || got[0] != "tv1 to speaker1, denim" {
		t.Errorf("%q %v", got, err)
	}
}

func TestBundleWithoutTheSettings(t *testing.T) {
	home := sandbox(t)
	if err := os.MkdirAll(filepath.Join(home, "config", "beam"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "config", "beam", "config"), "BEAM_TV_den=\"lg x\"\n# \xff\n")
	Log("cast", "INFO", "den BEAM_TV_den")
	out := filepath.Join(home, "b")
	if _, err := Bundle(out, false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, out); !strings.Contains(got, "\n# The settings couldn't be read: ") || !strings.HasSuffix(got, " den BEAM_TV_tv1\n") {
		t.Errorf("%q", got)
	}
	write(t, filepath.Join(home, "config", "beam", "config"), "BEAM_TV_den=\"lg x\"\n")
	if _, err := Bundle(out, false); err != nil || strings.Contains(read(t, out), "couldn't be read") {
		t.Errorf("%v: %q", err, read(t, out))
	}
}
