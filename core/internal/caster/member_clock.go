package caster

import (
	"time"
)

// Only recent flow supports using a local estimate to guide other TVs, save a checkpoint,
// or infer completion. The lock is held.
func (m *member) positionTrusted(now time.Time) bool {
	return m.flow.until.IsZero() || m.flow.recent(now)
}

// sure is where the TV last said it was, or was taken to, without what status has counted on to
// since: what's kept to resume from, and whether the video is over, go by this. The lock is held.
func (m *member) sure() float64 { return m.at - m.ahead }

// where is its position at this moment, for others to be taken to: from sure, on by the time since,
// however long the TV doesn't say where it is, but for a pause; or where it holds, until the TV's
// clock comes on to it, as clients are told (#664). The lock is held.
func (m *member) where() float64 {
	if m.held {
		return m.at
	}
	return m.ranOn(m.sure() + m.on)
}

// ranOn is where it is now if it was at `at` when seen. The lock is held.
func (m *member) ranOn(at float64) float64 {
	now := m.g.now()
	played := max(0, now.Sub(m.seen))
	if !m.flow.until.IsZero() {
		played = m.flow.elapsed(m.seen, now)
	}
	if !m.stand.IsZero() { // up to standsFor from the stand's start, a resume's too
		played = min(played, max(0, standsFor-m.seen.Sub(m.stand)))
	}
	if !m.midRun.IsZero() { // up to runOn from its last moving look (#664)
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
	case !m.eased.IsZero():
		played := min(max(0, m.g.now().Sub(m.eased)), easesFor(m.at, m.easesTo))
		return m.advanced(m.at, time.Duration(float64(played)*easePace))
	case !m.midRun.IsZero(): // it stays where it was until the count has come to it (#666)
		return max(m.at, m.where())
	case !m.stand.IsZero():
		return m.ranOn(m.at)
	case !m.goesOn.IsZero():
		return m.advanced(m.at, min(max(0, m.g.now().Sub(m.goesOn)), seekRunsFor))
	}
	return m.at
}

// stopsEasing has the slow count stay where it came to: the TV hasn't said it's there. It's still
// ahead of the TV as before, for what that says next. The lock is held.
func (m *member) stopsEasing() {
	if !m.eased.IsZero() && m.goesOn.IsZero() {
		at := m.shown()
		m.at, m.ahead, m.easesTo = at, m.ahead+at-m.at, at
	}
}

// ease is as the queue player's. The lock is held.
func (m *member) ease(sure, shown float64, now time.Time, runs bool) {
	m.at, m.ahead, m.eased, m.easesTo = shown, shown-sure, now, easesTo(sure, runs)
}

func (m *member) advanced(at float64, played time.Duration) float64 {
	if m.state == "playing" {
		at += played.Seconds()
	}
	if m.length > 0 {
		at = min(at, m.length)
	}
	return at
}

// where is the leader's position, or where it's being taken to. The lock is held.
func (g *broadcast) where(lead *member) float64 {
	if lead.jump || lead.jumping {
		return g.from
	}
	return lead.where()
}

func (m *member) moved(at float64) {
	m.do(func() {
		m.at, m.ahead, m.on, m.seen, m.stand, m.held = at, 0, 0, m.g.now(), time.Time{}, false
		m.midRun, m.wentOn, m.goesOn, m.eased = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		m.pausing = pausing{open: true}
	})
}
