//go:build linux || darwin

package real

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

const (
	timingClipName    = "beam-e2e-timing.mp4"
	timingClipSeconds = 200
	// timingKeyframes is how far apart its keyframes are, in seconds: an LG may land a seek on the one
	// before its target (#781).
	timingKeyframes = 10
	// timingGap is how often Beam and the TV are each asked where the video is.
	timingGap = 250 * time.Millisecond
)

// timingSettles is how long it plays before the sampling: past the caster's doubt of the TV after
// its load and the seek.
var timingSettles = 7 * time.Second

// timingStarts is how long a cast may take to play, as cast status has it: past Beam's own error,
// which comes 60 s after the load, unless the TV doesn't answer.
var timingStarts = 75 * time.Second

// timingHolds is how long a cast that's timed as it starts plays on: past an LG's clock at 0:00.
const timingHolds = 5 * time.Second

// timing watches a cast's position: beam cast status beside the TV's own word (#666).
type timing struct {
	r       *runner
	player  *dlna.Player // the TV's
	began   time.Time
	sent    atomic.Bool // beam cast has answered: there's a service to ask
	playing atomic.Bool // cast status has said so once
	mu      sync.Mutex
	beam    []timingSample
	tv      []timingSample
	lines   []timingLine
	checks  []timingCheck
	asked   []timingCommand // what do ran
	logged  []int           // how long each log was as it began
	told    bool            // the logs have been printed
}

// timingLine is what's printed of a sample.
type timingLine struct {
	at   float64
	text string
}

// timingCheck is what to judge once the sampling is over.
type timingCheck struct {
	name  string
	judge func(beam, tv []timingSample) (string, bool)
}

func (m *timing) now() float64 { return time.Since(m.began).Seconds() }

// timePauses pauses n times in normal play, for longer than the caster doubts the TV (4 s).
func timePauses(n int) func(context.Context, *timing) error {
	return func(ctx context.Context, m *timing) error {
		for i := range n {
			from, err := m.do(ctx, "pause")
			if err != nil {
				return err
			}
			if err = m.watchPause(ctx, fmt.Sprintf("pause %d", i+1), from, 5600*time.Millisecond, 2); err != nil {
				return err
			}
			// Each pause comes at another moment of the TV's second.
			if err = m.then(ctx, 5050*time.Millisecond+time.Duration(i)*100*time.Millisecond, "resume"); err != nil {
				return err
			}
		}
		return nil
	}
}

// timeQuickPauses pauses, resumes and pauses again while the caster still doubts the TV, n times.
// The last pause may be put right only as that ends.
func timeQuickPauses(n int) func(context.Context, *timing) error {
	return func(ctx context.Context, m *timing) error {
		for i := range n {
			if err := m.then(ctx, 1400*time.Millisecond, "pause"); err != nil {
				return err
			}
			if err := m.then(ctx, 1200*time.Millisecond+time.Duration(i)*500*time.Millisecond, "resume"); err != nil {
				return err
			}
			from, err := m.do(ctx, "pause")
			if err != nil {
				return err
			}
			if err = m.watchPause(ctx, fmt.Sprintf("quick pause %d", i+1), from, 6500*time.Millisecond, 6); err != nil {
				return err
			}
			if err = m.then(ctx, 6*time.Second, "resume"); err != nil {
				return err
			}
		}
		return nil
	}
}

// timeSeeks seeks to each target, then starts the video again with cast prev.
func timeSeeks(targets ...int) func(context.Context, *timing) error {
	return func(ctx context.Context, m *timing) error {
		for i, target := range targets {
			if err := m.watchSeek(ctx, fmt.Sprintf("seek to %d", target), target, 7*time.Second+time.Duration(i)*100*time.Millisecond, "seek", strconv.Itoa(target)); err != nil {
				return err
			}
		}
		return m.watchSeek(ctx, "prev to 0", 0, 8*time.Second, "prev")
	}
}

// timeSeeksThenPauses seeks to each target, pauses 1 to 2 s later and resumes 3 s after that, while
// the caster still doubts the TV each time.
func timeSeeksThenPauses(targets ...int) func(context.Context, *timing) error {
	return func(ctx context.Context, m *timing) error {
		for i, target := range targets {
			from := m.now()
			if err := m.then(ctx, time.Second+time.Duration(i)*250*time.Millisecond, "seek", strconv.Itoa(target)); err != nil {
				return err
			}
			if err := m.then(ctx, 3*time.Second, "pause"); err != nil {
				return err
			}
			resumed, err := m.do(ctx, "resume")
			if err != nil {
				return err
			}
			done := m.now()
			if err = m.r.pause(ctx, 7*time.Second); err != nil {
				return err
			}
			to := m.now()
			m.checks = append(m.checks, timingCheck{fmt.Sprintf("seek to %d, then a pause", target), func(beam, tv []timingSample) (string, bool) {
				return judgeSeekThenPause(beam, tv, from, resumed, done, to, target)
			}})
		}
		return nil
	}
}

