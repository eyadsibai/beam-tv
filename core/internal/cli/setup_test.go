package cli

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// setupBox is a home with conf for its config, a network with only these devices, and none of
// the programs setup may run: not this computer's firewall, sudo or bar. Every question needs a
// terminal, which a go test's stdin isn't; core/internal/contract/setup answers them.
func setupBox(t *testing.T, conf string, devices ...discover.Device) {
	t.Helper()
	sandbox(t, conf)
	t.Setenv("PATH", t.TempDir())
	for _, program := range []string{"sudo", "ufw", "systemctl", "omarchy", "cec-client", "androidtv", "bash"} {
		if p, err := exec.LookPath(program); err == nil {
			t.Fatal(p)
		}
	}
	if onTerminal(os.Stdin) {
		t.Skip("stdin is a terminal")
	}
	was := findDevices
	t.Cleanup(func() { findDevices = was })
	findDevices = func(context.Context, string, io.Writer) ([]discover.Device, bool, error) { return devices, false, nil }
}

func configNow(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(config.ConfigFile())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func readTestSettings(t *testing.T, text string) *config.Dict {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := config.ReadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSetup(t *testing.T) {
	tv := discover.Device{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia", CanCast: true}
	arc := discover.Device{IP: "192.0.2.16", Kind: "sonos", Name: "Living Room"}
	den := discover.Device{IP: "192.0.2.17", Kind: "heos", Name: "Den"}
	const box = "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n"
	for _, c := range []struct {
		name, conf   string
		args         []string
		found        []discover.Device
		code         int
		after        string
		stdout, says string
	}{
		{"a TV", "", nil, []discover.Device{tv}, 0, "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n", "\ndone. Try: rimokon status\n", "setting up Bravia (192.0.2.9) as dlna\n"},
		{"a TV beside another", box, nil, []discover.Device{tv}, 0, "default = 'dlna'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n", "\n* dlna ", ""},
		{"its speaker", "", nil, []discover.Device{tv, arc}, 0, "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\nspeaker = 'living_room'\n[speaker.living_room]\nkind = 'sonos'\nhost = '192.0.2.16'\n", "", ""},
		{"two speakers", "", nil, []discover.Device{tv, arc, den}, 0, "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n[speaker.living_room]\nkind = 'sonos'\nhost = '192.0.2.16'\n[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\n", "", ""},
		{"a speaker's address", box, []string{"192.0.2.17"}, []discover.Device{tv, arc, den}, 0, "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\nspeaker = 'den'\n[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\n", "found speakers but no TV", ""},
		{"two TVs", box, nil, []discover.Device{tv, {IP: "192.0.2.14", Kind: "chromecast", Name: "Den TV"}}, 1, box, "  2) Den TV — 192.0.2.14  (Google Cast: casting, volume)\n", "rimokon: found 2 TVs; pick one: rimokon setup <ip>\n"},
		{"nothing", box, nil, nil, 1, box, "", "rimokon: no TV found. "},
		{"nothing there", box, []string{"192.0.2.8"}, []discover.Device{tv}, 1, box, "", "rimokon: 192.0.2.8 didn't answer as a TV or speaker."},
		{"an odd address", "", []string{"\x1b[2J$(id)"}, nil, 1, "", "", "rimokon: '[2J$(id)' isn't an address"},
		{"a name", box, []string{"tv.local"}, []discover.Device{tv}, 1, box, "", "rimokon: 'tv.local' isn't an address"},
		{"spaces", "", []string{" 192.0.2.9 "}, []discover.Device{tv}, 0, "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n", "", ""},
		{"help", box, []string{"--help"}, []discover.Device{tv}, 0, box, setupHelp, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupBox(t, c.conf, c.found...)
			code, out, errs, _ := runBeam(t, append([]string{"setup"}, c.args...)...)
			if code != c.code || !strings.Contains(out, c.stdout) || !strings.Contains(errs, c.says) {
				t.Errorf("exit %d\n%s\n%s", code, out, errs)
			}
			if got := configNow(t); got != c.after {
				t.Errorf("the config:\n%s", got)
			}
		})
	}
}

func TestSetupKeepsAndReportsMissingSpeaker(t *testing.T) {
	const conf = "[speaker.den]\nkind = 'sonos'\nhost = '127.77.0.2'\n"
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"whole search", nil, true},
		{"that speaker", []string{"127.77.0.2"}, true},
		{"another address", []string{"127.77.0.3"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupBox(t, conf)
			_, out, errs, _ := runBeam(t, append([]string{"setup"}, tc.args...)...)
			if got := configNow(t); got != conf {
				t.Fatalf("saved speaker changed: %q", got)
			}
			said := strings.Contains(out+errs, "saved speaker 'den' wasn't found; keeping it")
			if said != tc.want {
				t.Errorf("missing-speaker message: %v, want %v\n%s\n%s", said, tc.want, out, errs)
			}
		})
	}
}

