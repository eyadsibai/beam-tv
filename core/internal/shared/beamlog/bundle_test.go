package beamlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
		{"1.2.3.4.5 v1.2.3.4 1.2.3.4567", "1.2.3.4.5 v1.2.3.4 1.2.3.4567"},
		{"fe80::1 FE80::1 1:2:3:4 :: ::1", "ipv6-1 ipv6-1 ipv6-2 :: ipv6-3"},
		{"12:30:45 12:30 1:2:3", "12:30:45 12:30 1:2:3"},
		{"fe80::1%eth0 fe80::1%wl-:", "ipv6-1 ipv6-2-:"},
		{"tv.lan,TV.LAN my.example.com a.tvx _b.tv", "host1,TV.LAN host2 a.tvx _b.tv"},
		{"pat patio pat-2 Pat", "user patio pat-2 Pat"},
	} {
		if got := BundleLines(head+c.in, false); len(got) != 1 || got[0] != head+c.want {
			t.Errorf("%q\n got %q\nwant %q", c.in, got, head+c.want)
		}
	}
	if got := BundleLines(head+"192.0.2.9 and fe80::1", true)[0]; got != head+"192.0.2.9 and ipv6-1" {
		t.Errorf("--keep-ips: %q", got)
	}
	// A web request's path is the web's own words; anywhere else it's a file
	for part, want := range map[string]string{"web": "GET /api/key 200 in a file", "cast": "GET a file 200 in a file"} {
		in := "2026-12-11T10:00:00.000+0000 " + part + " INFO [7] "
		if got := BundleLines(in+"GET /api/key 200 in /x/y", false)[0]; got != in+want {
			t.Errorf("%s: %q", part, got)
		}
	}
	if got := BundleLines(strings.TrimSuffix(head, "cast INFO [7] ")+"web INFO [7] GET /secret 200 in 0.1s", false)[0]; strings.Contains(got, "secret") {
		t.Errorf("a path that isn't the web's own: %q", got)
	}
	if got := BundleLines("", false); len(got) != 0 {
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
	if got := BundleLines(head+"den den.a1 p", false)[0]; got != head+"tvhost1 tvhost2 p" {
		t.Errorf("%q", got)
	}
}

func TestBundleHomeIsATilde(t *testing.T) {
	// Redaction takes out every path, so it takes a home whose name isn't one to show it
	sandbox(t)
	t.Setenv("HOME", "homeword")
	if got := BundleLines("in homeword now", false)[0]; got != "in ~ now" {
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
