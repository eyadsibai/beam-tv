package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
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
	sandbox(t, "[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	soco(t, `printf '%s|' "$@" "$PYTHONUNBUFFERED"; printf 'a\tb\033[31m\rc\177\n\303\251'; printf 'oh\007 no\n' >&2; exit 3`)
	code, out, errs, b := runBeam(t, "sonos", "play_uri", "a b", "")
	if code != 3 || out != "127.0.0.1|play_uri|a b||1|a\tb[31mc\n\u00e9" || errs != "oh no\n" {
		t.Errorf("exit %d %q %q", code, out, errs)
	}
	if b.logErr == "" || strings.Contains(b.logErr, "oh") {
		t.Errorf("logged %q", b.logErr)
	}
	soco(t, "exit 0\n")
	if code, _, _, b := runBeam(t, "sonos", "start"); code != 0 || b.logErr != "" {
		t.Errorf("exit %d, logged %q", code, b.logErr)
	}
	soco(t, "kill -TERM $$\n")
	if code, _, _, _ := runBeam(t, "sonos", "start"); code != 143 {
		t.Errorf("ended by a signal: exit %d", code)
	}
	t.Setenv("PATH", t.TempDir())
	code, _, errs, _ = runBeam(t, "sonos", "start")
	if want := "rimokon: rimokon sonos knows volume, relative_volume, mute, playback, state, play, pause, stop and track; for 'start', install soco-cli\n"; code != 1 || errs != want {
		t.Errorf("without soco-cli: exit %d %q", code, errs)
	}
}

