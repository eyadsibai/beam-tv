//go:build linux || darwin

package real

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// timingSample is what Beam or the TV said at one moment, in seconds since the sampling began.
type timingSample struct {
	at     float64
	state  string
	second int // -1: not said
}

const (
	// longestSecond is how long cast status may show one second as it plays: the 1.6 s it takes
	// at most, and a sample's gap.
	longestSecond = 1.9
	// twoOff is how long it may be two seconds from the TV after a seek, in all: an LG's own clock
	// jumps two at times. A single sample may be, however long the TV took to say the next.
	twoOff = 0.5
	// landsIn is how soon status goes to where a seek landed, when the TV says that's before the
	// target: the TV's clock goes on by a second, and status looks once a second.
	landsIn = 2.5
)

// timingCommand is a beam cast command, and when it began.
type timingCommand struct {
	at   float64
	word string
}

// unaskedPauses are the TV's first samples of each pause nobody asked Beam for.
func unaskedPauses(tv []timingSample, commands []timingCommand) []timingSample {
	var out []timingSample
	was := false
	for _, s := range tv {
		asked := false
		for _, c := range commands {
			if c.at <= s.at && c.word != "seek" { // a seek leaves a paused TV paused
				asked = c.word == "pause"
			}
		}
		switch s.state {
		case "PLAYING":
			was = false
		case "PAUSED_PLAYBACK":
			if !was && !asked {
				out = append(out, s)
			}
			was = true
		}
	}
	return out
}

// between are the samples from one moment to another.
func between(samples []timingSample, from, to float64) []timingSample {
	var out []timingSample
	for _, s := range samples {
		if s.at >= from && s.at < to {
			out = append(out, s)
		}
	}
	return out
}

// changes are the samples at which the second changed, the first one with them.
func changes(samples []timingSample) []timingSample {
	return slices.CompactFunc(slices.Clone(samples), func(a, b timingSample) bool { return a.second == b.second })
}

// saying are the samples in a state that give a second.
func saying(samples []timingSample, state string) []timingSample {
	return slices.DeleteFunc(slices.Clone(samples), func(s timingSample) bool { return s.state != state || s.second < 0 })
}

// longest is how long a second was shown for at most, the last one up to the end.
func longest(samples []timingSample, end float64) float64 {
	most, steps := 0.0, changes(samples)
	for i, s := range steps {
		next := end
		if i+1 < len(steps) {
			next = steps[i+1].at
		}
		most = max(most, next-s.at)
	}
	return most
}

// judgePause is whether status stood through a pause asked for at from and watched until to: it
// moves on once at most, by a second, within stepBy of when it first says paused (an LG can take
// over a second to pause); and ends on the TV's own second or one ahead.
func judgePause(beam, tv []timingSample, from, to, stepBy float64) (string, bool) {
	shown := saying(between(beam, from, to), "paused")
	paused := saying(between(tv, from, to), "PAUSED_PLAYBACK")
	if len(shown) == 0 || len(paused) == 0 {
		return fmt.Sprintf("not seen paused: %d samples of Beam's, %d of the TV's", len(shown), len(paused)), false
	}
	steps := changes(shown)
	var said []string
	for _, s := range steps {
		said = append(said, fmt.Sprintf("%d after %.1f s", s.second, s.at-from))
	}
	var tvSaid []string
	for _, s := range changes(paused) {
		tvSaid = append(tvSaid, fmt.Sprint(s.second))
	}
	last := steps[len(steps)-1]
	moved, ahead := last.second-steps[0].second, last.second-paused[len(paused)-1].second
	ok := len(steps) <= 2 && (moved == 0 || moved == 1 && last.at-steps[0].at <= stepBy) && (ahead == 0 || ahead == 1)
	return fmt.Sprintf("Beam %s; the TV paused after %.1f s, at %s", strings.Join(said, ", "), paused[0].at-from, strings.Join(tvSaid, ", ")), ok
}

// near is whether a sample is where a seek to target took it, or up to 20 s on.
func near(s timingSample, target int) bool { return s.second >= target && s.second < target+20 }

