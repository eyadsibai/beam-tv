package caster

import (
	"errors"
	"math"
	"time"
)

// look follows the TV, as the queue's player follows its own.
func (m *member) look() {
	g := m.g
	l := m.tv.screen.look()
	if m.jumps() {
		return
	}
	if l.state == "?" {
		m.clock.sameSince = time.Time{}
		m.do(m.stopsEasing)
		if m.unknowns++; m.unknowns > looksLost || l.gone {
			m.fail(errors.New("Lost the TV"), "lost")
		}
		return
	}
	m.unknowns = 0
	settled, stopped := g.now().After(m.graceEnd), m.cast() && l.state == "STOPPED"
	if m.state == "starting" {
		why := m.refused()
		now := g.now()
		since := now.Sub(m.graceEnd.Add(-graceLoad)).Seconds()
		var at float64
		var known bool
		if l.state == "PLAYING" {
			at, known, _ = m.tv.screen.place()
		}
		plays := m.clock.news(l, at, known, m.lg(), now, since) || m.clock.movesOn(m.tv.screen, l)
		if g.server.Debug {
			m.clock.note(l, func(level, line string) { g.log(level, "broadcast: "+m.name+": "+line) })
		}
		fetched := m.fetched()
		now = g.now()
		switch {
		case !plays && loading(l.state) && fetched.flowing(now): // it plays, as the player's
			m.stuck = true
			m.do(func() {
				m.pending, m.owes = 0, true
				m.at, m.seen = m.offset+now.Sub(fetched.First).Seconds(), now
				m.flow.until = fetched.Last.Add(flowGap)
				m.state, m.message = "playing", ""
			})
			if g.server.Debug {
				g.log("INFO", "broadcast: "+m.name+": starting: the TV fetches the stream as it plays it, so it plays")
			}
		case plays:
			var from time.Time // when it said PLAYING, its clock standing at 0:00 since (#636)
			if m.pending > 0 {
				for try := 0; try < 3 && !m.tv.screen.seek(m.pending); try++ {
					pause(g.ctx, g.pace.look)
				}
				m.clock.from = m.pending - m.offset // as for a jump
				m.doubts()
				m.clock.sameSince = time.Time{}
			} else if l.state == "PLAYING" && known {
				m.clock.observe(at, g.now())
				if m.lg() {
					from = m.clock.stands()
				}
			}
			m.pending, m.owes = 0, true // and it may have been paused since
			if !from.IsZero() {
				m.do(func() { m.seen, m.stand = from, from }) // it plays from when it said so
			} else {
				m.moved(m.at)
			}
			m.set("playing", "")
		case why != nil:
			m.tv.screen.stop()
			m.fail(why, "refused")
		case stopped && l.why == "ERROR":
			m.fail(errors.New("The Cast device couldn't play the video"), "refused")
		case stopped && l.why == "FINISHED" && m.mode != "app" && settled:
			m.set("finished", "") // a short one, over between two looks
		case now.After(m.deadline):
			m.tv.screen.stop()
			if why = g.server.Refused(); why != nil {
				m.fail(why, "refused")
				return
			}
			if fetched.Bytes > 0 { // so it isn't the firewall
				m.fail(errors.New("The TV fetched the start of the video but didn't play it"), "didn't start")
				return
			}
			m.fail(errors.New("The TV didn't start playing. If it never fetched the video, run: rimokon firewall"), "didn't start")
		}
		return
	}
	if m.stuck { // use stream reads until the TV's clock starts moving
		fetched := m.fetched()
		m.do(func() {
			now := g.now()
			m.at = m.advanced(m.at, m.flow.observe(fetched, m.seen, now))
			m.seen = now
		})
	}
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		m.idles = 0
		var at, length float64
		var known bool
		early := !settled && !m.goesOn.IsZero() && l.state == "PLAYING" && m.state == "playing" && !m.stuck
		if early { // as for the queue's player (#666)
			if at, known, length = m.tv.screen.place(); known {
				now := g.now()
				var runs, waits bool
				m.do(func() { runs, waits = m.taken.says(m.offset+at, now) })
				if waits {
					m.do(func() {
						if shown := m.shown(); math.Floor(shown) > math.Floor(m.sure()) {
							m.ease(m.sure(), shown, now, true)
						}
					})
				}
				if runs {
					settled, m.graceEnd = true, time.Time{}
				}
			}
		}
		inLoad := !settled && m.loadGrace && l.state != "PAUSED_PLAYBACK"
		if inLoad { // as for the queue's player: once its clock is seen to run near the new video's start (#719)
			at, known, length = m.tv.screen.place()
			now := g.now()
			since := now.Sub(m.graceEnd.Add(-graceLoad)).Seconds()
			if !known {
				return
			}
			if at > max(0, m.at-m.offset)+since+1 || m.wentOn.IsZero() && !(m.clock.have && at > m.clock.from) {
				m.clock.observe(at, now)
				return
			}
		}
		if !settled && !inLoad {
			if m.pausing.early && l.state == "PAUSED_PLAYBACK" && m.state == "paused" {
				if at, known, _ := m.tv.screen.place(); known {
					m.do(func() {
						if shown, goes := m.pausing.at(m.at, m.offset+at, false); goes {
							m.at, m.ahead, m.on = shown, shown-(m.offset+at), 0
						}
					})
				}
			}
			return
		}
		if !early && !inLoad {
			at, known, length = m.tv.screen.place()
		}
		if known && m.stuck && at-m.clock.from >= 2 {
			m.stuck = false // its clock runs after all
		}
		now := g.now()
		var estimate time.Duration
		var fetched Fetch
		var stalled bool
		// while its clock stands at 0:00 after the load (or it doesn't say where it is), as it
		// plays, it counts on from its PLAYING; once that moves, or it says otherwise, or that's
		// past, it goes by the TV's again
		standing := !m.stand.IsZero() && l.state == "PLAYING" && (!known || at < 1) && !m.stuck && now.Sub(m.stand) <= standsFor
		advanced, back := false, known && m.clock.have && at < m.clock.from
		if known && !m.stuck {
			advanced = m.clock.observe(at, now)
			if settled && l.state == "PLAYING" && m.state == "playing" && m.mode == "stream" && !standing { // (a stand counts on by itself)
				fetched = m.fetched()
				estimate, stalled = m.clock.stalled(now, fetched)
			}
		}
		if l.state != "PLAYING" || m.state != "playing" || !known {
			m.clock.sameSince = time.Time{}
		}
		if stalled {
			m.stuck = true
		}
		m.do(func() {
			shown, paused, eased := m.shown(), m.state == "paused", !m.eased.IsZero()
			if !m.eased.IsZero() && (known || l.state != "PLAYING") {
				m.at, m.ahead, m.eased = shown, m.ahead+shown-m.at, time.Time{}
			} else if !known {
				m.stopsEasing()
			}
			if !standing && !m.stand.IsZero() {
				if l.state == "PAUSED_PLAYBACK" && m.state == "playing" { // from its own remote: where it was said to be (#645)
					at := m.shown()
					m.at, m.ahead, m.seen, m.held, m.heldMid = at, m.ahead+at-m.at, now, true, false
				}
				m.stand = time.Time{}
			}
			if m.held && known && (m.offset+at >= m.at-1 || m.heldMid && !holds(m.at, m.offset+at)) {
				m.held = false // the TV's clock has come on to where it was said to be, or was taken elsewhere
			}
			if advanced {
				m.wentOn = now
			} else if back {
				m.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
			}
			// An LG that says it's loading mid-play, its clock standing where it last moved, plays
			// on: it counts on from the look it moved at, up to runOn, as the queue's player does
			// (#664), and through a look that doesn't say where it is. Once its clock moves, it goes
			// by it, unless that's a little behind (holds): then it stays there until the TV's clock
			// comes on to it. Paused, it stays there too.
			mid := m.lg() && m.state == "playing" && loading(l.state) && known && !m.stuck && !m.held &&
				m.stand.IsZero() && m.flow.until.IsZero() && m.offset+at == m.sure() &&
				(!m.midRun.IsZero() || !m.wentOn.IsZero() && now.Sub(m.wentOn) <= runOn) // (one that stood longer had stopped)
			if mid {
				if m.midRun.IsZero() {
					m.midRun, m.seen = m.wentOn, m.wentOn
					m.at = max(shown, m.offset+at) // (a hold may have ended in this look, or a wait)
					m.ahead, m.on = m.at-(m.offset+at), 0
				}
			} else if !m.midRun.IsZero() && (known || l.state == "PAUSED_PLAYBACK") {
				counted := shown
				m.midRun = time.Time{}
				if !known || holds(counted, m.offset+at) {
					m.at, m.ahead, m.seen, m.held, m.heldMid = counted, m.ahead+counted-m.at, now, true, true
				}
			}
			if l.state == "PLAYING" { // or from its own remote
				if m.state != "playing" {
					m.held, m.wentOn = false, time.Time{} // what its clock says goes, as for the queue's player
				}
				m.state = "playing"
			} else if l.state == "PAUSED_PLAYBACK" {
				if m.state == "playing" {
					m.pausing = pausing{}
				}
				m.state = "paused"
			}
			if stalled {
				m.at, m.ahead, m.on, m.seen, m.held, m.goesOn = m.offset+at+estimate.Seconds(), 0, 0, now, false, time.Time{}
				if m.length > 0 {
					m.at = min(m.at, m.length)
				}
				m.flow = flowClock{until: fetched.Last.Add(flowGap)}
			} else if known && !m.stuck && !standing && !m.held && !mid { // (paused in a stand, a TV clock still at 0:00 isn't where it is)
				tv := m.offset + at
				m.at, m.ahead, m.on, m.seen, m.goesOn = tv, 0, 0, now, time.Time{} // what it says goes again (#645)
				if eased && !advanced && shown < tv+3 && m.state == "playing" {
					shown = min(shown, tv+1.99) // its clock stopped: back to the second after it
				}
				// to the second it says, as for the queue's player (#666)
				switch {
				case m.state == "paused" && paused:
					m.at, _ = m.pausing.at(shown, tv, true)
					m.ahead = m.at - tv
				case m.state == "paused": // just now, on its own remote
					m.pausing = pausing{said: true, tv: tv}
					if shown > tv && stays(shown, tv) {
						m.at, m.ahead = shown, shown-tv
					}
				case m.state == "playing" && !m.cast() && shown < tv+2 && (shown >= tv+1 || eased && shown > tv+0.5):
					m.ease(tv, shown, now, advanced) // until the TV is there
				}
				m.flow = flowClock{}
			} else if known && m.held && m.ahead > 0 { // status stands there still; the TV has said where it is
				m.ahead = m.at - (m.offset + at)
			}
			if settled && length > 0 && m.mode != "stream" {
				m.length = length
			}
		})
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		if !m.stand.IsZero() || !m.goesOn.IsZero() || !m.eased.IsZero() {
			m.do(func() { m.stand, m.goesOn, m.eased = time.Time{}, time.Time{}, time.Time{} }) // it goes by the TV's clock again (#636, #645)
		}
		if !settled {
			return
		}
		if m.idles++; m.idles >= looksIdle {
			m.over(l)
		}
	}
}

