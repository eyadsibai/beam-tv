package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func runSpeakerTool(args ...string) (int, string, string) {
	var out, errs bytes.Buffer
	b := &beam{argv: args, stdout: &out, stderr: &errs}
	code := b.speakerTool(context.Background(), args)
	return code, out.String(), errs.String()
}

// What the tool refuses before it asks the speaker, in speaker.py's order and words.
func TestSpeakerToolRefusals(t *testing.T) {
	sandbox(t, "")
	level, step := "speaker: the volume is a number from 0 to 100\n", "speaker: up takes a step from 1 to 100\n"
	for _, c := range []struct {
		args string
		want string
	}{
		{"heos h volume 101", level}, {"heos h volume -5", level}, {"heos h volume 1 2", level}, {"heos h volume 0030", level},
		{"heos h up 0", step}, {"heos h up 101", step}, {"heos h up x", step},
		{"heos h down 0", "speaker: down takes a step from 1 to 100\n"},
		{"heos h mute ON", "speaker: mute takes on or off\n"}, {"heos h mute on off", "speaker: mute takes on or off\n"},
		{"heos h playback x", "speaker: playback takes nothing more\n"}, {"heos h status x", "speaker: status takes nothing more\n"},
		{"heos h dance", "speaker: unknown command 'dance'\n"}, {"heos h foo=1 volume", "speaker: unknown command 'foo=1'\n"},
		// the arguments before the port, the port before the player, all before the kind
		{"heos h port=x volume x", level},
		{"heos h pid=x port=x volume", "speaker: not a port: 'x'\n"},
		{"heos h pid=x volume", "speaker: not a HEOS player id: 'x'\n"},
		{"zigbee h port=x volume", "speaker: not a port: 'x'\n"},
		{"zigbee h volume", "speaker: unknown speaker kind 'zigbee' (heos or musiccast)\n"},
		{"sonos h dance", "sonos: unknown command 'dance'; it knows volume, relative_volume, mute, playback, status\n"},
		{"heos h port=1", speakerToolUsage}, {"heos h", speakerToolUsage}, {"", speakerToolUsage},
	} {
		if code, out, errs := runSpeakerTool(strings.Fields(c.args)...); code != 2 || out != "" || errs != c.want {
			t.Errorf("%s: exit %d %q %q", c.args, code, out, errs)
		}
	}
	if code, _, errs := runSpeakerTool("sonos", "", "volume"); code != 2 || errs != speakerToolUsage {
		t.Errorf("no host: exit %d %q", code, errs)
	}
}

// The reason goes to BEAM_ERRFILE in Beam's own words; the speaker's stay on stderr.
func TestSpeakerToolErrFile(t *testing.T) {
	sandbox(t, "")
	file := filepath.Join(t.TempDir(), "err")
	for args, want := range map[string]string{
		"heos 127.0.0.1 port=1 volume": "the HEOS speaker didn't answer (its message is on stderr)\n",
		"heos 127.0.0.1 volume 101":    "speaker: the volume is a number from 0 to 100\n",
		"heos":                         "usage: beam-core speaker KIND HOST COMMAND\n",
	} {
		t.Setenv("BEAM_ERRFILE", file)
		code := Speaker(strings.Fields(args))
		if got, err := os.ReadFile(file); code == 0 || err != nil || string(got) != want {
			t.Errorf("%s: exit %d, %q %v", args, code, got, err)
		}
		if os.Getenv("BEAM_ERRFILE") != "" {
			t.Error("BEAM_ERRFILE is still in the environment")
		}
	}
}

// mockSpeaker says what it's told, for the tool's output.
type mockSpeaker struct {
	device.Speaker
	err error
}

func (m *mockSpeaker) Muted(context.Context) (bool, error)      { return true, m.err }
func (m *mockSpeaker) Playback(context.Context) (string, error) { return "", m.err }

// The mute and what plays, read alone: no line at all for a speaker that won't say what plays.
func TestSpeakerPy(t *testing.T) {
	for _, c := range []struct {
		cmd, out string
	}{{"mute", "on\n"}, {"playback", ""}} {
		var out bytes.Buffer
		m := &mockSpeaker{}
		sc := &speakerCommand{beam: &beam{stdout: &out}, sp: m}
		if err := sc.speakerPy(context.Background(), c.cmd, false, 0); err != nil || out.String() != c.out {
			t.Errorf("%s: %q %v", c.cmd, out.String(), err)
		}
		m.err = errors.New("no")
		out.Reset()
		if err := sc.speakerPy(context.Background(), c.cmd, false, 0); err == nil || out.Len() != 0 {
			t.Errorf("%s failing: %q %v", c.cmd, out.String(), err)
		}
	}
}
