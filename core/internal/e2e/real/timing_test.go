//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// recorded is a run on the real LG with #730's eb754a7a (2026-12-22), before its last change to
// seeks. Its samples hold a time, a state and a second; its events a command's start and end.
type recorded struct {
	beam, tv []timingSample
	events   []struct {
		from, done float64
		words      string
	}
}

func readRecorded(t *testing.T, name string) recorded {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "lg-timing-"+name+".json"))
	check(t, err)
	var file struct{ Beam, TV, Events [][3]any }
	check(t, json.Unmarshal(raw, &file))
	var out recorded
	samples := func(rows [][3]any) []timingSample {
		var out []timingSample
		for _, row := range rows {
			second := -1
			if n, ok := row[2].(float64); ok {
				second = int(n)
			}
			out = append(out, timingSample{row[0].(float64), row[1].(string), second})
		}
		return out
	}
	out.beam, out.tv = samples(file.Beam), samples(file.TV)
	for _, row := range file.Events {
		out.events = append(out.events, struct {
			from, done float64
			words      string
		}{row[0].(float64), row[1].(float64), row[2].(string)})
	}
	return out
}

func TestTimingVerdictsOnARealLG(t *testing.T) {
	t.Run("pauses", func(t *testing.T) {
		r, seen := readRecorded(t, "pauses"), 0
		for i, e := range r.events {
			if e.words != "pause" {
				continue
			}
			seen++
			if text, ok := judgePause(r.beam, r.tv, e.from, r.events[i+1].from, 2); !ok {
				t.Errorf("pause %d: %s", seen, text)
			}
		}
		same(t, seen, 10)
	})
	t.Run("quick pauses", func(t *testing.T) {
		r, seen := readRecorded(t, "quick"), 0
		for i := 3; i < len(r.events); i += 4 { // seek; pause, resume, pause, resume; ...
			seen++
			same(t, r.events[i].words, "pause")
			if text, ok := judgePause(r.beam, r.tv, r.events[i].from, r.events[i+1].from, 6); !ok {
				t.Errorf("quick pause %d: %s", seen, text)
			}
		}
		same(t, seen, 3)
	})
	// Beam was about 1.5 s behind for seconds after most, so one second behind and two in turn.
	t.Run("seeks", func(t *testing.T) {
		r, wrong := readRecorded(t, "seeks"), 0
		for i, e := range r.events[1:] {
			target, to := 0, e.from+8
			fmt.Sscanf(e.words, "seek %d", &target)
			if i+2 < len(r.events) {
				to = r.events[i+2].from
			}
			text, ok := judgeSeek(r.beam, r.tv, e.from, e.done, to, target)
			t.Logf("%s: %t: %s", e.words, ok, text)
			if !ok {
				wrong++
			}
		}
		same(t, wrong, 7)
	})
	// 30ac76e1 on 2026-12-23: seek 35 landed on the keyframe before, at 30, and status went there
	// 3.3 s later (#781); then the TV was paused by itself, at 116 (#782). The seek's own start and
	// end weren't kept: here they're from the samples around it.
	t.Run("a seek between keyframes, and a pause of its own", func(t *testing.T) {
		r := readRecorded(t, "keyframe")
		e := r.events[0]
		text, ok := judgeSeek(r.beam, r.tv, e.from, e.done, e.from+7.5, 35)
		same(t, ok, false)
		includes(t, text, "the TV landed at 30, Beam went there after 3.3 s")
		unasked := unaskedPauses(r.tv, []timingCommand{{e.from, "seek"}})
		same(t, len(unasked), 1)
		same(t, unasked[0].second, 116)
	})
}

// A TV may say the target of a seek first, and then the keyframe before it, where it goes on from:
// status may go back once then, soon.
func TestTimingJudgesASeekToAKeyframe(t *testing.T) {
	from := func(at0, second float64) func(float64) int {
		return func(at float64) int { return int(second + at - at0) }
	}
	tv := func(says float64) []timingSample { // 35 until says, then 30 and on
		return each(8, "PLAYING", func(at float64) int {
			if at < says {
				return 35
			}
			return from(says, 30)(at)
		})
	}
	beam := func(goes float64, then func(float64) int) []timingSample {
		return each(8, "playing", func(at float64) int {
			if at < goes {
				return from(0, 35)(at)
			}
			return then(at)
		})
	}
	for _, c := range []struct {
		name     string
		beam, tv []timingSample
		ok       bool
	}{
		{"soon after it", beam(2.5, from(1, 30)), tv(1), true},
		{"the TV never says the target", beam(1.5, from(0, 30)), tv(0), true},
		{"late", beam(4.5, from(1, 30)), tv(1), false},
		{"never", beam(9, nil), tv(1), false},
		{"back twice", beam(2.5, func(at float64) int { return from(1, 30)(at) - int(at/6)*2 }), tv(1), false},
		{"to another place", beam(2.5, from(1, 27)), tv(1), false},
		{"though the TV stayed", beam(2.5, from(1, 30)), each(8, "PLAYING", from(0, 35)), false},
	} {
		if text, ok := judgeSeek(c.beam, c.tv, 0, 0, 8, 35); ok != c.ok {
			t.Errorf("%s: %t: %s", c.name, ok, text)
		}
	}
}