// castTiming casts a silent clip and samples where Beam and the TV say it is, through what actions
// does; then judges each action. It runs only when RIMOKON_E2E_RUN names it.
func castTiming(actions func(context.Context, *timing) error) func(context.Context, *runner, io.Writer) error {
	return timed(func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		m, err := timeCast(ctx, r, diagnostic, false, func(ctx context.Context, m *timing) error {
			if err := m.then(ctx, timingSettles, "seek", "30"); err != nil {
				return err
			}
			return actions(ctx, m)
		})
		if m == nil {
			return err
		}
		wrong := m.judge(diagnostic) // what it did before a failure too
		if wrong != nil {
			m.explain(ctx, diagnostic)
		}
		return errors.Join(err, wrong)
	})
}

// castStarts casts n times in a row, each with a service of its own, and says how long each took to
// play. One that doesn't isn't the last: the next may.
func castStarts(n int) func(context.Context, *runner, io.Writer) error {
	return timed(func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		var failed []error
		for i := range n {
			var played float64
			m, err := timeCast(ctx, r, diagnostic, true, func(ctx context.Context, m *timing) error {
				played = m.now()
				return m.r.pause(ctx, timingHolds)
			})
			if ctx.Err() != nil {
				return errors.Join(append(failed, ctx.Err())...)
			}
			name := fmt.Sprintf("start %d", i+1)
			if err != nil {
				fmt.Fprintf(diagnostic, "e2e: %s: WRONG: %s\n", name, r.hidden(err.Error()))
				failed = append(failed, fmt.Errorf("%s: %w", name, err))
				continue
			}
			clock := "the TV's clock didn't move"
			for _, s := range saying(m.tv, "PLAYING") {
				if s.second > 0 {
					clock = fmt.Sprintf("the TV's clock moved by %.1f s", s.at)
					break
				}
			}
			fmt.Fprintf(diagnostic, "e2e: %s: ok: cast status said playing after %.1f s; %s\n", name, played, clock)
		}
		return errors.Join(failed...)
	})
}

// timed is a journey that runs only when RIMOKON_E2E_RUN names it. Its casters log what the TV says as
// a cast starts (CAST_DEBUG).
func timed(run func(context.Context, *runner, io.Writer) error) func(context.Context, *runner, io.Writer) error {
	return func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		if r.intent.run == nil {
			return skipped{"set RIMOKON_E2E_RUN=timing to authorize the checks of cast status against the TV's own clock (about 10 minutes)"}
		}
		r.env["CAST_DEBUG"] = "1"
		defer delete(r.env, "CAST_DEBUG")
		return run(ctx, r, diagnostic)
	}
}

// timeCast casts the clip, does then once it plays, and stops it. It asks Beam and the TV where they
// are from the load on, four times a second once it plays and once a second before that, then with the
// app on screen, and prints what they said. It prints the TV's power and app and the logs too, when
// something fails or explains is true.
func timeCast(ctx context.Context, r *runner, diagnostic io.Writer, explains bool, then func(context.Context, *timing) error) (m *timing, err error) {
	video, err := r.clip(ctx, timingClipName, timingClipSeconds)
	if err != nil {
		return nil, err
	}
	// The reply comes to the port the firewall opens, so before the caster has it.
	player, err := r.findPlayer(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, r.castCleanup(ctx)) }()
	m = &timing{r: r, player: player, logged: r.logged(), began: time.Now()}
	err = m.sample(ctx, player, func(ctx context.Context, m *timing) error {
		if _, err := r.okWithin(ctx, 120*time.Second, "cast", video); err != nil {
			return err
		}
		m.sent.Store(true)
		if _, err := waitPlaying(ctx, r, timingStarts); err != nil {
			return err
		}
		m.playing.Store(true)
		return then(ctx, m)
	})
	m.print(diagnostic)
	if err == nil {
		err = stopCast(ctx, r)
	}
	if err != nil || explains {
		m.explain(ctx, diagnostic)
	}
	return m, err
}

