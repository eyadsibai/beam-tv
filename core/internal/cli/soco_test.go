package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// soco puts a stand-in for soco-cli's sonos on the PATH.
func soco(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sonos"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestSoco(t *testing.T) {
	sandbox(t, "BEAM_SONOS_arc=127.0.0.1\n")
	soco(t, `printf '%s|' "$@" "$PYTHONUNBUFFERED"; printf 'a\tb\033[31m\rc\177\n\303\251'; printf 'oh\007 no\n' >&2; exit 3`)
	code, out, errs, b, handed := runBeam(t, "sonos", "play_uri", "a b", "")
	if code != 3 || out != "127.0.0.1|play_uri|a b||1|a\tb[31mc\n\u00e9" || errs != "oh no\n" || handed {
		t.Errorf("exit %d %q %q, handed back %v", code, out, errs, handed)
	}
	if b.logErr == "" || strings.Contains(b.logErr, "oh") {
		t.Errorf("logged %q", b.logErr)
	}
	soco(t, "exit 0\n")
	if code, _, _, b, _ := runBeam(t, "sonos", "pause"); code != 0 || b.logErr != "" {
		t.Errorf("exit %d, logged %q", code, b.logErr)
	}
	soco(t, "kill -TERM $$\n")
	if code, _, _, _, _ := runBeam(t, "sonos", "pause"); code != 143 {
		t.Errorf("ended by a signal: exit %d", code)
	}
	t.Setenv("PATH", t.TempDir())
	code, _, errs, _, _ = runBeam(t, "sonos", "pause")
	if want := "beam: beam sonos knows volume, relative_volume, mute and playback; for 'pause', install soco-cli\n"; code != 1 || errs != want {
		t.Errorf("without soco-cli: exit %d %q", code, errs)
	}
}

