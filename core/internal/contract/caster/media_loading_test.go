//go:build linux || darwin

package caster

import (
	"testing"
	"time"
)

// #308: an LG given a 4K60 stream plays it while it says LG_TRANSITIONING all along, its clock at
// 0:00. It takes the conversion as it plays it, which is what says that it plays: the video
// counts as playing, its place going by the stream, long before the start's deadline.
func TestMediaStreamATVThatSaysItsLoading(t *testing.T) {
	f := newFixture(t)
	f.tv.SaysLoading("LG_TRANSITIONING")
	// A conversion that runs in real time: 80 KB a second, for longer than the test
	f.setPlan(object{"stream": object{"bytes": 8 << 20, "pace": 50}})
	film := f.video("a.avi", nil, mediaInfo(mediaAVI, "mpeg4", "aac"))
	f.ok("play", film)
	start := time.Now()
	f.untilFor(40*time.Second, object{"state": "playing", "mode": "stream"})
	if took := time.Since(start); took < 10*time.Second { // the stream's flow says it, and nothing before
		t.Errorf("playing after %s, before the TV had taken the stream for long", took)
	}
	f.untilFor(10*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 17 }})
	if st := f.tv.State(); st.State != "PLAYING" || len(st.Fetches) != 1 || st.Fetches[0].Done {
		t.Errorf("the TV: %+v", st)
	}
}
