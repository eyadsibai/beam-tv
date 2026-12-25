package caster

import (
	"errors"
	"math"
	"time"
)

// look follows the TV by the same steps as the queue's player (Poll). Where the two look alike but
// differ:
//   - In a load's grace, a clock near the video's start (nearStart) is believed if it moved in an
//     earlier look, too; and a look that doesn't say where the TV is only stops the count.
//   - A TV that landed before where a seek onward was from isn't taken further on.
//   - A look changes the place and what it counts on from in one go under the lock (goes), so that
//     nobody sees it halfway. The TV is only ever asked without the lock.
func (m *member) look() {
	if m.g.item.Kind == computerSound {
		if why := m.refused(); why != nil { // a TV may say that it plays nothing at all
			m.tv.screen.stopOurs()
			m.fail(why, "no sound")
			return
		}
	}
	l := m.tv.screen.look()
	if m.jumps() {
		return
	}
	if l.state == "?" {
		m.unanswered(l)
		return
	}
	m.heard.unknowns = 0
	settled := m.g.now().After(m.heard.graceEnd)
	if m.state == "starting" {
		m.lookStart(l, settled)
		return
	}
	if m.heard.stuck { // use stream reads until the TV's clock starts moving
		fetched := m.fetched()
		m.do(func() {
			now := m.g.now()
			m.pos.at = m.advanced(m.pos.at, m.pos.flow.observe(fetched, m.pos.seen, now))
			m.pos.seen = now
		})
	}
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		m.heard.idles = 0
		if r, settled, goes := m.asks(l, settled); goes {
			m.heeds(r, settled)
		}
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		m.do(m.stops)
		if !m.pos.stand.IsZero() || !m.pos.goesOn.IsZero() || !m.pos.eased.IsZero() {
			m.do(func() { m.pos.stand, m.pos.goesOn, m.pos.eased = time.Time{}, time.Time{}, time.Time{} }) // it goes by the TV's clock again (#636, #645)
		}
		if !settled {
			return
		}
		if m.heard.idles++; m.heard.idles >= looksIdle {
			m.over(l)
		}
	}
}

// unanswered is for a look that got no answer.
func (m *member) unanswered(l looked) {
	m.heard.clock.sameSince = time.Time{}
	m.do(m.stops)
	switch m.heard.unknowns++; {
	case m.heard.unknowns > looksLost || l.gone:
		m.fail(errors.New("Lost the TV"), "lost")
	case m.state == "starting" && m.heard.silent(m.g.now()):
		m.unplayed(true)
	}
}

// unplayed is for a video that hasn't started in time, as the player's.
func (m *member) unplayed(silent bool) {
	var why error
	what := "refused"
	if no := m.g.server.Refused(); no != nil {
		why = no
	} else {
		why, what = unplayed(m.tv.screen.played(), m.on.mode != "app", m.reached(), silent), "didn't start"
	}
	m.tv.screen.stopOurs() // after that, as it may have the TV answer a Play it held
	m.fail(why, what)
}

// lookStart is for a TV that hasn't been seen to play yet, as the player's pollStart.
func (m *member) lookStart(l looked, settled bool) {
	g := m.g
	stopped, why := m.cast() && l.state == "STOPPED", m.refused()
	now := g.now()
	var at float64
	var known bool
	since := m.heard.sinceLoad(now)
	if l.state == "PLAYING" {
		at, known, _ = m.tv.screen.place()
	}
	plays := m.heard.clock.news(l, at, known, m.lg(), now, since) || m.heard.clock.movesOn(m.tv.screen, l)
	if g.server.Debug {
		m.heard.clock.note(l, func(level, line string) { g.log(level, "broadcast: "+m.name+": "+line) })
	}
	fetched := m.fetched()
	now = g.now()
	switch {
	case !plays && loading(l.state) && fetched.flowing(now): // it plays, as the player's
		confirmRecent(g.history, m.tv)
		m.heard.stuck = true
		m.do(func() {
			m.asked.pending, m.asked.owes = 0, true
			m.pos.at, m.pos.seen = m.on.offset+now.Sub(fetched.First).Seconds(), now
			m.pos.flow.until = fetched.Last.Add(flowGap)
			m.state, m.message = "playing", g.notice
		})
		if g.server.Debug {
			g.log("INFO", "broadcast: "+m.name+": starting: the TV fetches the stream as it plays it, so it plays")
		}
	case plays:
		confirmRecent(g.history, m.tv)
		m.firstPlays(l, at, known)
	case why != nil:
		m.tv.screen.stopOurs()
		m.fail(why, "refused")
	case stopped && l.why == "ERROR":
		m.fail(errors.New("The Cast device couldn't play the video"), "refused")
	case stopped && l.why == "FINISHED" && m.on.mode != "app" && settled:
		m.set("finished", "") // a short one, over between two looks
	case now.After(m.heard.deadline):
		m.unplayed(false)
	}
}