// A pause nobody asked Beam for is told apart from one it was.
func TestTimingTellsAPauseOfTheTVsOwn(t *testing.T) {
	var tv []timingSample
	for i, state := range []string{"PLAYING", "PAUSED_PLAYBACK", "TRANSITIONING", "PLAYING", "TRANSITIONING", "PAUSED_PLAYBACK", "PAUSED_PLAYBACK"} {
		tv = append(tv, timingSample{float64(i), state, 10 + i})
	}
	seconds := func(commands ...timingCommand) (out []int) {
		for _, s := range unaskedPauses(tv, commands) {
			out = append(out, s.second)
		}
		return out
	}
	same(t, seconds(timingCommand{0.5, "pause"}, timingCommand{1.5, "resume"}, timingCommand{3.5, "seek"}), []int{15})
	same(t, seconds(timingCommand{0.5, "pause"}, timingCommand{1.5, "resume"}, timingCommand{3.5, "pause"}), []int(nil))
	same(t, seconds(timingCommand{0.5, "pause"}, timingCommand{0.6, "seek"}, timingCommand{1.5, "prev"}, timingCommand{3.5, "pause"}, timingCommand{3.6, "seek"}), []int(nil))
	same(t, seconds(), []int{11, 15})
}

// each samples what says gives, every quarter second from 0 to end.
func each(end float64, state string, says func(at float64) int) []timingSample {
	var out []timingSample
	for at := 0.0; at < end; at += 0.25 {
		out = append(out, timingSample{at, state, says(at)})
	}
	return out
}

func TestTimingJudgesAPause(t *testing.T) {
	at := func(first int, steps ...float64) func(float64) int {
		return func(now float64) int {
			second := first
			for _, s := range steps {
				if now >= s {
					second++
				}
			}
			return second
		}
	}
	tv := each(6, "PAUSED_PLAYBACK", at(41))
	for _, c := range []struct {
		name string
		beam []timingSample
		tv   []timingSample
		ok   bool
	}{
		{"stands at the TV's second", each(6, "paused", at(41)), tv, true},
		{"stands a second ahead", each(6, "paused", at(42)), tv, true},
		{"comes to the TV's second at once", each(6, "paused", at(40, 1)), tv, true},
		{"comes to it late, as before #730", each(6, "paused", at(40, 4)), tv, false},
		{"ends a second behind", each(6, "paused", at(40)), tv, false},
		{"ends two ahead", each(6, "paused", at(43)), tv, false},
		{"moves on twice", each(6, "paused", at(40, 0.5, 1)), tv, false},
		{"goes back", each(6, "paused", func(now float64) int { return 42 - at(0, 1)(now) }), tv, false},
		{"goes back and on again", each(6, "paused", func(now float64) int { return 41 - at(0, 1)(now) + at(0, 1.5)(now) }), tv, false},
		{"Beam never says paused", each(6, "playing", at(41)), tv, false},
		{"the TV never says paused", each(6, "paused", at(41)), each(6, "PLAYING", at(41)), false},
		{"the TV doesn't say where", each(6, "paused", at(41)), each(6, "PAUSED_PLAYBACK", func(float64) int { return -1 }), false},
	} {
		if text, ok := judgePause(c.beam, c.tv, 0, 6, 2); ok != c.ok {
			t.Errorf("%s: %t: %s", c.name, ok, text)
		}
	}
	// Only what was said during the pause counts.
	late := append(each(6, "paused", at(41)), timingSample{6.2, "paused", 50})
	if text, ok := judgePause(late, tv, 0, 6, 2); !ok {
		t.Errorf("a sample after the pause counted: %s", text)
	}
}

