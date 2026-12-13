package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
)

// setupBox is a home with conf for its config, a network with only these devices, and none of
// the programs setup may run: not this computer's firewall, sudo or bar. Every question needs a
// terminal, which a go test's stdin isn't; tests/contract/test_beam_setup.py answers them.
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
	findDevices = func(context.Context, string, io.Writer) []discover.Device { return devices }
}

func configNow(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(config.ConfigFile())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestSetup(t *testing.T) {
	tv := discover.Device{IP: "192.0.2.9", Kind: "dlna", Name: "Bravia", CanCast: true}
	arc := discover.Device{IP: "192.0.2.16", Kind: "sonos", Name: "Living Room"}
	den := discover.Device{IP: "192.0.2.17", Kind: "heos", Name: "Den"}
	const box = "BEAM_TV=box\nBEAM_TV_box='dlna 192.0.2.40'\n"
	for _, c := range []struct {
		name, conf   string
		args         []string
		found        []discover.Device
		code         int
		after        string
		stdout, says string
	}{
		{"a TV", "", nil, []discover.Device{tv}, 0, "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n", "\ndone. Try: beam status\n", "setting up Bravia (192.0.2.9) as dlna\n"},
		{"a TV beside another", box, nil, []discover.Device{tv}, 0, "BEAM_TV=dlna\nBEAM_TV_box='dlna 192.0.2.40'\nBEAM_TV_dlna='dlna 192.0.2.9'\n", "\n* dlna ", ""},
		{"its speaker", "", nil, []discover.Device{tv, arc}, 0, "BEAM_TV_dlna='dlna 192.0.2.9 sonos=living_room'\nBEAM_TV=dlna\nBEAM_SONOS_living_room=192.0.2.16\n", "", ""},
		{"two speakers", "", nil, []discover.Device{tv, arc, den}, 0, "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\nBEAM_SONOS_living_room=192.0.2.16\nBEAM_SPEAKER_den='heos 192.0.2.17'\n", "", ""},
		{"a speaker's address", box, []string{"192.0.2.17"}, []discover.Device{tv, arc, den}, 0, "BEAM_TV=box\nBEAM_TV_box='dlna 192.0.2.40 speaker=den'\nBEAM_SPEAKER_den='heos 192.0.2.17'\n", "found speakers but no TV", ""},
		{"two TVs", box, nil, []discover.Device{tv, {IP: "192.0.2.14", Kind: "chromecast", Name: "Den TV"}}, 1, box, "  2) Den TV — 192.0.2.14  (Google Cast: casting, volume)\n", "beam: found 2 TVs; pick one: beam setup <ip>\n"},
		{"nothing", box, nil, nil, 1, box, "", "beam: no TV found. "},
		{"nothing there", box, []string{"192.0.2.8"}, []discover.Device{tv}, 1, box, "", "beam: 192.0.2.8 didn't answer as a TV or speaker."},
		{"an odd address", "", []string{"\x1b[2J$(id)"}, nil, 1, "", "", "beam: [2J$(id) didn't answer"},
		{"help", box, []string{"--help"}, []discover.Device{tv}, 0, box, setupHelp, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupBox(t, c.conf, c.found...)
			code, out, errs, _, handed := runBeam(t, append([]string{"setup"}, c.args...)...)
			if code != c.code || handed || !strings.Contains(out, c.stdout) || !strings.Contains(errs, c.says) {
				t.Errorf("exit %d, handed back %v\n%s\n%s", code, handed, out, errs)
			}
			if got := configNow(t); got != c.after {
				t.Errorf("the config:\n%s", got)
			}
		})
	}
}

// Nothing of a TV that isn't there after all stays (127.0.0.9: nobody listens).
func TestSetupOfOneThatDoesntAnswer(t *testing.T) {
	for _, kind := range []string{"lg", "samsung", "androidtv"} {
		for _, conf := range []string{"", "BEAM_TV_box='dlna 192.0.2.40'\n", "BEAM_TV_old='" + kind + " 127.0.0.9 speaker=den'\n"} {
			setupBox(t, conf, discover.Device{IP: "127.0.0.9", Kind: kind, Name: "TV"})
			code, _, errs, _, _ := runBeam(t, "setup")
			if got := configNow(t); code != 1 || got != conf || !strings.Contains(errs, "run beam setup again\n") {
				t.Errorf("%s: exit %d, %q\n%s", kind, code, got, errs)
			}
		}
	}
}

func TestFreshName(t *testing.T) {
	for _, c := range []struct {
		text, want string
		taken      []string
	}{
		{"Living Room", "living_room", nil}, {"Living Room", "living_room3", []string{"living_room", "living_room2"}},
		{"", "tv", nil}, {"$(id)", "id", nil}, {"客厅", "tv", nil}, {"../x\n", "x", nil},
	} {
		if got := freshName(c.text, "tv", c.taken); got != c.want {
			t.Errorf("%q: %q", c.text, got)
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
	setupBox(t, "BEAM_TV=box\nBEAM_TV_box='dlna 192.0.2.40'\nBEAM_TV_desk='cec auto'\n")
	want := "ufw isn't running, so nothing is blocked.\n"
	if runtime.GOOS == "darwin" {
		want = "On a Mac there's nothing to add: the first time cast serves a video, macOS asks\nwhether python3 may accept incoming connections. Allow it.\n"
	}
	for _, c := range []struct {
		args       []string
		code       int
		want, says string
	}{
		{[]string{"firewall"}, 0, want, ""}, {[]string{"firewall", "remove"}, 0, want, ""},
		{[]string{"-t", "desk", "firewall"}, 0, "desk is controlled over HDMI-CEC, with no network, so there's nothing to let through.\n", ""},
		{[]string{"firewall", "open"}, 1, "", "beam: usage: beam firewall [remove]\n"},
		{[]string{"wait-tv", "-1"}, 1, "", "beam: usage: beam wait-tv [seconds]\n"},
	} {
		if code, out, errs, _, handed := runBeam(t, c.args...); code != c.code || out != c.want || errs != c.says || handed {
			t.Errorf("%v: exit %d, %q %q", c.args, code, out, errs)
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