// firstPlays is for a TV that's first seen to play the video: it's taken to where it's to be, if that's
// further in.
func (m *member) firstPlays(l looked, at float64, known bool) {
	g := m.g
	var from time.Time // when it said PLAYING, its clock standing at 0:00 since (#636)
	said, waits, jumps := "", m.asked.pending > 0, false
	if waits && m.takesHeldJump() {
		jumps = true
		m.jumped(m.asked.pending)
		m.do(func() { // its old place is its start, not the place it was to be
			m.pos.taken = taken{}.takes(m.asked.pending, m.on.offset, m.on.offset, g.now())
		})
	} else {
		if waits { // it plays on from its start, and is believed (#782)
			to := clock(m.asked.pending)
			g.log("WARN", "broadcast: "+m.name+noJump+" to "+to+": it plays from the start")
			said = heldJump + to
			at, known, _ = m.tv.screen.place() // the tries took a while
		}
		if l.state == "PLAYING" && known {
			m.heard.clock.observe(at, g.now())
			if m.lg() {
				from = m.heard.clock.stands()
			}
		}
		if waits {
			m.do(func() {
				m.on.keeps, m.pos.at = float64(g.began), m.on.offset
				if known && from.IsZero() {
					m.pos.at += at
				}
			})
		}
	}
	if said == "" {
		g.mu.Lock()
		said = g.notice
		g.mu.Unlock()
	}
	m.asked.pending, m.asked.owes = 0, true // and it may have been paused since
	if !from.IsZero() {
		m.do(func() { m.pos.seen, m.pos.stand = from, from }) // it plays from when it said so
	} else if !jumps {
		m.moved(m.pos.at)
	}
	m.set("playing", said)
}

// takesHeldJump is as the queue's player's.
func (m *member) takesHeldJump() bool {
	for range 3 {
		if m.tv.screen.seek(m.asked.pending) {
			return true
		}
		pause(m.g.ctx, m.g.pace.look)
	}
	return false
}

// asks has the TV say where it is, and is whether what it says belongs to what it was last told
// (goes), as the player's heeds has it; and whether its grace is over by now.
func (m *member) asks(l looked, settled bool) (r reply, over, goes bool) {
	r.looked = l
	early := !settled && !m.pos.goesOn.IsZero() && l.state == "PLAYING" && m.state == "playing" && !m.heard.stuck
	if early {
		if r.at, r.known, r.length = m.tv.screen.place(); r.known && m.arrived(r.at) {
			settled, m.heard.graceEnd = true, time.Time{}
		}
	}
	switch {
	case !settled && m.heard.loadGrace && l.state != "PAUSED_PLAYBACK": // once its clock is seen to run near the new video's start (#719)
		r.at, r.known, r.length = m.tv.screen.place()
		now := m.g.now()
		if !r.known {
			m.do(m.stops)
			return r, false, false
		}
		moved := !m.heard.wentOn.IsZero() || m.heard.clock.have && r.at > m.heard.clock.from
		if !moved || !m.heard.nearStart(r.at, m.pos.at-m.on.offset, now) {
			m.heard.clock.observe(r.at, now)
			m.do(m.stops)
			return r, false, false
		}
	case !settled:
		if l.state == "PAUSED_PLAYBACK" && m.state == "playing" { // from its own remote, in a load's grace
			m.do(m.stops)
		}
		if m.pos.pausing.early && l.state == "PAUSED_PLAYBACK" && m.state == "paused" {
			if at, known, _ := m.tv.screen.place(); known {
				m.do(func() {
					if shown, goes := m.pos.pausing.at(m.pos.at, m.on.offset+at, false); goes {
						m.pos.at, m.pos.ahead, m.pos.on = shown, shown-(m.on.offset+at), 0
					}
				})
			}
		}
		return r, false, false
	case !early:
		r.at, r.known, r.length = m.tv.screen.place()
	}
	return r, settled, true
}