func TestTimingJudgesASeek(t *testing.T) {
	// clock goes on from 90 after start, from the old place, 37, before seek took it there.
	clock := func(start float64) func(float64) int {
		return func(now float64) int {
			if now < 0.5 {
				return 37
			}
			return 90 + int(math.Max(0, now-start))
		}
	}
	but := func(says func(float64) int, from, to float64, by int) func(float64) int {
		return func(now float64) int {
			if now >= from && now < to {
				return says(now) + by
			}
			return says(now)
		}
	}
	onTime, late := each(7, "PLAYING", clock(0.9)), each(7, "PLAYING", clock(1.9))
	for _, c := range []struct {
		name string
		beam func(float64) int
		tv   []timingSample
		ok   bool
	}{
		{"with the TV", clock(0.9), onTime, true},
		{"up to a second ahead", clock(0), onTime, true},
		{"up to a second behind", clock(1.2), onTime, true},
		{"two ahead only till a late TV starts", func(now float64) int {
			if now < 2.9 {
				return clock(0.5)(now)
			}
			return 92 + int(now-2.9)
		}, late, true},
		{"the TV's clock jumps two for a sample", clock(0.9), each(7, "PLAYING", but(clock(0.9), 4, 4.25, 2)), true},
		{"two behind and one in turn", clock(2.4), onTime, false},
		{"two behind for a second", but(clock(0.9), 3, 4, -2), onTime, false},
		{"two behind all along", clock(2.9), onTime, false},
		{"three off once", clock(0.9), each(7, "PLAYING", but(clock(0.9), 4, 4.25, 3)), false},
		{"goes back a second", but(clock(0.9), 4.25, 4.5, -1), onTime, false},
		{"back at the old place", but(clock(0.9), 1, 1.25, -53), onTime, false},
		{"stands for over two seconds", func(now float64) int { return min(clock(0)(now), 92+int(now/4.5)*3) }, onTime, false},
		{"never gets there", func(float64) int { return 37 }, onTime, false},
		{"the TV never goes on", clock(0.9), each(7, "PLAYING", func(float64) int { return 90 }), false},
		{"the TV isn't playing", clock(0.9), each(7, "STOPPED", clock(0.9)), false},
	} {
		if text, ok := judgeSeek(each(7, "playing", c.beam), c.tv, 0, 0.5, 7, 90); ok != c.ok {
			t.Errorf("%s: %t: %s", c.name, ok, text)
		}
	}
	// Beam's samples stop, so none is near the TV's.
	if text, ok := judgeSeek(each(1, "playing", clock(0.9)), onTime, 0, 0.5, 7, 90); ok {
		t.Errorf("no sample to compare: %s", text)
	}
}

func TestTimingJudgesASeekThenAPause(t *testing.T) {
	// A seek to 90 at 0, taken at 0.5; paused at 1.6 and resumed at 4.6, done by 4.8; to 12.
	tvAt := func(now float64) (string, int) {
		switch {
		case now < 0.5:
			return "PLAYING", 37
		case now < 1.6:
			return "PLAYING", 90 + int(now-0.5)
		case now < 4.6:
			return "PAUSED_PLAYBACK", 91
		}
		return "PLAYING", 91 + int(math.Max(0, now-5))
	}
	samples := func(at func(float64) (string, int)) []timingSample {
		var out []timingSample
		for now := 0.0; now < 12; now += 0.25 {
			state, second := at(now)
			out = append(out, timingSample{now, state, second})
		}
		return out
	}
	good := func(now float64) (string, int) {
		state, second := tvAt(now)
		if state == "PAUSED_PLAYBACK" {
			return "paused", second
		}
		return "playing", second
	}
	off := func(from, to float64, by int) func(float64) (string, int) {
		return func(now float64) (string, int) {
			state, second := good(now)
			if now >= from && now < to {
				second += by
			}
			return state, second
		}
	}
	for _, c := range []struct {
		name string
		beam func(float64) (string, int)
		tv   func(float64) (string, int)
		ok   bool
	}{
		{"with the TV", good, tvAt, true},
		{"a second on from the pause", func(now float64) (string, int) {
			state, second := good(now)
			if now >= 1 {
				second = max(92, 93+int(math.Floor(now-6.2)))
			}
			return state, second
		}, tvAt, true},
		{"back as it's paused", off(1.25, 1.75, 1), tvAt, false},
		{"back in the pause", off(1.6, 3, 1), tvAt, false},
		{"back as it's resumed", off(1, 4.6, 1), tvAt, false},
		{"back once it plays", off(7, 7.5, 2), tvAt, false},
		{"three on from there", off(5, 12, 3), tvAt, false},
		{"the TV never paused", good, func(now float64) (string, int) { _, at := tvAt(now); return "PLAYING", at }, false},
		{"the TV never goes on", good, func(now float64) (string, int) { return tvAt(math.Min(now, 4)) }, false},
	} {
		if text, ok := judgeSeekThenPause(samples(c.beam), samples(c.tv), 0, 4.6, 4.8, 12, 90); ok != c.ok {
			t.Errorf("%s: %t: %s", c.name, ok, text)
		}
	}
}