// timingLogs are the caster's own log, and Beam's.
func (r *runner) timingLogs() []timingLog {
	state := filepath.Join(r.root, "state")
	return []timingLog{{"cast log", filepath.Join(state, "cast", "daemon.log")}, {"beam log", filepath.Join(naming.Path(state), "beam.log")}}
}

type timingLog struct{ name, path string }

// logged is how long each log is.
func (r *runner) logged() []int {
	var out []int
	for _, l := range r.timingLogs() {
		text, _ := os.ReadFile(l.path) // none yet: nothing is in it
		out = append(out, len(text))
	}
	return out
}

// explain prints the TV's power and app, and what the logs have had since it began, with no address:
// once.
func (m *timing) explain(ctx context.Context, out io.Writer) {
	if m.told || ctx.Err() != nil {
		return
	}
	m.told = true
	r, from := m.r, m.logged
	if tv, err := r.status(ctx); err == nil {
		fmt.Fprintf(out, "e2e: the TV: power %q, app %s\n", tv.reportedPower, tv.App)
	} else {
		fmt.Fprintf(out, "e2e: the TV: %s\n", r.hidden(err.Error()))
	}
	const most = 1000
	for i, l := range r.timingLogs() {
		text, err := os.ReadFile(l.path)
		if err != nil {
			fmt.Fprintf(out, "e2e: %s: there's none\n", l.name)
			continue
		}
		if len(text) >= from[i] { // else it has started again
			text = text[from[i]:]
		}
		lines := strings.Split(strings.TrimSpace(strings.ToValidUTF8(string(text), "?")), "\n")
		if len(lines) > most {
			fmt.Fprintf(out, "e2e: %s: %d lines left out\n", l.name, len(lines)-most)
			lines = lines[len(lines)-most:]
		}
		for _, line := range lines {
			fmt.Fprintf(out, "e2e: %s: %s\n", l.name, r.hidden(line))
		}
	}
}

// hidden is a line of a log with no address, scratch folder or control character.
func (r *runner) hidden(line string) string {
	line = strings.ReplaceAll(line, r.root, "<scratch>")
	if r.selection.TV.Host != "" {
		line = strings.ReplaceAll(line, r.selection.TV.Host, "<address>") // it may be IPv6
	}
	return strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, anAddress.ReplaceAllString(line, "<address>"))
}

// anAddress is an IPv4 address or a MAC.
var anAddress = regexp.MustCompile(`\b(\d{1,3}(\.\d{1,3}){3}|[0-9A-Fa-f]{2}([:-][0-9A-Fa-f]{2}){5})\b`)

