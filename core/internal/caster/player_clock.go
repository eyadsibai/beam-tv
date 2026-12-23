package caster

import (
	"math"
	"time"
)

// ---------- where the video is ----------

// queuePosition is where status says the video is, and what it counts on from meanwhile. The place
// starts over with a video that's got ready, and with a seek (goesTo); the counting with another
// state, and with a seek (stopsCounting).
//
// It isn't memberPosition, much as they look alike: between looks this one's status counts on from
// runsFrom by itself, for clients. A broadcast's clients are shown the second the TV last said, while
// its other TVs are taken to where it is by now, so that has both, from seen. Merged, one of the two
// would get the other's rules.
type queuePosition struct {
	at    float64 // seconds
	ahead float64 // how much of at is only what status counted to, as it was paused: sure is without it (#645)

	runsFrom time.Time // when at was where the TV was, its clock running on (zero: not seen to)
	goesOn   time.Time // after a seek a playing TV took, or a resume: when status counts on from, through graceSeek (#645)
	taken    taken     // the seek it's from, if it's from one
	stand    time.Time // when an LG's PLAYING after the load was believed, its clock at 0:00 since (standsFor)
	midRun   time.Time // the look the clock last moved at, as an LG says it's loading mid-play, its clock standing: runsFrom is it too (#664)
	held     bool      // a TV clock behind at isn't where it is: paused in such a stand, or it came back behind midRun's count
	heldMid  bool      // held is from midRun's count, not a stand at 0:00: a resume holds on
	eases    bool      // status counts at easePace, so the TV catches up (#666)
	easesTo  float64   // no further than here
	pausing  pausing

	flow   flowClock // how far the stream can support the local estimate, for a TV whose clock is stuck
	ticked time.Time // when at was last moved on, for that
}

// goesTo is for a place the TV said, or was taken to: nothing of it is status's own count.
func (c *queuePosition) goesTo(at float64) { c.at, c.ahead, c.eases = at, 0, false }

// stopsCounting is for another state, and for a seek: what status counted on from holds no more.
func (c *queuePosition) stopsCounting() {
	c.runsFrom, c.goesOn, c.stand, c.midRun = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	c.held, c.pausing = false, pausing{}
}

// where is where it is now, as status says: where the TV last said, run on while it plays and
// the TV is slow to say again (#629), while an LG's clock stands at 0:00 after a load (#636), or
// from where a seek took it or a resume went on, through graceSeek (#645). Where a seek by so
// much, or prev, goes from; a pause too, in such a stand or grace.
func (p *queuePlayer) where() float64 {
	if p.state != "playing" || p.pos.runsFrom.IsZero() {
		return p.pos.at
	}
	return runsOn(p.pos.at, p.pos.runsFrom, p.on.length, p.now(), p.runsUpTo(), p.runsAt())
}

// sure is where the TV last said it was, or was taken to, without what status has counted on to
// since: that's to show. What's kept to resume from, and whether the video is over, go by this.
func (p *queuePlayer) sure() float64 { return p.pos.at - p.pos.ahead }

// runsUpTo is how far status runs on from runsFrom: from an LG's first PLAYING, its clock
// standing, standsFor; from a seek or resume, seekRunsFor; runOn from any other.
func (p *queuePlayer) runsUpTo() time.Duration {
	switch {
	case !p.pos.stand.IsZero():
		return standsFor
	case !p.pos.midRun.IsZero(): // from its last moving look, however far on status was
		return max(1, runOn-time.Duration(p.pos.ahead*float64(time.Second)))
	case p.pos.eases:
		return easesFor(p.pos.at, p.pos.easesTo)
	case !p.pos.goesOn.IsZero():
		return seekRunsFor
	}
	return runOn
}

// runsAt is how fast it runs on.
func (p *queuePlayer) runsAt() float64 {
	if p.pos.eases {
		return easePace
	}
	return 1
}

// ease has status, come to shown by then, count on slowly until the TV is there too. What's kept is
// still where the TV was said to be.
func (p *queuePlayer) ease(sure, shown float64, read time.Time, runs bool) {
	p.pos.at, p.pos.ahead, p.pos.runsFrom = shown, shown-sure, read
	p.pos.eases, p.pos.easesTo = true, easesTo(sure, runs)
}