// A signal goes on to soco-cli, whose own end is beam's; but not a Ctrl-C at the terminal,
// which has reached it already.
func TestSocoIsToldToStop(t *testing.T) {
	sandbox(t, "BEAM_SONOS_arc=127.0.0.1\n")
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("READY", ready)
	soco(t, `trap 'echo term; exit 7' TERM; trap 'echo int; exit 8' INT; : >"$READY"
i=0; while [ $i -lt 100 ]; do [ -e "$READY.end" ] && echo untold && exit 0; sleep 0.1; i=$((i+1)); done`)
	was := inForeground
	defer func() { inForeground = was }()
	for _, c := range []struct {
		sig        syscall.Signal
		foreground bool
		code       int
		out        string
	}{
		{syscall.SIGTERM, false, 7, "term\n"}, {syscall.SIGTERM, true, 7, "term\n"},
		{syscall.SIGINT, false, 8, "int\n"}, {syscall.SIGINT, true, 0, "untold\n"},
	} {
		os.Remove(ready)
		os.Remove(ready + ".end")
		inForeground = func() bool { return c.foreground }
		go func() {
			for range 100 {
				if _, err := os.Stat(ready); err == nil {
					syscall.Kill(os.Getpid(), c.sig)
					time.Sleep(500 * time.Millisecond)
					os.WriteFile(ready+".end", nil, 0o600)
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		}()
		if code, out, errs, _, _ := runBeam(t, "sonos", "track_follow"); code != c.code || out != c.out {
			t.Errorf("%v, foreground %v: exit %d %q %q", c.sig, c.foreground, code, out, errs)
		}
	}
}

// A sonos on the PATH that can't be run is said so.
func TestSocoThatCannotRun(t *testing.T) {
	sandbox(t, "BEAM_SONOS_arc=127.0.0.1\n")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sonos"), []byte("#!/nowhere/python\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	code, _, errs, b, _ := runBeam(t, "sonos", "pause")
	if want := "beam: can't run soco-cli's sonos: [Errno 2] No such file or directory"; code != 1 || !strings.HasPrefix(errs, want) || b.logErr != "" {
		t.Errorf("exit %d %q, logged %q", code, errs, b.logErr)
	}
}

func TestWithoutControls(t *testing.T) {
	var all []byte
	for i := range 256 {
		all = append(all, byte(i))
	}
	var b bytes.Buffer
	n, err := withoutControls{&b}.Write(all)
	if want := "\t\n" + string(all[0x20:0x7f]) + string(all[0x80:]); n != 256 || err != nil || b.String() != want {
		t.Errorf("%d %v %q", n, err, b.String())
	}
}

func TestSpeakerLine(t *testing.T) {
	all := device.SpeakerAnswered{Volume: true, Mute: true, Playback: true}
	for _, c := range []struct {
		kind string
		st   device.SpeakerStatus
		want string
	}{
		{"sonos", device.SpeakerStatus{Volume: device.Volume{Level: 25}, Playback: "PLAYING", Answered: all}, "sonos:   volume 25, PLAYING"},
		{"sonos", device.SpeakerStatus{Volume: device.Volume{Muted: true}, Answered: device.SpeakerAnswered{Mute: true}}, "sonos:   volume ?, muted, ?"},
		{"sonos", device.SpeakerStatus{}, "sonos:   volume ?, ?"},
		{"heos", device.SpeakerStatus{Volume: device.Volume{Muted: true}, Playback: "STOPPED", Answered: all}, "heos:    volume 0, muted, STOPPED"},
		{"musiccast", device.SpeakerStatus{Volume: device.Volume{Level: 100}, Answered: all}, "musiccast: volume 100"},
		{"zigbee", device.SpeakerStatus{}, "zigbee:  volume ?"},
	} {
		if got := speakerLine(c.kind, c.st); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// beam status has the speaker's line whatever becomes of it; a speaker that fails is
// reported there, and why goes to the log only, in Beam's own words.
func TestStatusWithASpeaker(t *testing.T) {
	home := sandbox(t, "BEAM_LOG_DEBUG=1\nBEAM_TV=living\nBEAM_TV_living=\"lg 127.0.0.9 speaker=arc\"\nBEAM_SONOS_arc=127.0.0.1\n"+
		"BEAM_SPEAKER_bad=\"heos 127.0.0.1 port=x\"\nBEAM_SPEAKER_off=\"heos 127.0.0.1 port=1\"\nBEAM_SPEAKER_bare=\"heos\"\n"+
		"BEAM_SPEAKER_zig=\"zigbee 127.0.0.1\"\n")
	t.Setenv("BEAM_LOG_DEBUG", "1")
	log := func() string {
		file := filepath.Join(home, "state", "beam", "beam.log")
		b, _ := os.ReadFile(file)
		os.Remove(file)
		return string(b)
	}
	f := newSonosFake(t)
	for _, c := range []struct {
		speaker, refuse, out, logged string
	}{
		{"arc", "", "sonos:   volume 25, PAUSED_PLAYBACK\n", ""},
		{"arc", "GetVolume", "sonos:   volume ?, PAUSED_PLAYBACK\n", ""},
		{"bad", "", "heos:    volume ?\n", " speaker DEBUG "},
		{"off", "", "heos:    volume ?\n", "failed: the HEOS speaker didn't answer"},
		{"zig", "", "zigbee:  volume ?\n", ""},
		{"bare", "", "", ""}, // no address: not a speaker to ask
	} {
		f.refuse = map[string]string{c.refuse: "501"}
		log()
		code, out, errs, b, handed := runBeam(t, "-s", c.speaker, "status")
		if code != 0 || out != c.out || handed || b.logErr != "" || strings.Contains(errs, "speaker:") {
			t.Errorf("%s: exit %d %q %q, handed back %v, logged %q", c.speaker, code, out, errs, handed, b.logErr)
		}
		if got := log(); !strings.Contains(got, c.logged) || (c.logged == "") != !strings.Contains(got, "failed") || strings.Contains(got, "on stderr") {
			t.Errorf("%s: the log has %q", c.speaker, got)
		}
	}
}

// What plays goes into status --json without white space, as the bash beam's tr left it.
func TestNoSpaces(t *testing.T) {
	if got := noSpaces(" A\tB\nC\v\f\rD "); got != "ABCD " {
		t.Errorf("%q", got)
	}
}
