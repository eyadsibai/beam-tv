//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// What came of a load is said from the TV's samples and its answer to Play: enough to tell whether
// sending Play once more could have helped (#770).
func TestTimingSaysWhatCameOfALoad(t *testing.T) {
	refused := &playAnswer{"HTTP 500, UPnP error 701", 0.2}
	tv := func(samples ...timingSample) []timingSample { return samples }
	for _, tc := range []struct {
		name   string
		load   timingLoad
		tv     []timingSample
		answer *playAnswer
		want   string
	}{
		{"it plays", timingLoad{played: 4, to: 9}, tv(timingSample{0.5, "STOPPED", 0}, timingSample{1.5, "TRANSITIONING", 0}, timingSample{2.5, "TRANSITIONING", 0}, timingSample{3.5, "PLAYING", 0}, timingSample{4.5, "PLAYING", 1}),
			&playAnswer{"answered", 0.1}, "cast status said playing after 4.0 s; the TV's clock moved by 4.5 s; the TV answered Play after 0.1 s; it said STOPPED from 0.5 s, TRANSITIONING from 1.5 s, PLAYING from 3.5 s"},
		{"it holds Play, and plays", timingLoad{played: 4, to: 31}, tv(timingSample{3.5, "PLAYING", 3}), &playAnswer{"HTTP 500, UPnP error 501", 30},
			"cast status said playing after 4.0 s; the TV's clock moved by 3.5 s; the TV's answer to Play after 30.0 s: HTTP 500, UPnP error 501; it said PLAYING from 3.5 s"},
		{"over one that plays", timingLoad{from: 20, played: 23, to: 28}, tv(timingSample{19.5, "PLAYING", 14}, timingSample{20.5, "PLAYING", 15}, timingSample{21.5, "STOPPED", 0}, timingSample{22.5, "PLAYING", 0}, timingSample{24, "PLAYING", 1}, timingSample{29, "STOPPED", 0}),
			&playAnswer{"answered", 0.1}, "cast status said playing after 3.0 s; the TV's clock moved by 4.0 s; the TV answered Play after 0.1 s; it said PLAYING from 0.5 s, STOPPED from 1.5 s, PLAYING from 2.5 s"},
		{"refused, and it stays stopped", timingLoad{to: 60}, tv(timingSample{0.5, "TRANSITIONING", 0}, timingSample{1.5, "STOPPED", 0}, timingSample{30, "NO_MEDIA_PRESENT", -1}, timingSample{59, "STOPPED", 0}), refused,
			"the TV's answer to Play after 0.2 s: HTTP 500, UPnP error 701; it said TRANSITIONING from 0.5 s, STOPPED from 1.5 s, NO_MEDIA_PRESENT from 30.0 s, STOPPED from 59.0 s; it had stood stopped for 58.5 s at the end"},
		{"refused, and still loading", timingLoad{to: 60}, tv(timingSample{0.5, "STOPPED", 0}, timingSample{1.5, "TRANSITIONING", 0}), refused,
			"the TV's answer to Play after 0.2 s: HTTP 500, UPnP error 701; it said STOPPED from 0.5 s, TRANSITIONING from 1.5 s; it had stood stopped for 0.0 s at the end"},
		{"no answer at all", timingLoad{to: 60}, nil, nil, "the TV didn't answer Play; it wasn't seen"},
	} {
		if got := tc.load.said(tc.tv, tc.answer); got != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, got, tc.want)
		}
	}
}

// The answers are those since the load, in turn, and from the start of a log that has begun again.
func TestTimingReadsTheAnswersToPlay(t *testing.T) {
	r := &runner{root: t.TempDir()}
	log := r.timingLogs()[0].path
	check(t, os.MkdirAll(filepath.Dir(log), 0o700))
	before := "24 Dec 10:00:01 DEBUG Play: answered after 0.3s\n"
	since := "24 Dec 10:01:01 DEBUG SetAVTransportURI: answered after 0.1s\n24 Dec 10:01:31 DEBUG Play: HTTP 500, UPnP error 501 after 30.1s\n24 Dec 10:02:01 DEBUG Play: no answer after 60.0s\n"
	want := []playAnswer{{"HTTP 500, UPnP error 501", 30.1}, {"no answer", 60}}
	m := &timing{r: r, logged: []int{len(before), 0}}
	same(t, len(m.playAnswers()), 0) // no log yet
	check(t, os.WriteFile(log, []byte(before+since), 0o600))
	same(t, m.playAnswers(), want)
	m.logged[0] = 10000
	same(t, m.playAnswers(), append([]playAnswer{{"answered", 0.3}}, want...))
}

// A TV that refuses Play and never plays: the line has its answer, and that it stood at STOPPED. One
// that holds its answer is watched until it comes.
func TestTimingOfWhatTheTVAnswersToPlay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		load  lg.Load
		fault string
		lines []string
	}{
		{"refused", lg.Load{}, lg.PlayRefused, []string{
			`start 1: WRONG: .*; the TV's answer to Play after 0\.\d s: HTTP 500, UPnP error 701; it said (.*, )?STOPPED from \d\.\d s; it had stood stopped for (1\d|9)\.\d s at the end`}},
		{"held", lg.Load{Held: 12 * time.Second}, "", []string{
			`start 1: ok: cast status said playing after \d\.\d s; .*; the TV's answer to Play after 12\.\d s: HTTP 500, UPnP error 501; it said .*PLAYING from \d\.\d s`,
			`start 1, over the one that plays: ok: cast status said playing after \d\.\d s; .*; the TV's answer to Play after 12\.\d s: HTTP 500, UPnP error 501; it said .*PLAYING from \d\.\d s`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.fault != "" {
				defer func(was time.Duration) { timingStarts = was }(timingStarts)
				timingStarts = 12 * time.Second
			}
			f := setupFakePlaying(t, "living", tc.load, tc.fault)
			before := f.tv.State()
			intent := genericWithoutWake(t, f)
			intent.run = regexp.MustCompile("^timing_")
			var out, diag bytes.Buffer
			err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"timing_starts", castStarts(1)}})
			if (err == nil) != (tc.fault == "") {
				t.Errorf("%v", err)
			}
			for _, want := range tc.lines {
				if !regexp.MustCompile(`(?m)^e2e: ` + want + `$`).MatchString(diag.String()) {
					t.Errorf("no line %q\n%s", want, diag.String())
				}
			}
			if strings.Contains(out.String()+diag.String(), f.tv.Host()) {
				t.Error("the output gives the TV's address")
			}
			f.verify(t, before)
		})
	}
}