// arrived is whether a TV that plays in the grace of a seek or a resume runs from the new place
// already, as for the queue's player (#666).
func (m *member) arrived(at float64) (runs bool) {
	now := m.g.now()
	var waits bool
	m.do(func() { runs, waits = m.pos.taken.says(m.on.offset+at, now) })
	if waits {
		m.do(func() {
			if shown := m.shown(); math.Floor(shown) > math.Floor(m.sure()) {
				m.ease(m.sure(), shown, now, true)
			}
		})
	}
	return runs
}

// memberLook is a look that's gone by, with what the TV's clock was seen to do.
type memberLook struct {
	reply
	settled  bool
	standing bool // at 0:00 after the load (or it doesn't say where it is), as it plays
	advanced bool
	back     bool // it was taken back

	stalled  bool // it has stood still for long as the TV plays on: where it is goes by the stream
	estimate time.Duration
	fetched  Fetch
}

// heeds goes by what the TV says of its place.
func (m *member) heeds(r reply, settled bool) {
	m.heard.runsAfterAll(r)
	r.now = m.g.now()
	k := memberLook{reply: r, settled: settled}
	// while its clock stands at 0:00 after the load, it counts on from its PLAYING; once that moves,
	// or it says otherwise, or that's past, it goes by the TV's again
	k.standing = !m.pos.stand.IsZero() && r.state == "PLAYING" && (!r.known || r.at < 1) && !m.heard.stuck && r.now.Sub(m.pos.stand) <= standsFor
	k.back = r.known && m.heard.clock.have && r.at < m.heard.clock.from
	if r.known && !m.heard.stuck {
		k.advanced = m.heard.clock.observe(r.at, r.now)
		if settled && r.state == "PLAYING" && m.state == "playing" && m.on.mode == "stream" && !k.standing { // (a stand counts on by itself)
			k.fetched = m.fetched()
			k.estimate, k.stalled = m.heard.clock.stalled(r.now, k.fetched)
		}
	}
	if r.state != "PLAYING" || m.state != "playing" || !r.known {
		m.heard.clock.sameSince = time.Time{}
	}
	if k.stalled {
		m.heard.stuck = true
	}
	m.do(func() { m.goes(k) })
}

// goes moves its place, its state and what it counts on from, by a look. The lock is held.
func (m *member) goes(k memberLook) {
	shown, paused, eased := m.shownAt(k.now), m.state == "paused", !m.pos.eased.IsZero()
	m.endsCounts(k, shown)
	if k.advanced {
		m.heard.wentOn = k.now
	} else if k.back {
		m.heard.wentOn = time.Time{} // it isn't seen to run on from there yet
	}
	mid := m.midStands(k, shown)
	m.turns(k.state)
	switch tv := m.on.offset + k.at; {
	case k.stalled:
		m.pos.at, m.pos.ahead, m.pos.on, m.pos.seen, m.pos.held, m.pos.goesOn = tv+k.estimate.Seconds(), 0, 0, k.now, false, time.Time{}
		if m.on.length > 0 {
			m.pos.at = min(m.pos.at, m.on.length)
		}
		m.pos.flow, m.pos.eased, m.pos.runsFrom = flowClock{until: k.fetched.Last.Add(flowGap)}, time.Time{}, time.Time{}
	case k.known && !m.heard.stuck && !k.standing && !m.pos.held && !mid: // (paused in a stand, a TV clock still at 0:00 isn't where it is)
		m.follows(k, shown, paused, eased)
	case k.known && m.pos.held && m.pos.ahead > 0: // status stands there still; the TV has said where it is
		m.pos.ahead = m.pos.at - tv
	}
	if k.settled && k.length > 0 && m.on.mode != "stream" {
		m.on.length = k.length
	}
}