func TestTimingRunsOnlyByName(t *testing.T) {
	r := &runner{root: "/private/scratch", intent: Intent{generic: true}}
	clip := filepath.Join(r.root, "Videos", timingClipName)
	commands := [][]string{{"cast", "seek", "90"}, {"cast", clip}, {"tv", "key", "PAUSE"}}
	for _, args := range commands {
		if allowedArgs(r, args) {
			t.Errorf("allowed %q in a run that chose no journey", args)
		}
	}
	if err := castTiming(timePauses(1))(context.Background(), r, io.Discard); err == nil || !strings.Contains(err.Error(), "RIMOKON_E2E_RUN=timing") {
		t.Errorf("a run that chose no journey: %v", err)
	}
	if err := castStarts(1)(context.Background(), r, io.Discard); err == nil || !strings.Contains(err.Error(), "RIMOKON_E2E_RUN=timing") {
		t.Errorf("starts in a run that chose no journey: %v", err)
	}
	r.intent.run = regexp.MustCompile("timing")
	for _, args := range commands {
		if !allowedArgs(r, args) {
			t.Errorf("refused %q", args)
		}
	}
	for _, args := range [][]string{{"cast", "seek"}, {"cast", "seek", "-5"}, {"cast", "seek", "200"}, {"cast", "seek", "090"}, {"cast", "seek", "90", "x"}, {"cast", "pause", "x"}, {"cast", "/home/" + timingClipName}, {"cast", "toggle"}, {"tv", "key", "PLAY"}, {"tv", "key", "PAUSE", "PAUSE"}} {
		if allowedArgs(r, args) {
			t.Errorf("allowed %q", args)
		}
	}
	for pattern, want := range map[string]int{"cast": 0, "timing": 6, "timing_of_jumps": 1, "timing_of_starts": 1, "timing_of_pauses": 1, "timing_of_quick": 1, "timing_of_seeks": 2, "timing_of_seeks_then": 1} {
		got := 0
		for _, j := range selectJourneys(genericJourneys, regexp.MustCompile(pattern)) {
			if strings.HasPrefix(j.name, "timing_") {
				got++
			}
		}
		same(t, got, want)
	}
}

// A pause, a seek, a prev, and a pause soon after a seek on the simulated LG. The real run takes 12 minutes.
func TestTimingOnFakeDevices(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	actions := func(ctx context.Context, m *timing) error {
		for _, part := range []func(context.Context, *timing) error{timePauses(1), timeSeeks(90), timeSeeksThenPauses(120)} {
			if err := part(ctx, m); err != nil {
				return err
			}
		}
		return nil
	}
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_of_each", castTiming(actions)}, {"timing_starts", castStarts(2)}})
	if err != nil {
		t.Fatalf("timing: %v\n%s\n%s", err, out.String(), diag.String())
	}
	includes(t, out.String(), "PASS timing_of_each\n")
	for _, name := range []string{"pause 1", "seek to 90", "prev to 0", "seek to 120, then a pause"} {
		includes(t, diag.String(), "e2e: "+name+": ok: ")
	}
	if n := strings.Count(diag.String(), " beam playing "); n < 30 {
		t.Errorf("only %d samples of Beam playing", n)
	}
	includes(t, diag.String(), " tv PAUSED_PLAYBACK ")
	includes(t, out.String(), "PASS timing_starts\n")
	for i := range 2 {
		for _, over := range []string{"", ", over the one that plays"} {
			if !regexp.MustCompile(fmt.Sprintf(`e2e: start %d%s: ok: cast status said playing after \d+\.\d s; the TV's clock moved by \d+\.\d s; the TV answered Play after \d\.\d s; it said .*PLAYING from \d+\.\d s\n`, i+1, over)).MatchString(diag.String()) {
				t.Errorf("start %d%s isn't timed\n%s", i+1, over, diag.String())
			}
		}
	}
	// Sampled from the load on: the TV says what it does before Beam says playing.
	if tv, playing := strings.Index(diag.String(), " tv "), strings.Index(diag.String(), " beam playing "); tv < 0 || playing < tv {
		t.Error("no sample of the TV before the cast played")
	}
	// The starts give the caster's log each time, to compare with one that hangs; the rest only on a failure.
	timed, starts, _ := strings.Cut(diag.String(), "seek to 120, then a pause: ok")
	same(t, strings.Contains(timed, "e2e: cast log: "), false)
	same(t, strings.Count(starts, " Play: answered after "), 4) // each start has another over it
	if strings.Contains(out.String()+diag.String(), f.tv.Host()) {
		t.Error("the output gives the TV's address")
	}
	same(t, f.tv.State().Volume, before.Volume)
	f.verify(t, before)
}