// findPlayer finds the TV's player, to ask it where it is. Its errors give no address.
func (r *runner) findPlayer(ctx context.Context) (*dlna.Player, error) {
	var err error
	for range 3 {
		var player *dlna.Player
		if player, err = dlna.FindPlayer(ctx, r.selection.TV.Host, 8765); err == nil {
			return player, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("finding the TV's player: " + r.diagnostic(Result{Err: err.Error()}))
}

// sample asks Beam and the TV where the video is, each on its own, while actions runs; and until it
// plays, which app is on screen.
func (m *timing) sample(ctx context.Context, player *dlna.Player, actions func(context.Context, *timing) error) error {
	sampling, stop := context.WithCancelCause(ctx)
	var both sync.WaitGroup
	every := func(ask func() error) {
		both.Add(1)
		go func() {
			defer both.Done()
			for sampling.Err() == nil {
				gap := timingGap
				if !m.playing.Load() {
					gap = time.Second // what may be a slow load isn't asked more than the caster asks
				}
				next := time.Now().Add(gap)
				if err := ask(); err != nil && sampling.Err() == nil {
					stop(err)
				}
				m.r.pause(sampling, time.Until(next))
			}
		}()
	}
	every(func() error {
		if !m.sent.Load() {
			return nil
		}
		p, err := m.r.start(sampling, []string{"cast", "status", "--json"}, nil, childIO{})
		if err != nil {
			return err // another device at the TV's address, say: nothing more is asked of it
		}
		from := m.now()
		result, err := p.wait(sampling)
		var s castSnapshot
		if err == nil && (result.Code != 0 || json.Unmarshal([]byte(result.Out), &s) != nil) {
			err = errors.New("beam cast status didn't say where the video is: " + m.r.diagnostic(result))
		}
		if err != nil {
			return err
		}
		to := m.now()
		m.add(&m.beam, "beam", timingSample{(from + to) / 2, s.State, s.Position}, fmt.Sprintf("%.2f", to-from))
		return nil
	})
	every(func() error {
		from, second := m.now(), -1
		state := player.State(sampling)
		said := m.now()
		if at, known, _ := player.Position(sampling); known {
			second = int(at)
		}
		if sampling.Err() == nil {
			to := m.now()
			m.add(&m.tv, "tv", timingSample{(from + to) / 2, state, second}, fmt.Sprintf("%.2f+%.2f", said-from, to-said))
		}
		return nil
	})
	every(func() error {
		if m.playing.Load() {
			return nil // another question to the TV would only be in the way of the clock's
		}
		from := m.now()
		tv, err := m.r.status(sampling)
		if errors.Is(err, errDifferentMAC) {
			return err
		}
		app := fmt.Sprintf("app %s %q", tv.App, tv.reportedPower)
		if err != nil {
			app = "app ? (" + m.r.hidden(err.Error()) + ")"
		}
		if to := m.now(); sampling.Err() == nil {
			m.say(timingLine{(from + to) / 2, fmt.Sprintf("%s %.2f", app, to-from)})
		}
		return nil
	})
	err := actions(sampling, m)
	if cause := context.Cause(sampling); cause != nil {
		err = cause
	}
	stop(nil)
	both.Wait()
	return err
}

// add takes a sample, and its line: when, who, the state, the second, and how long it took to say.
func (m *timing) add(to *[]timingSample, who string, s timingSample, took string) {
	second := "-"
	if s.second >= 0 {
		second = strconv.Itoa(s.second)
	}
	m.say(timingLine{s.at, fmt.Sprintf("%s %.20s %s %s", who, s.state, second, took)})
	m.mu.Lock()
	defer m.mu.Unlock()
	*to = append(*to, s)
}

func (m *timing) say(l timingLine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lines = append(m.lines, l)
}

// do runs one beam cast command, and gives when it began.
func (m *timing) do(ctx context.Context, words ...string) (float64, error) {
	from := m.now()
	m.asked = append(m.asked, timingCommand{from, words[0]})
	_, err := m.r.okWithin(ctx, 60*time.Second, append([]string{"cast"}, words...)...)
	return from, err
}

// then is do, and a wait after it.
func (m *timing) then(ctx context.Context, wait time.Duration, words ...string) error {
	if _, err := m.do(ctx, words...); err != nil {
		return err
	}
	return m.r.pause(ctx, wait)
}

func (m *timing) watchPause(ctx context.Context, name string, from float64, wait time.Duration, stepBy float64) error {
	if err := m.r.pause(ctx, wait); err != nil {
		return err
	}
	to := m.now()
	m.checks = append(m.checks, timingCheck{name, func(beam, tv []timingSample) (string, bool) { return judgePause(beam, tv, from, to, stepBy) }})
	return nil
}

func (m *timing) watchSeek(ctx context.Context, name string, target int, wait time.Duration, words ...string) error {
	from, err := m.do(ctx, words...)
	if err != nil {
		return err
	}
	done := m.now()
	if err = m.r.pause(ctx, wait); err != nil {
		return err
	}
	to := m.now()
	m.checks = append(m.checks, timingCheck{name, func(beam, tv []timingSample) (string, bool) { return judgeSeek(beam, tv, from, done, to, target) }})
	return nil
}

// print writes a line for each sample, in order, then one for each pause Beam wasn't asked for: from
// the TV's own remote, say.
func (m *timing) print(out io.Writer) {
	slices.SortStableFunc(m.lines, func(a, b timingLine) int { return cmp.Compare(a.at, b.at) })
	for _, l := range m.lines {
		fmt.Fprintf(out, "e2e: sample %.2f %s\n", l.at, l.text)
	}
	for _, s := range unaskedPauses(m.tv, m.asked) {
		fmt.Fprintf(out, "e2e: the TV paused by itself %.2f s in, at %d: Beam wasn't asked to\n", s.at, s.second)
	}
}

// judge prints what each action came to; the error names those that failed.
func (m *timing) judge(out io.Writer) error {
	var failed []error
	for _, c := range m.checks {
		text, ok := c.judge(m.beam, m.tv)
		word := "ok"
		if !ok {
			word = "WRONG"
			failed = append(failed, fmt.Errorf("%s: %s", c.name, text))
		}
		fmt.Fprintf(out, "e2e: %s: %s: %s\n", c.name, word, text)
	}
	return errors.Join(failed...)
}
