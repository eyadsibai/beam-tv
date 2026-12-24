//go:build linux

package latekeys

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// rimokon web runs a command for a press the pipe doesn't take, and says how long ago it was made: the
// command does nothing once it's too late, says so last, and ends then.
func TestACommandForAPressIsNeverLate(t *testing.T) {
	commands := map[string][][]string{
		"lg":        {{"tv", "key", "UP"}, {"tv", "pause"}, {"vol", "up"}, {"mute"}},
		"androidtv": {{"tv", "key", "UP"}, {"tv", "pause"}, {"vol", "up"}, {"mute"}},
		"samsung":   {{"tv", "key", "UP"}, {"tv", "pause"}, {"vol", "up"}, {"mute"}},
		"cec":       {{"tv", "key", "UP"}, {"tv", "pause"}, {"vol", "up"}},
	}
	for kind, all := range commands {
		for _, args := range all {
			t.Run(kind+"/"+strings.Join(args, " "), func(t *testing.T) {
				t.Parallel()
				d := newTV(t, kind, false, false)
				if r := d.With("BEAM_PRESS=9000").Beam(args...); r.Code != 1 || !strings.HasSuffix(r.Err, notSent+"\n") {
					t.Errorf("9 s late: exit %d, %q", r.Code, r.Err)
				}
				d.hold(simkit.Both)
				p := d.With("BEAM_PRESS=0").Start(args...)
				p.CloseInput()
				began := time.Now()
				if r := p.Wait(); r.Code != 1 || !strings.HasSuffix(r.Err, notSent+"\n") {
					t.Errorf("a silent TV: exit %d, %q", r.Code, r.Err)
				}
				if took := time.Since(began); took > 12*time.Second { // 3 s, and a slow computer's
					t.Errorf("it took %v", took)
				}
				d.release()
				time.Sleep(2 * time.Second)
				if did := d.did(); len(did) > 0 {
					t.Errorf("the TV did %q", did)
				}
				for try := 0; ; try++ { // (a slow computer may take 3 s over one)
					r := d.With("BEAM_PRESS=0").Beam(args...)
					if r.Code == 0 {
						break
					}
					if try == 3 || !strings.HasSuffix(r.Err, notSent+"\n") {
						t.Fatalf("a TV that answers: exit %d, %q", r.Code, r.Err)
					}
				}
				d.Until("it", func() bool { return len(d.did()) > 0 })
			})
		}
	}
}

// Volume presses that waited together are one command, over one connection.
func TestOneCommandForSeveralVolumePresses(t *testing.T) {
	for _, kind := range []string{"lg", "androidtv", "samsung", "cec"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			d := newTV(t, kind, false, false)
			d.With("BEAM_PRESS=0x3", "BEAM_TEST_KEY_WAIT=3600").Beam("vol", "up")
			want := []string{"VOLUMEUP", "VOLUMEUP", "VOLUMEUP"}
			d.Until("three steps", func() bool { return len(d.got().keys) >= 3 })
			if got := d.got().keys; !slices.Equal(got, want) {
				t.Errorf("the TV got %q", got)
			}
		})
	}
}