// endsCounts ends what it counted on by, or held at, until this look, as far as the look ends it;
// shown is where that had come to. The lock is held.
func (m *member) endsCounts(k memberLook, shown float64) {
	if !m.pos.eased.IsZero() && (k.known || k.state != "PLAYING") {
		m.pos.at, m.pos.ahead, m.pos.eased = shown, m.pos.ahead+shown-m.pos.at, time.Time{}
	} else if !k.known {
		m.stops()
	}
	if !k.standing && !m.pos.stand.IsZero() {
		if k.state == "PAUSED_PLAYBACK" && m.state == "playing" { // from its own remote: where it was said to be (#645)
			at := m.shown()
			m.pos.at, m.pos.ahead, m.pos.seen, m.pos.held, m.pos.heldMid = at, m.pos.ahead+at-m.pos.at, k.now, true, false
		}
		m.pos.stand = time.Time{}
	}
	if m.pos.held && k.known && holdEnds(m.pos.at, m.on.offset+k.at, m.pos.heldMid) {
		m.pos.held = false
	}
}

// midStands is whether an LG plays on as it says it's loading mid-play, its clock standing where it
// last moved: it counts on from the look it moved at, up to runOn, as the queue's player does (#664),
// and through a look that doesn't say where it is. Once its clock moves, it goes by it, unless that's
// a little behind (holds): then it stays there until the TV's clock comes on to it. Paused, it stays
// there too. The lock is held.
func (m *member) midStands(k memberLook, shown float64) bool {
	tv := m.on.offset + k.at
	mid := m.lg() && m.state == "playing" && loading(k.state) && k.known && !m.heard.stuck && !m.pos.held &&
		m.pos.stand.IsZero() && m.pos.flow.until.IsZero() && tv == m.sure() &&
		(!m.pos.midRun.IsZero() || !m.heard.wentOn.IsZero() && k.now.Sub(m.heard.wentOn) <= runOn) // (one that stood longer had stopped)
	if mid {
		if m.pos.midRun.IsZero() {
			m.pos.midRun, m.pos.seen = m.heard.wentOn, m.heard.wentOn
			m.pos.at = max(shown, tv) // (a hold may have ended in this look, or a wait)
			m.pos.ahead, m.pos.on, m.pos.runsFrom = m.pos.at-tv, 0, time.Time{}
		}
	} else if !m.pos.midRun.IsZero() && (k.known || k.state == "PAUSED_PLAYBACK") {
		m.pos.midRun = time.Time{}
		if !k.known || holds(shown, tv) {
			m.pos.at, m.pos.ahead, m.pos.seen, m.pos.held, m.pos.heldMid = shown, m.pos.ahead+shown-m.pos.at, k.now, true, true
		}
	}
	return mid
}

// turns has its state be what the TV says, from its own remote too. The lock is held.
func (m *member) turns(state string) {
	if state == "PLAYING" {
		if m.state != "playing" {
			m.pos.held, m.heard.wentOn = false, time.Time{} // what its clock says goes, as for the queue's player
		}
		m.state = "playing"
	} else if state == "PAUSED_PLAYBACK" {
		if m.state == "playing" {
			m.pos.pausing = pausing{}
		}
		m.state = "paused"
	}
}