// fetched is what the TV has fetched of its conversion, as for the queue's player.
func (m *member) fetched() Fetch {
	if m.mode != "stream" {
		return Fetch{}
	}
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	m.g.mu.Unlock()
	if m.own != nil {
		sent = m.own
	}
	if sent != nil {
		return sent.Fetched(m.ips...)
	}
	return Fetch{}
}

// refused is why ffmpeg gave up on the link, as for the queue's player.
func (m *member) refused() *Error {
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	m.g.mu.Unlock()
	if m.own != nil {
		sent = m.own
	}
	if m.mode == "stream" && sent != nil && sent.Failed(m.ips...) {
		return m.g.server.Refused()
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
	nearEnd := m.length > 0 && m.sure() >= m.length-30 && m.positionTrusted(m.g.now())
	m.g.mu.Unlock()
	all := m.own != nil && m.own.Done()
	if m.mode == "stream" && m.own == nil {
		brokeOff := false
		if brokeOff, all = sent.Shared.end(m.ips); brokeOff && (!nearEnd || m.stuck) {
			m.fail(errors.New("The conversion stopped partway through"), "conversion failed")
			return
		}
	}
	seen := nearEnd || all
	if m.cast() { // a Cast device says, but for its YouTube app, which may not
		seen = l.why == "FINISHED" || l.why == "" && m.mode == "app" && nearEnd && !l.taken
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