// judgeSeek is whether status followed the TV through a seek to target, asked for at from, done at
// done and watched until to: from when it shows the new place, it never goes back and shows no second for
// long (or than the TV's own clock does). Once the TV's clock has moved on from the target, it's
// within a second of it. A TV may land on the keyframe before the target instead, perhaps saying the
// target first: then status goes there, once and soon, and is judged from there.
func judgeSeek(beam, tv []timingSample, from, done, to float64, target int) (string, bool) {
	arrived := func(samples []timingSample) []timingSample {
		if i := slices.IndexFunc(samples, func(s timingSample) bool { return near(s, target) }); i >= 0 {
			return samples[i:]
		}
		return nil
	}
	shown := arrived(saying(between(beam, from, to), "playing"))
	said := arrived(saying(between(tv, from, to), "PLAYING"))
	landing := ""
	if all := saying(between(tv, from, to), "PLAYING"); len(all) > 0 {
		i := slices.IndexFunc(all, func(s timingSample) bool { return s.second < target && s.second >= target-timingKeyframes })
		if i >= 0 {
			at := all[i]
			back := slices.IndexFunc(shown, func(s timingSample) bool { return s.at > at.at-0.3 && s.second < target })
			for j := 1; back < 0 && j < len(shown); j++ {
				if shown[j].second < shown[j-1].second {
					back = j
				}
			}
			landing = fmt.Sprintf("the TV landed at %d, ", at.second)
			if back < 0 {
				return landing + "Beam never went there", false
			}
			took := shown[back].at - at.at
			landing += fmt.Sprintf("Beam went there after %.1f s: ", took)
			if took > landsIn {
				return landing + "too late", false
			}
			target, shown, said = at.second, shown[back:], all[i:]
		}
	}
	running := said
	for len(running) > 0 && running[0].second <= target {
		running = running[1:]
	}
	if len(shown) == 0 || len(running) == 0 {
		return landing + fmt.Sprintf("not seen to play on from there: %d samples of Beam's, %d of the TV's", len(shown), len(running)), false
	}
	back := wentBack(shown)
	held, tvHeld := longest(shown, to), longest(said, to)
	least, most, compared := math.MaxInt, math.MinInt, 0
	far, farFor := 0, 0.0
	for i, s := range running {
		closest := slices.MinFunc(shown, func(a, b timingSample) int {
			return int(math.Copysign(1, math.Abs(a.at-s.at)-math.Abs(b.at-s.at)))
		})
		if math.Abs(closest.at-s.at) >= 0.3 {
			continue
		}
		off := closest.second - s.second
		least, most, compared = min(least, off), max(most, off), compared+1
		if off < -1 || off > 1 {
			far++
			if i+1 < len(running) {
				farFor += running[i+1].at - s.at
			}
		}
	}
	if compared == 0 {
		return landing + "no sample of Beam's is near one of the TV's", false
	}
	early, late := math.Inf(1), math.Inf(-1)
	for _, s := range changes(running) {
		lag := s.at - done - float64(s.second-target)
		early, late = min(early, lag), max(late, lag)
	}
	text := landing + fmt.Sprintf("longest second %.1f s (the TV's %.1f), Beam %+d to %+d of the TV (over one off in %d of %d samples), the TV's clock %.1f to %.1f s late",
		held, tvHeld, least, most, far, compared, early, late)
	if len(back) > 0 {
		text += ", back from " + strings.Join(back, ", ")
	}
	ok := len(back) == 0 && held <= max(longestSecond, tvHeld+0.25) && least >= -2 && most <= 2 && (far <= 1 || farFor <= twoOff)
	return text, ok
}

// wentBack says where the second went back from one sample to the next.
func wentBack(samples []timingSample) []string {
	var back []string
	for i := 1; i < len(samples); i++ {
		if a, b := samples[i-1].second, samples[i].second; b < a {
			back = append(back, fmt.Sprintf("%d to %d", a, b))
		}
	}
	return back
}

// judgeSeekThenPause is whether status followed a seek to target, asked for at from, a pause soon
// after it and a resume, asked for at resumed and done at done, watched until to: it never goes back
// from when it shows the new place, and follows the resumed TV as it would a seek to where that paused.
func judgeSeekThenPause(beam, tv []timingSample, from, resumed, done, to float64, target int) (string, bool) {
	paused := saying(between(tv, from, resumed), "PAUSED_PLAYBACK")
	if len(paused) == 0 {
		return "the TV wasn't seen paused", false
	}
	shown := slices.DeleteFunc(between(beam, from, to), func(s timingSample) bool { return s.second < 0 })
	if i := slices.IndexFunc(shown, func(s timingSample) bool { return near(s, target) }); i >= 0 {
		shown = shown[i:]
	}
	at := paused[len(paused)-1].second
	text, ok := judgeSeek(beam, tv, resumed, done, to, at)
	text = fmt.Sprintf("the TV paused at %d; resumed: %s", at, text)
	if back := wentBack(shown); len(back) > 0 {
		return text + "; in all, back from " + strings.Join(back, ", "), false
	}
	return text, ok
}
