package androidtv

import (
	"context"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
)

// How often the pipe asks what plays (every playPoll ticks), the tick, and how long an
// answer may take; after playFailures failures in a row it asks five times less often.
var (
	playTick = time.Second
	playWait = 6 * time.Second
)

const (
	playPoll     = 3
	playFailures = 3
)

// playWatch says what plays in the pipe: asked over adb every playPoll ticks and counted on
// each second in between, said when it changes.
type playWatch struct {
	p *pipe
	t *adbTV

	// with p.mu held
	now     *device.Playing
	at      time.Time // when now was asked
	last    *device.Playing
	spoke   bool
	gen     int // goes up with each seek: an answer asked for before one is out of date
	seeking bool
}

// followPlaying says what plays until ctx is done, once adb reaches the TV, and gives the
// watch to started, for seeks.
func (p *pipe) followPlaying(ctx context.Context, started chan<- *playWatch) {
	t, err := p.s.d.adbDevice(ctx, "what's playing", adbTimeout)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		p.say("network debugging is set up but adb can't reach the TV; no playbar (see: " + p.s.d.beam("tv adb status") + ")")
		return
	}
	w := &playWatch{p: p, t: t}
	started <- w
	w.run(ctx)
}

// tell says what plays now, if it changed, with p.mu held.
func (w *playWatch) tell() {
	cur := w.now
	if cur != nil && cur.State == "playing" {
		c := *cur
		c.Position = (c.Position + time.Since(w.at)).Truncate(time.Second)
		cur = &c
	}
	if w.spoke && (cur == nil) == (w.last == nil) && (cur == nil || *cur == *w.last) {
		return
	}
	w.last, w.spoke = cur, true
	w.p.emit(jsonv.NewObject().Set("playing", device.PlayingJSON(cur)))
}

func (w *playWatch) run(ctx context.Context) {
	failures := 0
	for ctx.Err() == nil {
		w.p.mu.Lock()
		gen := w.gen
		w.p.mu.Unlock()
		now, err := w.t.nowPlaying(ctx, playWait)
		if ctx.Err() != nil {
			return
		}
		w.p.mu.Lock()
		if gen == w.gen { // else a seek moved it meanwhile, and said where it is now
			w.now, w.at = now, time.Now()
		}
		w.p.mu.Unlock()
		if err == nil {
			failures = 0
		} else if failures++; failures == playFailures { // said once, then tried more slowly
			w.p.say("what's playing: %v", err)
		}
		for range pollTicks(failures) {
			if ctx.Err() != nil {
				return
			}
			w.p.mu.Lock()
			w.tell()
			w.p.mu.Unlock()
			sleep(ctx, playTick)
		}
	}
}

// pollTicks is how many ticks until what plays is asked for again, after failures in a row.
func pollTicks(failures int) int {
	if failures >= playFailures {
		return playPoll * 5
	}
	return playPoll
}

// seek steps what plays to secs, in the background, one at a time: the playbar sends the
// next once this one's reported.
func (w *playWatch) seek(ctx context.Context, tasks *sync.WaitGroup, secs int) {
	w.p.mu.Lock()
	defer w.p.mu.Unlock()
	if w.seeking {
		return
	}
	w.seeking = true
	w.gen++
	inBackground(tasks, func() {
		_, err := w.t.seek(ctx, secs)
		var now *device.Playing
		if err == nil {
			now, err = w.t.nowPlaying(ctx, playWait)
		}
		if err != nil && ctx.Err() == nil {
			w.p.say("seek: %v", err)
		}
		w.p.mu.Lock()
		defer w.p.mu.Unlock()
		w.seeking = false
		if err == nil {
			w.gen++ // answers asked for during the seek are out of date too
			w.now, w.at = now, time.Now()
			w.tell()
		}
	})
}
