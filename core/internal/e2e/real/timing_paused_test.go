//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

// What a paused TV does with a jump is told as it is: a refusal isn't wrong, but Beam saying otherwise
// than what the TV did is.
func TestTimingJudgesAJumpWhilePaused(t *testing.T) {
	const paused, playing = "PAUSED_PLAYBACK", "PLAYING"
	run := pausedJumpRun{to: 120, from: 10, done: 10.5, watched: 17.5, resumed: 17.6, end: 25}
	refused := run
	refused.refused, refused.answer = true, "answered HTTP 500, UPnP error 701"
	for _, tc := range []struct {
		name     string
		run      pausedJumpRun
		tv, beam timingSample // from the jump until it's resumed
		from     int          // where it plays on from
		text     string
		ok       bool
	}{
		{"taken", run, timingSample{0, paused, 120}, timingSample{0, "paused", 120}, 120, "paused at 40, the TV took it, and 6.8 s later was at 120, PAUSED_PLAYBACK; Beam said 120, paused; resumed, the TV played from 120", true},
		{"taken, to the keyframe before", run, timingSample{0, paused, 110}, timingSample{0, "paused", 110}, 110, "was at 110", true},
		{"it plays from there at once", run, timingSample{0, playing, 121}, timingSample{0, "playing", 122}, 128, "was at 121, PLAYING", true},
		{"taken only as it plays on", run, timingSample{0, paused, 40}, timingSample{0, "paused", 120}, 120, "the jump, only then", true},
		{"said to be taken, and never made", run, timingSample{0, paused, 40}, timingSample{0, "paused", 40}, 40, "took it", false},
		{"Beam is elsewhere", run, timingSample{0, paused, 120}, timingSample{0, "paused", 40}, 120, "Beam said 40", false},
		{"refused", refused, timingSample{0, paused, 40}, timingSample{0, "paused", 40}, 40, "refused it (answered HTTP 500, UPnP error 701), and 6.8 s later was at 40", true},
		{"refused, then taken", refused, timingSample{0, paused, 40}, timingSample{0, "paused", 41}, 120, "played from 120", true},
		{"refused, and made", refused, timingSample{0, paused, 120}, timingSample{0, "paused", 120}, 120, "was at 120", false},
		{"no word of where it is", run, timingSample{0, paused, -1}, timingSample{0, "paused", 120}, 120, "not seen: 40 samples of the TV before it, 0 after", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var beam, tv []timingSample
			for at := 0.05; at < 25; at += 0.25 {
				its, shown := timingSample{at, paused, 40}, timingSample{at, "paused", 40}
				if at >= tc.run.done {
					its, shown = tc.tv, tc.beam
				}
				if at >= tc.run.resumed {
					its.state, its.second, shown.state, shown.second = playing, tc.from+int(at-tc.run.resumed), "playing", tc.from+int(at-tc.run.resumed)
				}
				its.at, shown.at = at, at
				tv, beam = append(tv, its), append(beam, shown)
			}
			text, ok := judgePausedJump(beam, tv, tc.run)
			if ok != tc.ok || !strings.Contains(text, tc.text) {
				t.Errorf("%t: %s; want %t: %s", ok, text, tc.ok, tc.text)
			}
		})
	}
}

// On the simulated LG: a jump it takes while Beam has paused it, one it refuses while something else
// has, with its own answer, and a key that doesn't pause it. The journey goes on after each.
func TestTimingOfJumpsWhilePaused(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	another := func(ctx context.Context, m *timing) error {
		player, err := dlna.FindPlayer(ctx, f.tv.Host(), 0)
		if err != nil {
			return err
		}
		f.tv.RefuseSeeks(2) // Beam's, and the one after
		return player.Pause(ctx)
	}
	jumps := timePausedJumps(
		pausedJump{"the remote", pausesByKey, 0, 150}, // this LG's key does nothing to a cast
		pausedJump{"Beam", pausesByBeam, time.Second, 120},
		pausedJump{"another", another, 2 * time.Second, 90})
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_paused_jumps", castTiming(jumps)}})
	if err == nil || strings.Count(err.Error(), "jump to ") != 1 {
		t.Errorf("%v, want the first one's alone\n%s", err, diag.String())
	}
	for _, want := range []string{
		`jump to 150, 0s after the remote paused: WRONG: the TV didn't pause, so none was made`,
		`jump to 120, 1s after Beam paused: ok: paused at \d+, the TV took it, and \d\.\d s later was at 120, PAUSED_PLAYBACK; Beam said 120, paused; resumed, the TV played from 12\d`,
		`jump to 90, 2s after another paused: ok: paused at (\d+), the TV refused it \(answered HTTP 500, UPnP error 701\), and \d\.\d s later was at \d+, PAUSED_PLAYBACK; Beam said \d+, paused; resumed, the TV played from 1\d\d`,
	} {
		if !regexp.MustCompile(`(?m)^e2e: ` + want + `$`).MatchString(diag.String()) {
			t.Errorf("no line %q\n%s", want, diag.String())
		}
	}
	f.verify(t, before)
}
