package caster

import (
	"time"
)

// memberPosition is where the TV is. It's under the broadcast's lock, and starts over with a load and
// a seek.
//
// It isn't queuePosition, much as they look alike: it answers two questions. Clients are shown the
// second the TV last said (shown), and the other TVs are taken to where it is by now (where), counted
// on from when it was last seen at a place (seen, on). The queue has one TV and one answer.
type memberPosition struct {
	at    float64   // seconds
	ahead float64   // how much of at is only what status counted to, as it was paused: sure is without it (#645)
	on    float64   // how much further than sure it had played on to when beam paused it, for others to be taken to (#666)
	seen  time.Time // when it was at at

	goesOn  time.Time // after a seek it took as it played, or a resume: when it counts on from, through graceSeek (#645)
	taken   taken     // the seek it's from, if it's from one
	stand   time.Time // when an LG's PLAYING after the load was believed, its clock at 0:00 since (standsFor); from a resume, as if then
	midRun  time.Time // the look the clock last moved at, as an LG says it's loading mid-play, its clock standing: seen is it too (#664)
	held    bool      // a TV clock behind at isn't where it is: paused in such a stand, or it came back behind midRun's count
	heldMid bool      // held is from midRun's count, not a stand at 0:00: a resume holds on
	eased   time.Time // when it counts on from at easePace, so the TV catches up (#666)
	easesTo float64   // no further than here
	pausing pausing   // how it comes to the TV's second, paused (#666)

	flow flowClock // zero when position comes from the TV clock
}

// goesTo is for a place the TV said at now, or was taken to: nothing of it is status's own count. (What
// else it counts on from stays: see stopsCounting.)
func (c *memberPosition) goesTo(at float64, now time.Time) {
	c.at, c.ahead, c.on, c.seen, c.eased = at, 0, 0, now, time.Time{}
}

// stopsCounting is for a load, a seek and a pause: what status counted on from holds no more.
func (c *memberPosition) stopsCounting() {
	c.goesOn, c.stand, c.midRun, c.eased = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	c.held = false
}

// Only recent flow supports using a local estimate to guide other TVs, save a checkpoint,
// or infer completion. The lock is held.
func (m *member) positionTrusted(now time.Time) bool {
	return m.pos.flow.until.IsZero() || m.pos.flow.recent(now)
}

// sure is where the TV last said it was, or was taken to, without what status has counted on to
// since: what's kept to resume from, and whether the video is over, go by this. The lock is held.
func (m *member) sure() float64 { return m.pos.at - m.pos.ahead }

// where is its position at this moment, for others to be taken to: from sure, on by the time since,
// however long the TV doesn't say where it is, but for a pause; or where it holds, until the TV's
// clock comes on to it, as clients are told (#664). The lock is held.
func (m *member) where() float64 {
	if m.pos.held {
		return m.pos.at
	}
	return m.ranOn(m.sure() + m.pos.on)
}

// ranOn is where it is now if it was at `at` when seen. The lock is held.
func (m *member) ranOn(at float64) float64 {
	now := m.g.now()
	played := max(0, now.Sub(m.pos.seen))
	if !m.pos.flow.until.IsZero() {
		played = m.pos.flow.elapsed(m.pos.seen, now)
	}
	if !m.pos.stand.IsZero() { // up to standsFor from the stand's start, a resume's too
		played = min(played, max(0, standsFor-m.pos.seen.Sub(m.pos.stand)))
	}
	if !m.pos.midRun.IsZero() { // up to runOn from its last moving look (#664)
		played = min(played, runOn)
	}
	return m.advanced(at, played)
}

// shown is where clients are told it is: where the TV last said; or while an LG's clock stands at
// 0:00 after the load, as it plays, where it is since its PLAYING was believed (#636); or through
// graceSeek after a seek it took as it played or a resume, where it is since, up to seekRunsFor
// (#645). The lock is held.
func (m *member) shown() float64 {
	switch {
	case !m.pos.eased.IsZero():
		played := min(max(0, m.g.now().Sub(m.pos.eased)), easesFor(m.pos.at, m.pos.easesTo))
		return m.advanced(m.pos.at, time.Duration(float64(played)*easePace))
	case !m.pos.midRun.IsZero(): // it stays where it was until the count has come to it (#666)
		return max(m.pos.at, m.where())
	case !m.pos.stand.IsZero():
		return m.ranOn(m.pos.at)
	case !m.pos.goesOn.IsZero():
		return m.advanced(m.pos.at, min(max(0, m.g.now().Sub(m.pos.goesOn)), seekRunsFor))
	}
	return m.pos.at
}

// stopsEasing has the slow count stay where it came to: the TV hasn't said it's there. It's still
// ahead of the TV as before, for what that says next. The lock is held.
func (m *member) stopsEasing() {
	if !m.pos.eased.IsZero() && m.pos.goesOn.IsZero() {
		at := m.shown()
		m.pos.at, m.pos.ahead, m.pos.easesTo = at, m.pos.ahead+at-m.pos.at, at
	}
}

// ease is as the queue player's. The lock is held.
func (m *member) ease(sure, shown float64, now time.Time, runs bool) {
	m.pos.at, m.pos.ahead, m.pos.eased, m.pos.easesTo = shown, shown-sure, now, easesTo(sure, runs)
}

func (m *member) advanced(at float64, played time.Duration) float64 {
	if m.state == "playing" {
		at += played.Seconds()
	}
	if m.on.length > 0 {
		at = min(at, m.on.length)
	}
	return at
}

// where is the leader's position, or where it's being taken to. The lock is held.
func (g *broadcast) where(lead *member) float64 {
	if lead.order.jump || lead.order.jumping {
		return g.from
	}
	return lead.where()
}

func (m *member) moved(at float64) {
	m.do(func() {
		m.pos.goesTo(at, m.g.now())
		m.pos.stopsCounting()
		m.pos.pausing = pausing{open: true}
		m.heard.wentOn = time.Time{}
	})
}