// A signal goes on to soco-cli (but not a Ctrl-C at the terminal, which has reached it
// already), and beam is to end by it, whatever soco-cli exits with.
func TestSocoIsToldToStop(t *testing.T) {
	sandbox(t, "[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("READY", ready)
	soco(t, `trap 'echo term; exit 7' TERM; trap 'echo int; exit 0' INT; trap 'echo hup; exit 0' HUP; : >"$READY"
i=0; while [ $i -lt 100 ]; do [ -e "$READY.end" ] && echo untold && exit 0; sleep 0.1; i=$((i+1)); done`)
	takeSignals(t)
	was := inForeground
	defer func() { inForeground = was }()
	for _, c := range []struct {
		sig        syscall.Signal
		foreground bool
		out        string
	}{
		{syscall.SIGTERM, false, "term\n"}, {syscall.SIGTERM, true, "term\n"}, {syscall.SIGHUP, false, "hup\n"},
		{syscall.SIGINT, false, "int\n"}, {syscall.SIGINT, true, "untold\n"},
	} {
		os.Remove(ready)
		os.Remove(ready + ".end")
		inForeground = func() bool { return c.foreground }
		sent := make(chan struct{})
		go func() {
			defer close(sent)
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
		code, out, errs, b := runBeam(t, "sonos", "track_follow")
		<-sent // its last file is written: it isn't the next signal's
		if code != 128+int(c.sig) || b.endBy != c.sig || b.logErr != "stopped by a signal" || out != c.out {
			t.Errorf("%v, foreground %v: exit %d, to end by %v, logged %q; %q %q", c.sig, c.foreground, code, b.endBy, b.logErr, out, errs)
		}
	}
	// and none is left over for the next command
	soco(t, "exit 4\n")
	if code, _, _, b := runBeam(t, "sonos", "start"); code != 4 || b.endBy != 0 {
		t.Errorf("with no signal: exit %d, to end by %v", code, b.endBy)
	}
}

// A signal that's ignored stays ignored, for beam and for soco-cli.
func TestSocoLeavesIgnoredSignals(t *testing.T) {
	sandbox(t, "[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	signal.Ignore(syscall.SIGHUP, os.Interrupt)
	defer func() { // Reset alone would leave Ignored saying so
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGHUP, os.Interrupt)
		signal.Stop(ch)
	}()
	soco(t, "kill -HUP $PPID; kill -INT $PPID; kill -HUP $$; kill -INT $$; sleep 0.2; echo on\n")
	if code, out, errs, b := runBeam(t, "sonos", "track_follow"); code != 0 || out != "on\n" || b.endBy != 0 {
		t.Errorf("exit %d, to end by %v; %q %q", code, b.endBy, out, errs)
	}
}

// gone is an output that went away.
type gone struct{}

func (gone) Write([]byte) (int, error) { return 0, errors.New("gone") }

// What soco-cli says with nowhere to go is a failure, though soco-cli itself did well.
func TestSocoWithNoOutputLeft(t *testing.T) {
	sandbox(t, "")
	soco(t, "echo PLAYING\n")
	var errs bytes.Buffer
	b := &beam{stdout: gone{}, stderr: &errs}
	if code := b.soco("127.0.0.1", []string{"state"}); code != 1 || errs.Len() != 0 || b.logErr == "" {
		t.Errorf("exit %d %q, logged %q", code, errs.String(), b.logErr)
	}
}

// A Sonos whose line has no address: nothing is run for it, or sent.
func TestSonosWithNoAddress(t *testing.T) {
	sandbox(t, "[speaker.den]\nkind = 'sonos'\n")
	soco(t, "echo ran\n")
	for _, cmd := range []string{"pause", "volume"} {
		code, out, errs, _ := runBeam(t, "sonos", cmd)
		if want := "rimokon: the Sonos has no address; set host in its [speaker.<name>] table\n"; code != 1 || out != "" || errs != want {
			t.Errorf("%s: exit %d %q %q", cmd, code, out, errs)
		}
	}
}

// A sonos on the PATH that can't be run is said so.
func TestSocoThatCannotRun(t *testing.T) {
	sandbox(t, "[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sonos"), []byte("#!/nowhere/python\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	code, _, errs, b := runBeam(t, "sonos", "start")
	if want := "rimokon: can't run soco-cli's sonos: [Errno 2] No such file or directory"; code != 1 || !strings.HasPrefix(errs, want) || b.logErr != "" {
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
	refuseLocalPorts(t, "::1", 3001)
	home := sandbox(t, "default = \"living\"\nlog.debug = true\ntv.living.speaker = \"arc\"\ntv.living.kind = \"lg\"\ntv.living.host = \"::1\"\nspeaker.arc.kind = \"sonos\"\nspeaker.arc.host = \"127.0.0.1\"\n"+
		"speaker.off.kind = \"heos\"\nspeaker.off.host = \"127.0.0.1\"\nspeaker.off.port = 1\nspeaker.bare.kind = \"heos\"\n"+
		"speaker.zig.kind = \"zigbee\"\nspeaker.zig.host = \"127.0.0.1\"\n")
	// Old machine-learned entries still need the driver's validation.
	if err := os.MkdirAll(filepath.Dir(config.LearnedFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.LearnedFile(), []byte("BEAM_SPEAKER_bad='heos 127.0.0.1 port=x'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("BEAM_LOG_DEBUG", "1")
	log := func() string {
		file := filepath.Join(home, "state", "rimokon", "beam.log")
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
		code, out, errs, b := runBeam(t, "-s", c.speaker, "status")
		if code != 0 || out != c.out || b.logErr != "" || strings.Contains(errs, "speaker:") {
			t.Errorf("%s: exit %d %q %q, logged %q", c.speaker, code, out, errs, b.logErr)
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

// slowTV is a TV whose status comes once the speaker has been asked.
type slowTV struct {
	bareTV
	asked, speakerAsked chan struct{}
	alone               *bool
}

func (s slowTV) Status(context.Context) (device.Status, error) {
	close(s.asked)
	select {
	case <-s.speakerAsked:
	case <-time.After(3 * time.Second):
		*s.alone = true
	}
	return device.Status{}, nil
}

// The TV and its speaker are asked at once, for both forms of beam status, and what plays
// goes into the JSON without white space.
func TestStatusAsksTheSpeakerWithTheTV(t *testing.T) {
	sandbox(t, "")
	t.Setenv("PATH", t.TempDir())
	f := newSonosFake(t)
	f.playing = " PAUSED_\tPLAYBACK\n"
	spk := config.NewDict()
	spk.Set("name", "arc")
	spk.Set("kind", "sonos")
	spk.Set("host", "127.0.0.1")
	for _, json := range []bool{false, true} {
		var tvAlone, speakerAlone bool
		tv := slowTV{asked: make(chan struct{}), speakerAsked: make(chan struct{}), alone: &tvAlone}
		var once sync.Once
		f.before = func() {
			once.Do(func() {
				close(tv.speakerAsked)
				select {
				case <-tv.asked:
				case <-time.After(3 * time.Second):
					speakerAlone = true
				}
			})
		}
		var out, errs bytes.Buffer
		c := &command{beam: &beam{stdout: &out, stderr: &errs, settings: config.NewDict()}, drv: fakeDriver{s: tv}, tv: "tv", kind: "lg", spk: spk}
		want := "volume 25"
		if json {
			want = `"playback": "PAUSED_PLAYBACK"`
			c.statusJSON(context.Background(), nil, false, false)
		} else {
			c.status(context.Background())
		}
		if tvAlone || speakerAlone || !strings.Contains(out.String(), want) {
			t.Errorf("json %v: the TV was asked alone: %v, the speaker: %v; %q %q", json, tvAlone, speakerAlone, out.String(), errs.String())
		}
	}
}
