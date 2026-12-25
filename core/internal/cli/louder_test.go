package cli

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// steps is a TV that notes its volume's steps.
type steps struct {
	device.Session
	by []int
}

func (s *steps) SetVolume(_ context.Context, ch device.VolumeChange) error {
	s.by = append(s.by, ch.Step)
	return nil
}

// Presses that waited together make nothing louder by more than 10; quieter, they all count.
func TestWaitingPressesArentMuchLouder(t *testing.T) {
	for _, c := range []struct {
		arg         string
		times, want int
	}{{"up", 0, 1}, {"up", 3, 3}, {"up", 10, 10}, {"up", 50, 10}, {"down", 50, -50}} {
		tv := &steps{}
		cmd := &command{beam: &beam{times: c.times, stdout: io.Discard, stderr: io.Discard}}
		by := 1
		if c.arg == "down" {
			by = -1
		}
		if err := cmd.step(t.Context(), tv, by); err != nil {
			t.Fatal(err)
		}
		if want := slices.Repeat([]int{by}, by*c.want); !slices.Equal(tv.by, want) {
			t.Errorf("%s %d times: a TV's steps are %v", c.arg, c.times, tv.by)
		}
	}

	sandbox(t, "speaker.arc.kind = \"sonos\"\nspeaker.arc.host = \"127.0.0.1\"\n")
	f := newSonosFake(t)
	for _, c := range []struct{ press, arg, want string }{
		{"0x1", "up", "SetRelativeVolume 5"}, {"0x2", "up", "SetRelativeVolume 10"}, {"0x9", "up", "SetRelativeVolume 10"},
		{"0x9", "down", "SetRelativeVolume -45"},
	} {
		t.Setenv("BEAM_PRESS", c.press)
		code, _, errs, _ := runBeam(t, "-s", "arc", "vol", c.arg)
		if sent := strings.Join(f.take(), ","); code != 0 || sent != c.want {
			t.Errorf("%s %s: exit %d %q, sent %q", c.press, c.arg, code, errs, sent)
		}
	}
}