// follows has it be where the TV says, to the second, as the queue's player (#666); shown is where it
// had come to, paused or eased until this look. The lock is held.
func (m *member) follows(k memberLook, shown float64, paused, eased bool) {
	tv, runs := m.on.offset+k.at, !m.pos.runsFrom.IsZero()
	m.pos.at, m.pos.ahead, m.pos.on, m.pos.seen, m.pos.goesOn, m.pos.runsFrom = tv, 0, 0, k.now, time.Time{}, time.Time{} // what it says goes again (#645)
	if eased && !k.advanced && shown < tv+3 && m.state == "playing" {
		shown = min(shown, tv+1.99) // its clock stopped: back to the second after it
	}
	switch {
	case m.state == "paused" && paused:
		m.pos.at, _ = m.pos.pausing.at(shown, tv, true)
		m.pos.ahead = m.pos.at - tv
	case m.state == "paused": // just now, on its own remote
		m.pos.pausing = pausing{said: true, tv: tv}
		if shown > tv && stays(shown, tv) {
			m.pos.at, m.pos.ahead = shown, shown-tv
		}
	case m.state == "playing" && !m.cast() && shown >= tv+1 && shown < tv+2:
		m.ease(tv, shown, k.now, k.advanced) // until the TV is there
	case m.state == "playing" && !m.cast() && shown > tv && shown < tv+1: // it goes on from there: the TV was at tv that long before
		m.pos.runsFrom = k.now.Add(-time.Duration((shown - tv) * float64(time.Second)))
	case m.state == "playing" && (k.advanced || runs && shown == tv): // (a second look at the same moment ends nothing)
		m.pos.runsFrom = k.now
	}
	m.pos.flow = flowClock{}
}

// sent is what it can fetch: one for all TVs that play this format, or its own.
func (m *member) sent() *Sent {
	if m.own != nil {
		return m.own
	}
	m.g.mu.Lock()
	defer m.g.mu.Unlock()
	return m.g.formats[m.cast()].sent
}

// fetched is what the TV has fetched of its conversion, as for the queue's player.
func (m *member) fetched() Fetch {
	if m.on.mode != "stream" {
		return Fetch{}
	}
	if sent := m.sent(); sent != nil {
		return sent.Fetched(m.device.ips...)
	}
	return Fetch{}
}

// reached is whether the TV has got anything of the video, a file too.
func (m *member) reached() bool {
	sent := m.sent()
	return sent != nil && sent.Reached(m.device.ips...)
}

// refused is why ffmpeg gave up on the link, as for the queue's player.
func (m *member) refused() *Error {
	if m.on.mode != "stream" {
		return nil
	}
	if sent := m.sent(); sent != nil && sent.Failed(m.device.ips...) {
		return gaveUp(m.g.item.Kind, sent.Reached(m.device.ips...), m.g.server)
	}
	return nil
}

// over is for a TV that has stopped: at the end of the video, or because somebody stopped it or
// another app took over.
func (m *member) over(l looked) {
	if why := m.refused(); why != nil {
		m.fail(why, "refused")
		return
	}
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	nearEnd := m.on.length > 0 && m.sure() >= m.on.length-30 && m.positionTrusted(m.g.now())
	m.g.mu.Unlock()
	all := m.own != nil && m.own.Done()
	if m.on.mode == "stream" && m.own == nil {
		brokeOff := false
		if brokeOff, all = sent.Shared.end(m.device.ips); brokeOff && m.g.item.Kind == computerSound {
			all = true
		} else if brokeOff && (!nearEnd || m.heard.stuck) {
			m.fail(errors.New("The conversion stopped partway through"), "conversion failed")
			return
		}
	}
	seen := nearEnd || all
	if m.cast() { // a Cast device says, but for its YouTube app, which may not
		seen = l.why == "FINISHED" || l.why == "" && m.on.mode == "app" && nearEnd && !l.taken
	}
	switch {
	case seen:
		m.set("finished", "")
	case m.cast() && l.why == "ERROR":
		m.fail(errors.New("The Cast device stopped playing the video"), "stopped playing it")
	default:
		m.set("stopped", "Stopped on the TV")
	}
}