// A TV paused by somebody else: the log says so, and what's judged wrong gets the caster's log.
func TestTimingOfATVPausedByItself(t *testing.T) {
	f := setupFake(t)
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	keyframes := ""
	actions := func(ctx context.Context, m *timing) error {
		cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v", "-skip_frame", "nokey", "-show_entries", "frame=pts_time", "-of", "csv=p=0",
			filepath.Join(m.r.root, "Videos", timingClipName))
		out, err := cmd.Output()
		if err != nil {
			return err
		}
		keyframes = strings.Join(strings.Fields(strings.ReplaceAll(string(out), ",", " ")), " ")
		player, err := dlna.FindPlayer(ctx, f.tv.Host(), 0)
		if err != nil {
			return err
		}
		if err = player.Pause(ctx); err != nil {
			return err
		}
		if err = m.r.pause(ctx, time.Second); err != nil {
			return err
		}
		return m.watchSeek(ctx, "seek to 70", 70, 3*time.Second, "seek", "70")
	}
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_paused", castTiming(actions)}})
	if err == nil || !strings.Contains(err.Error(), "seek to 70: ") {
		t.Fatalf("%v\n%s", err, diag.String())
	}
	if !regexp.MustCompile(`(?m)^e2e: the TV paused by itself \d+\.\d\d s in, at \d+: Beam wasn't asked to$`).MatchString(diag.String()) {
		t.Errorf("nothing says the TV paused\n%s", diag.String())
	}
	includes(t, diag.String(), "e2e: seek to 70: WRONG: ")
	same(t, strings.Count(diag.String(), " Play: answered after "), 1)
	var want []string
	for at := 0; at < timingClipSeconds; at += timingKeyframes {
		want = append(want, fmt.Sprintf("%d.000000", at))
	}
	same(t, keyframes, strings.Join(want, " "))
	f.verify(t, before)
}

// A command that fails ends the sampling and the journey, which quits its caster.
func TestTimingEndsWithAFailedCommand(t *testing.T) {
	same(t, timingSettles, 7*time.Second) // as a real run has it
	defer func(was time.Duration) { timingSettles = was }(timingSettles)
	timingSettles = 0
	f := setupFake(t)
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	var out, diag bytes.Buffer
	began := time.Now()
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_fails", castTiming(func(ctx context.Context, m *timing) error {
		m.checks = append(m.checks, timingCheck{"before it", func(beam, _ []timingSample) (string, bool) { return "judged", len(beam) > 0 }})
		_, err := m.do(ctx, "toggle") // not one of its commands
		return err
	})}})
	if err == nil || !strings.Contains(err.Error(), "outside the directed LG journey allowlist") {
		t.Fatalf("%v\n%s", err, diag.String())
	}
	if took := time.Since(began); took > time.Minute {
		t.Errorf("it took %s", took)
	}
	includes(t, out.String(), "FAIL timing_fails\n")
	includes(t, diag.String(), "e2e: before it: ok: judged\n") // what it did before that is judged still
	includes(t, diag.String(), "e2e: sample ")
	f.verify(t, before)
}