func TestSetupKeepsSavedMemberOfDiscoveredSpeakerGroup(t *testing.T) {
	const conf = "[speaker.den]\nkind = 'sonos'\nhost = '127.77.0.2'\n"
	setupBox(t, conf, discover.Device{IP: "127.77.0.3", Kind: "sonos", Name: "Lounge", Members: []discover.Member{{IP: "127.77.0.2", Name: "Den"}}})
	code, out, errs, _ := runBeam(t, "setup")
	if code != 0 || configNow(t) != conf || strings.Contains(out+errs, "wasn't found") || strings.Contains(out, "save the speakers found") {
		t.Fatalf("known group member was treated as a new or missing speaker: code %d, config %q\n%s\n%s", code, configNow(t), out, errs)
	}
}

func TestSpeakerGroupPrefersMatchingSavedKind(t *testing.T) {
	const conf = "[speaker.wrong_kind]\nkind = 'heos'\nhost = '127.77.0.3'\n[speaker.member]\nkind = 'sonos'\nhost = '127.77.0.2'\n"
	group := discover.Device{IP: "127.77.0.3", Kind: "sonos", Members: []discover.Member{{IP: "127.77.0.2", Name: "Den"}}}
	if got := namesOf(readTestSettings(t, conf), nil)(group); got != "member" {
		t.Errorf("confirmed Sonos group matched the wrong saved speaker: %q", got)
	}
	if got := namesOf(readTestSettings(t, conf+"[speaker.leader]\nkind = 'sonos'\nhost = '127.77.0.3'\n"), nil)(group); got != "leader" {
		t.Errorf("confirmed leader did not take precedence: %q", got)
	}
}

// Nothing of a TV that isn't there after all stays (the local TCP ports refuse).
func TestSetupOfOneThatDoesntAnswer(t *testing.T) {
	host := refuseSetupPorts(t, 3001, 8001, 8002, 6466, 6467)
	for _, kind := range []string{"lg", "samsung", "androidtv"} {
		for _, conf := range []string{"", "[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n", "[tv.old]\nkind = '" + kind + "'\nhost = '" + host + "'\nspeaker = 'den'\n"} {
			setupBox(t, conf, discover.Device{IP: host, Kind: kind, Name: "TV"})
			code, _, errs, _ := runBeam(t, "setup")
			if got := configNow(t); code != 1 || got != conf || !strings.Contains(errs, "run rimokon setup again\n") {
				t.Errorf("%s: exit %d, %q\n%s", kind, code, got, errs)
			}
		}
	}
}

