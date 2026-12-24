//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// castStarts casts n times in a row, each with a service of its own, then once more over each as it
// plays. It says how long each took to play, what the TV answered to Play, and what it said meanwhile
// (#770). One that doesn't play isn't the last: the next may.
func castStarts(n int) func(context.Context, *runner, io.Writer) error {
	return timed(func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		var failed []error
		for i := range n {
			name := fmt.Sprintf("start %d", i+1)
			loads := []*timingLoad{{name: name}} // its samples begin with it, at 0
			m, err := timeCast(ctx, r, diagnostic, true, func(ctx context.Context, m *timing) error {
				if err := loads[0].plays(ctx, m); err != nil {
					return err
				}
				again := &timingLoad{name: name + ", over the one that plays", from: m.now()}
				loads = append(loads, again)
				m.playing.Store(false) // a load: see sample
				if _, err := r.okWithin(ctx, 120*time.Second, "cast", filepath.Join(r.root, "Videos", timingClipName)); err != nil {
					return err
				}
				if _, err := waitPlaying(ctx, r, timingStarts); err != nil {
					return err
				}
				m.playing.Store(true)
				return again.plays(ctx, m)
			})
			if ctx.Err() != nil {
				return errors.Join(append(failed, ctx.Err())...)
			}
			if m == nil { // the TV's player wasn't found, say
				fmt.Fprintf(diagnostic, "e2e: %s: WRONG: %s\n", name, r.hidden(err.Error()))
				failed = append(failed, fmt.Errorf("%s: %w", name, err))
				continue
			}
			answers := m.playAnswers()
			for i, l := range loads {
				if l.to == 0 { // it ended with an error
					l.to = m.ended
				}
				var answer *playAnswer
				if i < len(answers) {
					answer = &answers[i]
				}
				word, why := "ok", ""
				if i == len(loads)-1 && err != nil {
					word, why = "WRONG", r.hidden(err.Error())+"; "
					failed = append(failed, fmt.Errorf("%s: %w", l.name, err))
				}
				fmt.Fprintf(diagnostic, "e2e: %s: %s: %s%s\n", l.name, word, why, l.said(m.tv, answer))
			}
		}
		return errors.Join(failed...)
	})
}

// timingLoad is one load: when it was asked for, when cast status said it played (0: never), and when
// it was last watched.
type timingLoad struct {
	name             string
	from, played, to float64
}

// plays watches a load that plays until the TV has answered Play, which an LG may hold for 30 s as it
// plays, for up to timingStarts since the load; and for timingHolds at least.
func (l *timingLoad) plays(ctx context.Context, m *timing) error {
	l.played = m.now()
	err := m.r.pause(ctx, timingHolds)
	loads := 1
	if l.from > 0 {
		loads = 2
	}
	for err == nil && len(m.playAnswers()) < loads && m.now()-l.from < timingStarts.Seconds() {
		err = m.r.pause(ctx, timingGap)
	}
	l.to = m.now()
	return err
}

// playAnswer is what a TV answered to a Play, and after how many seconds.
type playAnswer struct {
	word  string
	after float64
}

var playAnswered = regexp.MustCompile(`(?m) Play: (.+) after (\d+\.\d)s$`)

// playAnswers are the TV's answers to Play since it began, as the caster's log has them (CAST_DEBUG).
func (m *timing) playAnswers() []playAnswer {
	text, _ := os.ReadFile(m.r.timingLogs()[0].path) // none yet: nothing is in it
	if len(text) >= m.logged[0] {                    // else it has started again
		text = text[m.logged[0]:]
	}
	var out []playAnswer
	for _, found := range playAnswered.FindAllStringSubmatch(string(text), -1) {
		after, _ := strconv.ParseFloat(found[2], 64)
		out = append(out, playAnswer{found[1], after})
	}
	return out
}

// said is what came of a load, by the TV's samples and its answer to Play (nil: none in the log).
func (l *timingLoad) said(tv []timingSample, answer *playAnswer) string {
	samples := between(tv, l.from, l.to)
	var parts []string
	if l.played > 0 {
		clock := "the TV's clock didn't move"
		reset := l.from == 0 // over another, the clock is that one's until it's back at the start
		for i, s := range samples {
			reset = reset || i > 0 && s.second >= 0 && s.second < samples[i-1].second || s.second == 0
			if reset && s.state == "PLAYING" && s.second > 0 {
				clock = fmt.Sprintf("the TV's clock moved by %.1f s", s.at-l.from)
				break
			}
		}
		parts = append(parts, fmt.Sprintf("cast status said playing after %.1f s", l.played-l.from), clock)
	}
	switch {
	case answer == nil:
		parts = append(parts, "the TV didn't answer Play")
	case answer.word == "answered":
		parts = append(parts, fmt.Sprintf("the TV answered Play after %.1f s", answer.after))
	default:
		parts = append(parts, fmt.Sprintf("the TV's answer to Play after %.1f s: %s", answer.after, answer.word))
	}
	turns := slices.CompactFunc(slices.Clone(samples), func(a, b timingSample) bool { return a.state == b.state })
	var states []string
	for _, s := range turns {
		states = append(states, fmt.Sprintf("%.20s from %.1f s", s.state, s.at-l.from))
	}
	if len(states) == 0 {
		return strings.Join(append(parts, "it wasn't seen"), "; ")
	}
	parts = append(parts, "it said "+strings.Join(states, ", "))
	if l.played == 0 {
		var since float64
		for i := len(samples) - 1; i >= 0 && (samples[i].state == "STOPPED" || samples[i].state == "NO_MEDIA_PRESENT"); i-- {
			since = l.to - samples[i].at
		}
		parts = append(parts, fmt.Sprintf("it had stood stopped for %.1f s at the end", since))
	}
	return strings.Join(parts, "; ")
}