// A start the TV never finishes says what Beam and the TV said from the load on, and the caster's
// log, with no address; the starts after it are tried too.
func TestTimingOfAStartThatHangs(t *testing.T) {
	same(t, timingStarts, 75*time.Second) // as a real run has it: past Beam's own error, at 60 s
	defer func(was time.Duration) { timingStarts = was }(timingStarts)
	timingStarts = 5 * time.Second
	f := setupFakeLoading(t, "living", lg.Load{Unknown: time.Hour})
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_starts", castStarts(2)}}) // neither has another over it
	if err == nil {
		t.Fatalf("a cast that never played passed\n%s", diag.String())
	}
	includes(t, out.String(), "FAIL timing_starts\n")
	for _, want := range []string{
		"e2e: the TV: power \"Active\", app com.webos.app.livetv\n",
		"starting: the TV says TRANSITIONING, at 0:00\n", " Play: answered after 0.",
		"e2e: start 1: WRONG: ", "e2e: start 2: WRONG: ",
	} {
		includes(t, diag.String(), want)
	}
	// Each second: what Beam says; what the TV says, and how long its two answers took; the app.
	for _, want := range []string{
		`(?m)^e2e: sample \d+\.\d\d beam starting 0 \d\.\d\d$`, `(?m)^e2e: sample \d+\.\d\d tv TRANSITIONING 0 \d\.\d\d\+\d\.\d\d$`,
		`(?m)^e2e: sample \d+\.\d\d app com\.webos\.app\.livetv "Active" \d\.\d\d$`,
	} {
		if n := len(regexp.MustCompile(want).FindAllString(diag.String(), -1)); n < 6 { // two starts, 5 s each
			t.Errorf("%d lines of %s\n%s", n, want, diag.String())
		}
	}
	if !regexp.MustCompile(`(?m)^e2e: beam log: \S+ cast INFO \[\d+\] `).MatchString(diag.String()) {
		t.Errorf("no line of Beam's own log\n%s", diag.String())
	}
	if strings.Contains(out.String()+diag.String(), f.tv.Host()) {
		t.Error("the output gives the TV's address")
	}
	f.verify(t, before)
}

// The check waits for Beam's own error, which comes 60 s after the load: with it, the TV answered.
func TestTimingWaitsForBeamsOwnError(t *testing.T) {
	f := setupFakeLoading(t, "living", lg.Load{Unknown: time.Hour})
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_starts", castStarts(1)}})
	if err == nil || !strings.Contains(err.Error(), "The TV fetched the start of the video but didn't play it") {
		t.Fatalf("%v\n%s", err, diag.String())
	}
	includes(t, diag.String(), " Play: answered after 0.")
	if !regexp.MustCompile(`e2e: start 1: WRONG: .*The TV fetched the start of the video but didn't play it`).MatchString(diag.String()) {
		t.Errorf("the start doesn't say why\n%s", diag.String())
	}
	f.verify(t, before)
}

// An LG may hold Play for 30 s, answer 500, and play all along: the cast plays, and the log has it.
func TestTimingOfAPlayTheTVHolds(t *testing.T) {
	f := setupFakeLoading(t, "living", lg.Load{Held: 30 * time.Second})
	before := f.tv.State()
	intent := genericWithoutWake(t, f)
	intent.run = regexp.MustCompile("^timing_")
	held := timed(func(ctx context.Context, r *runner, diagnostic io.Writer) error {
		_, err := timeCast(ctx, r, diagnostic, true, func(ctx context.Context, m *timing) error { return m.r.pause(ctx, 31*time.Second) })
		return err
	})
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_held", held}})
	if err != nil {
		t.Fatalf("%v\n%s", err, diag.String())
	}
	if !regexp.MustCompile(` Play: HTTP 500, UPnP error 501 after 30\.\ds\n`).MatchString(diag.String()) {
		t.Errorf("the log hasn't the TV's answer\n%s", diag.String())
	}
	if !regexp.MustCompile(`sample \d\.\d\d beam playing `).MatchString(diag.String()) {
		t.Errorf("it wasn't playing within 10 s\n%s", diag.String())
	}
	f.verify(t, before)
}

func TestCastLogHasNoAddress(t *testing.T) {
	r := &runner{root: "/private/scratch"}
	r.selection.TV.Host = "fd00::20"
	for line, want := range map[string]string{
		"GET http://192.0.2.20:8765/file/a from 192.0.2.7": "GET http://<address>:8765/file/a from <address>",
		"the TV at [fd00::20]:9197":                        "the TV at [<address>]:9197",
		"mac 02:00:00:00:00:99, 02-00-00-00-00-99":         "mac <address>, <address>",
		"/private/scratch/state/cast at 10:58:01":          "<scratch>/state/cast at 10:58:01",
		"a\x1b[31mred": "a [31mred",
	} {
		same(t, r.hidden(line), want)
	}
}