// A paired Android TV that takes longer to answer than beam status gives it isn't asked to pair.
func TestSetupOfASlowAndroidTV(t *testing.T) {
	cert, key, err := remotev2.MakeIdentity("Beam")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(cert)
	known, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	tv, err := atvremote.Start(atvremote.Options{Paired: []*x509.Certificate{known}})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	// What's between them holds the first connection for longer than that
	slow, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	go func() {
		for wait := 4500 * time.Millisecond; ; wait = 0 {
			in, err := slow.Accept()
			if err != nil {
				return
			}
			go func() {
				defer in.Close()
				time.Sleep(wait)
				out, err := net.Dial("tcp", net.JoinHostPort(tv.Host(), strconv.Itoa(tv.APIPort())))
				if err != nil {
					return
				}
				defer out.Close()
				go io.Copy(out, in)
				io.Copy(in, out)
			}()
		}
	}()
	conf := fmt.Sprintf("default = 'den'\n[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\napi_port = %d\npair_port = %d\nmac = '%s'\n",
		slow.Addr().(*net.TCPAddr).Port, tv.PairPort(), tv.MAC())
	setupBox(t, conf, discover.Device{IP: "127.0.0.1", Kind: "androidtv", Name: "TV"})
	if err := os.MkdirAll(config.KeysDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"androidtv-cert.pem": cert, "androidtv-key.pem": key} {
		if err := os.WriteFile(config.SecretFile(name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, _, errs, _ := runBeam(t, "setup")
	// Setup may read which TV is there at the pair port (#252); it asks no pairing
	if got := configNow(t); code != 0 || got != conf || strings.Contains(errs, "pairing") || tv.State().PairRequests != 0 {
		t.Errorf("exit %d, %d pairing requests\n%s\n%s", code, tv.State().PairRequests, errs, got)
	}
}

// A TV of another kind at a saved one's address isn't that one: without a terminal to ask on it
// gets a name of its own. The next time, that's the one it's known by.
func TestSetupOfAnotherTVAtTheAddress(t *testing.T) {
	refuseLocalPorts(t, "127.0.0.1", 3001, 8001, 8002)
	const old = "default = 'den'\n[tv.den]\nmac = '02:00:00:00:00:09'\nspeaker = 'kit'\nkind = 'lg'\nhost = '127.0.0.1'\n"
	tv := discover.Device{IP: "127.0.0.1", Kind: "samsung", Name: "TV"}
	setupBox(t, old, tv)
	// Nobody answers there, so it isn't paired
	if code, _, errs, _ := runBeam(t, "setup"); code != 1 || !strings.Contains(errs, "setting up TV (127.0.0.1) as samsung\n") || configNow(t) != old {
		t.Errorf("exit %d\n%s\n%s", code, errs, configNow(t))
	}
	s := readTestSettings(t, old+"[tv.samsung]\nkind = 'samsung'\nhost = '127.0.0.1'\n")
	for kind, want := range map[string]string{"samsung": "samsung", "lg": "den", "androidtv": "den"} {
		if got := namesOf(s, nil)(discover.Device{IP: "127.0.0.1", Kind: kind}); got != want {
			t.Errorf("%s is %s", kind, got)
		}
	}
	s = readTestSettings(t, "[tv.hall]\nkind = 'samsung'\nhost = '127.0.0.1'\n[tv.den]\nhost = '127.0.0.1'\n")
	if got := namesOf(s, nil)(discover.Device{IP: "127.0.0.1", Kind: "lg"}); got != "den" {
		t.Errorf("a TV saved without its kind is an LG: got %s", got)
	}
}

func TestFreshName(t *testing.T) {
	for _, c := range []struct {
		text, want string
		taken      []string
	}{
		{"Living Room", "living_room", nil}, {"Living Room", "living_room3", []string{"living_room", "living_room2"}},
		{"Salon d'été", "salon_d_ete", nil}, {"Küche", "kuche", nil},
		{"", "tv", nil}, {"$(id)", "id", nil}, {"客厅", "tv", nil}, {"غرفة", "tv", nil}, {"../x\n", "x", nil},
	} {
		if got := freshName(c.text, "tv", c.taken); got != c.want {
			t.Errorf("%q: %q", c.text, got)
		}
	}
}

func TestSetupName(t *testing.T) {
	for _, c := range []struct {
		in                         string
		want                       string
		folded, dropped, truncated bool
	}{
		{"den", "den", false, false, false},
		{"Den Screen", "den_screen", false, false, false},
		{"Salon d'été", "salon_d_ete", true, false, false},
		{"Salon d'e\u0301te\u0301", "salon_d_ete", true, false, false}, // NFD
		{"Küche", "kuche", true, false, false},
		{"Straße", "strasse", true, false, false},
		{"Łódź", "lodz", true, false, false},
		{"Ǿ ŀ ŋ ǽ ſ ƒ Ǳ ǉ ǌ", "o_l_n_ae_s_f_dz_lj_nj", true, false, false},
		{"ﬁlm ﬂoor ＴＶ", "film_floor_tv", true, false, false},
		{"📺 tv", "tv", false, true, false},
		{"📺", "", false, true, false},
		{"客厅", "", false, true, false},
		{"غرفة", "", false, true, false},
		{"кухня", "", false, true, false},
		{"!!!", "", false, false, false},
		{"TV 客厅", "tv", false, true, false},
		{"غرفة 1", "1", false, true, false},
		{"Salon d'été 客厅", "salon_d_ete", true, true, false},
		{"a_very_long_living_room_tv", "a_very_long_living_room", false, false, true},
		{"a_very_long_living_room_tv 客厅", "a_very_long_living_room", false, true, true},
	} {
		got, folded, dropped, truncated := config.SlugInfo(c.in)
		if got != c.want || folded != c.folded || dropped != c.dropped || truncated != c.truncated {
			t.Errorf("SlugInfo(%q) = (%q, folded=%v, dropped=%v, truncated=%v), want (%q, folded=%v, dropped=%v, truncated=%v)",
				c.in, got, folded, dropped, truncated, c.want, c.folded, c.dropped, c.truncated)
		}
	}
}

func TestChoice(t *testing.T) {
	for answer, want := range map[string]int{"1": 0, "3": 2, "4": -1, "0": -1, "-1": -1, "+1": -1, "": -1, "x": -1, "99999999999999999999": -1} {
		if got := choice(answer, 3); got != want {
			t.Errorf("%q: %d", answer, got)
		}
	}
}

// With no ufw (and on a Mac) there's nothing to do, and nothing is run as root.
func TestFirewallWithoutUfw(t *testing.T) {
	setupBox(t, "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n")
	want := "not checked: systemctl isn't there to ask.\n" // (nor is ufw)
	if runtime.GOOS == "darwin" {
		want = "On a Mac there's nothing to add. When macOS asks about incoming connections,\n" +
			"allow rimokon for casting.\n"
	}
	for _, c := range []struct {
		args       []string
		code       int
		want, says string
	}{
		{[]string{"firewall"}, 0, want, ""}, {[]string{"firewall", "remove"}, 0, want, ""},
		{[]string{"-t", "desk", "firewall"}, 0, "desk is controlled over HDMI-CEC, with no network, so there's nothing to let through.\n", ""},
		{[]string{"firewall", "open"}, 1, "", "rimokon: usage: rimokon firewall [remove]\n"},
		{[]string{"wait-tv", "-1"}, 1, "", "rimokon: usage: rimokon wait-tv [seconds]\n"},
		{[]string{"wait-tv", "1.5"}, 1, "", "rimokon: usage: rimokon wait-tv [seconds]\n"}, // the contract tests' seal reads 1.5 as 1.0.0.5
	} {
		if code, out, errs, _ := runBeam(t, c.args...); code != c.code || out != c.want || errs != c.says {
			t.Errorf("%v: exit %d, %q %q", c.args, code, out, errs)
		}
	}
}

// Only an address in numbers goes to sudo: a TV set up by name, or with what the shell would run,
// is said instead. Here, not in the contract tests (core/internal/contract/setup), whose seal
// refuses a config with such a TV in it.
func TestFirewallOnlyAnAddressInNumbers(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("on a Mac there's no ufw")
	}
	setupBox(t, "")
	bin := os.Getenv("PATH")
	ran := filepath.Join(t.TempDir(), "ran")
	for name, script := range map[string]string{"ufw": "exit 1", "systemctl": `[ "$*" = "is-active -q ufw" ]`,
		"sudo": `echo "$*" >> '` + ran + "'"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, host := range []string{"den.local", "192.0.2.9;id", "$(id)", "--help", "fe80::1%eth0"} {
		if err := os.WriteFile(config.ConfigFile(), []byte("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = "+strconv.Quote(host)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errs, _ := runBeam(t, "firewall")
		if want := "rimokon: box is set up as " + host + "; a firewall rule needs its address, in numbers (or run: rimokon setup)\n"; code != 1 || out != "" || errs != want {
			t.Errorf("%s: exit %d, %q %q", host, code, out, errs)
		}
		t.Setenv("CAST_HOST", host)
		code, out, errs, _ = runBeam(t, "firewall")
		if want := "rimokon: CAST_HOST is " + host + "; a firewall rule needs an address in numbers\n"; code != 1 || out != "" || errs != want {
			t.Errorf("CAST_HOST=%s: exit %d, %q %q", host, code, out, errs)
		}
		t.Setenv("CAST_HOST", "")
		if _, err := os.Stat(ran); err == nil {
			t.Fatalf("%s: sudo ran", host)
		}
	}
}

// What's shown before sudo asks for a password is the command, word for word.
func TestSudoSaysWhatItRuns(t *testing.T) {
	setupBox(t, "")
	b := &beam{stdout: io.Discard, stderr: &strings.Builder{}}
	if b.sudo(context.Background(), io.Discard, "ufw", "allow", "a b", "$(id)") {
		t.Error("there's no sudo here")
	}
	if got := fmt.Sprint(b.stderr); !regexp.MustCompile(`^running:  sudo ufw allow 'a b' '\$\(id\)'\n$`).MatchString(got) {
		t.Errorf("%q", got)
	}
}

// Once a TV is half set up, signals after the first are dropped until everything is back; before
// and after that, the next one ends beam.
func TestUndoable(t *testing.T) {
	resets := 0
	reset := func() { resets++ }
	var before undoable
	if before.stop(reset) || resets != 1 || before.begin() {
		t.Error("a signal before: nothing to undo, and nothing begins any more")
	}
	resets = 0
	var during undoable
	if !during.begin() || !during.stop(reset) || resets != 0 {
		t.Error("a signal during: the next ones have to wait")
	}
	during.end()
	during.end()
	if resets != 1 {
		t.Errorf("reset %d times", resets)
	}
	var after undoable
	after.begin()
	after.end()
	if after.stop(reset) || resets != 2 {
		t.Error("a signal after")
	}
}

func TestPutBack(t *testing.T) {
	was := restoreTime
	t.Cleanup(func() { restoreTime = was })
	never := make(chan error)
	for _, c := range []struct {
		restore func() error
		isNew   bool
		says    string
	}{
		{func() error { return nil }, true, ""},
		{func() error { return syscall.ENOSPC }, true, "rimokon: couldn't put the settings back as they were: no space left on device\n" +
			"den may still be there, half set up; to take it out: rimokon forget den\n"},
		{func() error { return syscall.ENOSPC }, false, "rimokon: couldn't put the settings back as they were: no space left on device\n" +
			"den may have to be paired again: rimokon setup 192.0.2.40\n"},
		{func() error { return <-never }, true, "rimokon: couldn't put the settings back as they were: they're still in use after 20ms\n" +
			"den may still be there, half set up; to take it out: rimokon forget den\n"},
	} {
		restoreTime = time.Minute
		if strings.Contains(c.says, "20ms") {
			restoreTime = 20 * time.Millisecond
		}
		errs := &strings.Builder{}
		(&beam{stderr: errs}).putBack(c.restore, "den", "192.0.2.40", c.isNew)
		if errs.String() != c.says {
			t.Errorf("%q", errs)
		}
	}
}

func TestSameTV(t *testing.T) {
	was := macOf
	t.Cleanup(func() { macOf = was })
	macOf = func(string) string { return "02:00:00:00:00:09" }
	for _, c := range []struct {
		line string
		d    discover.Device
		want bool
	}{
		{"lg 192.0.2.40 mac=02:00:00:00:00:09", discover.Device{Kind: "lg"}, true},
		{"lg 192.0.2.40 mac=02:00:00:00:00:0a", discover.Device{Kind: "lg"}, false},
		{"lg 192.0.2.40", discover.Device{Kind: "lg"}, false}, // it can't be told
		{"lg 192.0.2.40 mac=02:00:00:00:00:09", discover.Device{Kind: "androidtv"}, false},
		{"androidtv 192.0.2.40 cast=" + strings.Repeat("f", 32), discover.Device{Kind: "androidtv", Cast: strings.Repeat("f", 32)}, true},
		{"androidtv 192.0.2.40 cast=yes", discover.Device{Kind: "androidtv", Cast: "yes"}, false},
		{"androidtv 192.0.2.40", discover.Device{Kind: "androidtv"}, false},
	} {
		_, all := config.TVs(config.ParseSettings("BEAM_TV_den='" + c.line + "'\n"))
		if got, _ := compareTV(all["den"], c.d); got != c.want {
			t.Errorf("%s: %v", c.line, got)
		}
	}
}

func TestNameTaken(t *testing.T) {
	for _, c := range []struct{ line, kind, host, want string }{
		{"lg 192.0.2.7", "lg", "192.0.2.7", "you already have a TV named den (lg at 192.0.2.7). Replace it with this one?"},
		{"lg 192.0.2.7", "lg", "192.0.2.8", "den is already saved (lg at 192.0.2.7). Is this the same TV, at a new address?"},
		{"lg", "lg", "192.0.2.8", "den is already saved (lg). Is this the same TV, at a new address?"},
		{"lg 192.0.2.7", "androidtv", "192.0.2.7", "you already have a TV named den (lg at 192.0.2.7). Replace it with this one?"},
		{"chromecast 192.0.2.7", "chromecast", "192.0.2.7", "you already have a TV named den (chromecast at 192.0.2.7). Replace it with this one?"},
		{"chromecast 192.0.2.7", "chromecast", "192.0.2.8", "den is already saved (chromecast at 192.0.2.7). Is this the same TV, at a new address?"},
		{"lg", "androidtv", "192.0.2.7", "you already have a TV named den (lg). Replace it with this one?"},
	} {
		_, all := config.TVs(config.ParseSettings("BEAM_TV_den='" + c.line + "'\n"))
		found := discover.Device{Kind: c.kind, IP: c.host}
		if got := nameTaken("den", all["den"], found); got != c.want {
			t.Errorf("%s: %q", c.line, got)
		}
	}
}

// The guest network is a likely cause only when nothing at all answered the search (#758).
func TestSetupWhenNothingAnswers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		quiet bool
		want  string
	}{
		{"nothing at all", nil, true, "Nothing answered on this network.\nLikely: the TV is off, or this is a guest network or a router that keeps devices apart.\n" +
			"Try: turn the TV on and use the same Wi-Fi as the TV.\nrimokon: no TV found; run rimokon setup again, or: rimokon setup <tv ip>\n"},
		{"something else did", nil, false, "rimokon: no TV found. Turn the TV on, make sure it's on the same network (not a guest one), then try again, or: rimokon setup <tv ip>\n"},
		{"at an address", []string{"127.0.0.9"}, true, "rimokon: 127.0.0.9 didn't answer as a TV or speaker. Is it on, and on this network?\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupBox(t, "")
			findDevices = func(context.Context, string, io.Writer) ([]discover.Device, bool, error) { return nil, tc.quiet, nil }
			if code, _, errs, _ := runBeam(t, append([]string{"setup"}, tc.args...)...); code != 1 || errs != tc.want {
				t.Errorf("exit %d, %q", code, errs)
			}
		})
	}
}