// standing is whether status still counts on from the LG's first PLAYING after the load (stand):
// while it says PLAYING with its clock at 0:00, or not saying where it is, up to standsFor. Once
// its clock moves, or it says otherwise, or that's past, it goes by the TV's clock again.
func (p *queuePlayer) standing(l looked, at float64, known bool, now time.Time) bool {
	if p.pos.stand.IsZero() {
		return false
	}
	if l.state != "PLAYING" || known && at >= 1 || p.heard.stuck || now.Sub(p.pos.stand) > standsFor {
		p.pos.stand = time.Time{}
		return false
	}
	return true
}

// stops has status count no further, and stay where it came to: the TV hasn't said it's there.
func (p *queuePlayer) stops() {
	was := p.pos.at
	p.pos.at = p.where()
	p.pos.ahead += p.pos.at - was
	p.pos.runsFrom, p.pos.eases = time.Time{}, false
}

// runs is for a look the TV's clock moved at: status runs on from there.
func (p *queuePlayer) runs(from time.Time) { p.pos.runsFrom, p.heard.wentOn = from, from }

// midStands is whether an LG plays on as it says it's loading mid-play, its clock standing where
// it last moved: then status runs on from the look it moved at, up to runOn, and goes on so
// through a look that doesn't say where it is. The real LG said
// LG_TRANSITIONING so, its clock at 0:03 for 5 s, then 0:08 (2026-12-22, twice in one run), 3 s
// into a video it had just loaded: so in the load's grace too, once its clock was seen to move.
func (p *queuePlayer) midStands(l looked, known bool, at float64, now time.Time) bool {
	if !p.pos.midRun.IsZero() {
		return !known || loading(l.state) && p.on.offset+at == p.sure()
	}
	if !p.tv.lg || p.state != "playing" || !loading(l.state) || !known || p.on.offset+at != p.sure() || p.heard.stuck || p.pos.held ||
		!p.pos.stand.IsZero() || p.heard.wentOn.IsZero() || now.Sub(p.heard.wentOn) > runOn { // (one that stood longer than that had stopped)
		return false
	}
	shown := p.where()
	p.pos.midRun, p.pos.runsFrom = p.heard.wentOn, p.heard.wentOn
	p.pos.goesTo(p.on.offset + at)
	if lead := shown - p.pos.at; shown > p.where() { // it stays there until the count has come to it (#666)
		p.pos.at, p.pos.ahead, p.pos.runsFrom = shown, lead, p.heard.wentOn.Add(time.Duration(lead*float64(time.Second)))
	}
	return true
}

// counting is whether status is at midRun's count, or holds where that came to: a pause stays there.
func (p *queuePlayer) counting() bool {
	return !p.pos.midRun.IsZero() || p.state == "playing" && p.pos.held
}

// holds is whether status stays at where midRun's count came to, the TV's clock at tv: while that's
// more than a second behind, so status doesn't step back, but no further than the count can have
// gone ahead of it. Any further and the TV was taken elsewhere: what it says goes.
func holds(count, tv float64) bool {
	behind := count - tv
	return behind > 1 && behind <= runOn.Seconds()+0.001 // (for rounding)
}

// holdEnds is whether status, held at a place the TV's clock was behind, goes by that again, which
// says tv: it has come on to there, or (mid: held from midRun's count) was taken elsewhere.
func holdEnds(at, tv float64, mid bool) bool { return tv >= at-1 || mid && !holds(at, tv) }

// cameBack is whether status holds where midRun's count came to, now that the count is over.
func (p *queuePlayer) cameBack(at float64) bool {
	if p.pos.midRun.IsZero() {
		return false
	}
	counted := p.where()
	if !holds(counted, p.on.offset+at) {
		return false
	}
	p.pos.at, p.pos.ahead, p.pos.held, p.pos.heldMid = counted, counted-(p.on.offset+at), true, true
	return true
}

// follows has status go by a TV that plays and says it's at tv as read, its clock moved since the
// last look or standing, status having come to shown by then. A DLNA TV says so in whole seconds, so
// it's up to a second further on (#666). A count that's come some way into that second goes on from
// there: the TV was at tv that long before. One that has come to the next second goes on slowly
// (easePace), until the TV is there. Any further off, the TV isn't where status thought: what it
// says goes.
func (p *queuePlayer) follows(tv, shown float64, read time.Time, moved bool) {
	eased := p.pos.eases
	p.pos.goesTo(tv)
	ahead := shown - tv
	if eased && !moved && ahead < 3 {
		ahead = min(ahead, 1.99) // its clock stopped: back to the second after it
	}
	if ahead <= 0 || ahead >= 2 || p.tv.cast() { // (a Cast device says to the millisecond)
		ahead = 0
	}
	if moved {
		p.runs(read)
	}
	switch {
	case ahead >= 1:
		p.ease(tv, tv+ahead, read, moved)
	case moved || ahead > 0:
		p.pos.runsFrom = read.Add(-time.Duration(ahead * float64(time.Second)))
	}
}

