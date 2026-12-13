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

// A SIGTERM goes on to soco-cli, whose own end is beam's.
func TestSocoIsToldToStop(t *testing.T) {
	sandbox(t, "BEAM_SONOS_arc=127.0.0.1\n")
	ready := filepath.Join(t.TempDir(), "ready")
	t.Setenv("READY", ready)
	soco(t, `trap 'echo bye; exit 7' TERM; : >"$READY"; i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done`)
	go func() {
		for range 100 {
			if _, err := os.Stat(ready); err == nil {
				syscall.Kill(os.Getpid(), syscall.SIGTERM)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	if code, out, errs, _, _ := runBeam(t, "sonos", "track_follow"); code != 7 || out != "bye\n" {
		t.Errorf("exit %d %q %q", code, out, errs)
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