// stays is whether a paused status stays at shown, the TV paused at tv: in the same second or one
// next to it, which is as near as whole seconds tell (#666).
func stays(shown, tv float64) bool { return math.Abs(math.Floor(shown)-math.Floor(tv)) <= 1 }

// pausing is how a paused status comes to the TV's own second (#666). That's final once the TV
// itself says it's paused: if it's one ahead of where status was, status goes to it, once, and never
// back a second. Usually that's a look after the pause, in its grace. But soon after a load or a
// seek a TV may still say its old place, which can't be told from the new; and an LG's clock that
// stands isn't where it is. Then, and for anything further off, status waits for the grace to end.
type pausing struct {
	open  bool // status may still go on to the TV's second
	early bool // and as soon as the TV says it's paused

	said bool    // the TV has said where it's paused
	tv   float64 // there
}

// at is where status goes from shown, a TV that's paused saying tv, over: the pause's grace is; and
// whether what the TV says goes, for what's kept.
func (w *pausing) at(shown, tv float64, over bool) (at float64, goes bool) {
	on := math.Floor(tv) - math.Floor(shown)
	w.said, w.tv = true, tv
	move := w.open && on == 1 || over && !stays(shown, tv)
	if over || move {
		w.open = false
	}
	if move {
		return tv, true
	}
	return shown, over || on == 0
}

// settles has a paused status go by a TV that says it's paused at tv, over: the pause's grace is.
func (p *queuePlayer) settles(tv float64, over bool) {
	at, goes := p.pos.pausing.at(p.pos.at, tv, over)
	if goes {
		p.pos.at, p.pos.ahead = at, at-tv
	}
}

// halfway is the time between two: when a TV that took from asked to answered to say where it
// was most likely was there.
func halfway(asked, answered time.Time) time.Time { return asked.Add(answered.Sub(asked) / 2) }

// ---------- where it is by the stream, for a TV whose clock stands still ----------

// Only recent flow supports using a local estimate for a checkpoint or completion.
func (p *queuePlayer) positionTrusted() bool {
	return !p.heard.stuck || p.pos.flow.recent(p.now())
}

// tick moves on where a TV whose clock stands still is, by how long it has played since.
func (p *queuePlayer) tick() {
	if !p.heard.stuck {
		p.pos.ticked = p.now()
		return
	}
	fetched := p.fetched()
	now := p.now()
	played := p.pos.flow.observe(fetched, p.pos.ticked, now)
	if p.state == "playing" {
		p.pos.at += played.Seconds()
		if p.on.length > 0 {
			p.pos.at = min(p.pos.at, p.on.length)
		}
	}
	p.pos.ticked = now
}

// flowClock limits the local estimate to sustained reads and a short buffering grace period.
type flowClock struct {
	until       time.Time // current evidence for checkpoints, sync and completion
	resumeUntil time.Time // a short display grace when playback is explicitly resumed
}

func (c flowClock) recent(now time.Time) bool { return !now.After(c.until) }

func (c flowClock) estimateUntil() time.Time {
	if c.resumeUntil.After(c.until) {
		return c.resumeUntil
	}
	return c.until
}

func (c flowClock) elapsed(from, now time.Time) time.Duration {
	if until := c.estimateUntil(); now.After(until) {
		now = until
	}
	return max(0, now.Sub(from))
}

func (c *flowClock) observe(fetched Fetch, from, now time.Time) time.Duration {
	until := fetched.Last.Add(flowGap)
	if fetched.Last.IsZero() || !until.After(c.until) {
		return c.elapsed(from, now)
	}
	var beforeGap time.Duration
	if fetched.First.After(c.estimateUntil()) {
		// Credit the tail of the old run and the new run separately.
		beforeGap = c.elapsed(from, now)
		if fetched.First.After(from) {
			from = fetched.First
		}
	}
	c.until = until
	return beforeGap + c.elapsed(from, now)
}
