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
		m.heard.clock.sameSince = time.Time{}
		m.do(m.stopsEasing)
		if m.heard.unknowns++; m.heard.unknowns > looksLost || l.gone {
			m.fail(errors.New("Lost the TV"), "lost")
		}
		return
	}
	m.heard.unknowns = 0
	settled, stopped := g.now().After(m.heard.graceEnd), m.cast() && l.state == "STOPPED"
	if m.state == "starting" {
		why := m.refused()
		now := g.now()
		since := now.Sub(m.heard.graceEnd.Add(-graceLoad)).Seconds()
		var at float64
		var known bool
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
			m.heard.stuck = true
			m.do(func() {
				m.asked.pending, m.asked.owes = 0, true
				m.pos.at, m.pos.seen = m.on.offset+now.Sub(fetched.First).Seconds(), now
				m.pos.flow.until = fetched.Last.Add(flowGap)
				m.state, m.message = "playing", ""
			})
			if g.server.Debug {
				g.log("INFO", "broadcast: "+m.name+": starting: the TV fetches the stream as it plays it, so it plays")
			}
		case plays:
			var from time.Time // when it said PLAYING, its clock standing at 0:00 since (#636)
			if m.asked.pending > 0 {
				for try := 0; try < 3 && !m.tv.screen.seek(m.asked.pending); try++ {
					pause(g.ctx, g.pace.look)
				}
				m.heard.clock.from = m.asked.pending - m.on.offset // as for a jump
				m.doubts()
			} else if l.state == "PLAYING" && known {
				m.heard.clock.observe(at, g.now())
				if m.lg() {
					from = m.heard.clock.stands()
				}
			}
			m.asked.pending, m.asked.owes = 0, true // and it may have been paused since
			if !from.IsZero() {
				m.do(func() { m.pos.seen, m.pos.stand = from, from }) // it plays from when it said so
			} else {
				m.moved(m.pos.at)
			}
			m.set("playing", "")
		case why != nil:
			m.tv.screen.stop()
			m.fail(why, "refused")
		case stopped && l.why == "ERROR":
			m.fail(errors.New("The Cast device couldn't play the video"), "refused")
		case stopped && l.why == "FINISHED" && m.on.mode != "app" && settled:
			m.set("finished", "") // a short one, over between two looks
		case now.After(m.heard.deadline):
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
	if m.heard.stuck { // use stream reads until the TV's clock starts moving
		fetched := m.fetched()
		m.do(func() {
			now := g.now()
			m.pos.at = m.advanced(m.pos.at, m.pos.flow.observe(fetched, m.pos.seen, now))
			m.pos.seen = now
		})
	}
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		m.heard.idles = 0
		var at, length float64
		var known bool
		early := !settled && !m.pos.goesOn.IsZero() && l.state == "PLAYING" && m.state == "playing" && !m.heard.stuck
		if early { // as for the queue's player (#666)
			if at, known, length = m.tv.screen.place(); known {
				now := g.now()
				var runs, waits bool
				m.do(func() { runs, waits = m.pos.taken.says(m.on.offset+at, now) })
				if waits {
					m.do(func() {
						if shown := m.shown(); math.Floor(shown) > math.Floor(m.sure()) {
							m.ease(m.sure(), shown, now, true)
						}
					})
				}
				if runs {
					settled, m.heard.graceEnd = true, time.Time{}
				}
			}
		}
		inLoad := !settled && m.heard.loadGrace && l.state != "PAUSED_PLAYBACK"
		if inLoad { // as for the queue's player: once its clock is seen to run near the new video's start (#719)
			at, known, length = m.tv.screen.place()
			now := g.now()
			since := now.Sub(m.heard.graceEnd.Add(-graceLoad)).Seconds()
			if !known {
				return
			}
			if at > max(0, m.pos.at-m.on.offset)+since+1 || m.heard.wentOn.IsZero() && !(m.heard.clock.have && at > m.heard.clock.from) {
				m.heard.clock.observe(at, now)
				return
			}
		}
		if !settled && !inLoad {
			if m.pos.pausing.early && l.state == "PAUSED_PLAYBACK" && m.state == "paused" {
				if at, known, _ := m.tv.screen.place(); known {
					m.do(func() {
						if shown, goes := m.pos.pausing.at(m.pos.at, m.on.offset+at, false); goes {
							m.pos.at, m.pos.ahead, m.pos.on = shown, shown-(m.on.offset+at), 0
						}
					})
				}
			}
			return
		}
		if !early && !inLoad {
			at, known, length = m.tv.screen.place()
		}
		if known && m.heard.stuck && at-m.heard.clock.from >= 2 {
			m.heard.stuck = false // its clock runs after all
		}
		now := g.now()
		var estimate time.Duration
		var fetched Fetch
		var stalled bool
		// while its clock stands at 0:00 after the load (or it doesn't say where it is), as it
		// plays, it counts on from its PLAYING; once that moves, or it says otherwise, or that's
		// past, it goes by the TV's again
		standing := !m.pos.stand.IsZero() && l.state == "PLAYING" && (!known || at < 1) && !m.heard.stuck && now.Sub(m.pos.stand) <= standsFor
		advanced, back := false, known && m.heard.clock.have && at < m.heard.clock.from
		if known && !m.heard.stuck {
			advanced = m.heard.clock.observe(at, now)
			if settled && l.state == "PLAYING" && m.state == "playing" && m.on.mode == "stream" && !standing { // (a stand counts on by itself)
				fetched = m.fetched()
				estimate, stalled = m.heard.clock.stalled(now, fetched)
			}
		}
		if l.state != "PLAYING" || m.state != "playing" || !known {
			m.heard.clock.sameSince = time.Time{}
		}
		if stalled {
			m.heard.stuck = true
		}
		m.do(func() {
			shown, paused, eased := m.shown(), m.state == "paused", !m.pos.eased.IsZero()
			if !m.pos.eased.IsZero() && (known || l.state != "PLAYING") {
				m.pos.at, m.pos.ahead, m.pos.eased = shown, m.pos.ahead+shown-m.pos.at, time.Time{}
			} else if !known {
				m.stopsEasing()
			}
			if !standing && !m.pos.stand.IsZero() {
				if l.state == "PAUSED_PLAYBACK" && m.state == "playing" { // from its own remote: where it was said to be (#645)
					at := m.shown()
					m.pos.at, m.pos.ahead, m.pos.seen, m.pos.held, m.pos.heldMid = at, m.pos.ahead+at-m.pos.at, now, true, false
				}
				m.pos.stand = time.Time{}
			}
			if m.pos.held && known && (m.on.offset+at >= m.pos.at-1 || m.pos.heldMid && !holds(m.pos.at, m.on.offset+at)) {
				m.pos.held = false // the TV's clock has come on to where it was said to be, or was taken elsewhere
			}
			if advanced {
				m.heard.wentOn = now
			} else if back {
				m.heard.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
			}
			// An LG that says it's loading mid-play, its clock standing where it last moved, plays
			// on: it counts on from the look it moved at, up to runOn, as the queue's player does
			// (#664), and through a look that doesn't say where it is. Once its clock moves, it goes
			// by it, unless that's a little behind (holds): then it stays there until the TV's clock
			// comes on to it. Paused, it stays there too.
			mid := m.lg() && m.state == "playing" && loading(l.state) && known && !m.heard.stuck && !m.pos.held &&
				m.pos.stand.IsZero() && m.pos.flow.until.IsZero() && m.on.offset+at == m.sure() &&
				(!m.pos.midRun.IsZero() || !m.heard.wentOn.IsZero() && now.Sub(m.heard.wentOn) <= runOn) // (one that stood longer had stopped)
			if mid {
				if m.pos.midRun.IsZero() {
					m.pos.midRun, m.pos.seen = m.heard.wentOn, m.heard.wentOn
					m.pos.at = max(shown, m.on.offset+at) // (a hold may have ended in this look, or a wait)
					m.pos.ahead, m.pos.on = m.pos.at-(m.on.offset+at), 0
				}
			} else if !m.pos.midRun.IsZero() && (known || l.state == "PAUSED_PLAYBACK") {
				counted := shown
				m.pos.midRun = time.Time{}
				if !known || holds(counted, m.on.offset+at) {
					m.pos.at, m.pos.ahead, m.pos.seen, m.pos.held, m.pos.heldMid = counted, m.pos.ahead+counted-m.pos.at, now, true, true
				}
			}
			if l.state == "PLAYING" { // or from its own remote
				if m.state != "playing" {
					m.pos.held, m.heard.wentOn = false, time.Time{} // what its clock says goes, as for the queue's player
				}
				m.state = "playing"
			} else if l.state == "PAUSED_PLAYBACK" {
				if m.state == "playing" {
					m.pos.pausing = pausing{}
				}
				m.state = "paused"
			}
			if stalled {
				m.pos.at, m.pos.ahead, m.pos.on, m.pos.seen, m.pos.held, m.pos.goesOn = m.on.offset+at+estimate.Seconds(), 0, 0, now, false, time.Time{}
				if m.on.length > 0 {
					m.pos.at = min(m.pos.at, m.on.length)
				}
				m.pos.flow = flowClock{until: fetched.Last.Add(flowGap)}
			} else if known && !m.heard.stuck && !standing && !m.pos.held && !mid { // (paused in a stand, a TV clock still at 0:00 isn't where it is)
				tv := m.on.offset + at
				m.pos.at, m.pos.ahead, m.pos.on, m.pos.seen, m.pos.goesOn = tv, 0, 0, now, time.Time{} // what it says goes again (#645)
				if eased && !advanced && shown < tv+3 && m.state == "playing" {
					shown = min(shown, tv+1.99) // its clock stopped: back to the second after it
				}
				// to the second it says, as for the queue's player (#666)
				switch {
				case m.state == "paused" && paused:
					m.pos.at, _ = m.pos.pausing.at(shown, tv, true)
					m.pos.ahead = m.pos.at - tv
				case m.state == "paused": // just now, on its own remote
					m.pos.pausing = pausing{said: true, tv: tv}
					if shown > tv && stays(shown, tv) {
						m.pos.at, m.pos.ahead = shown, shown-tv
					}
				case m.state == "playing" && !m.cast() && shown < tv+2 && (shown >= tv+1 || eased && shown > tv+0.5):
					m.ease(tv, shown, now, advanced) // until the TV is there
				}
				m.pos.flow = flowClock{}
			} else if known && m.pos.held && m.pos.ahead > 0 { // status stands there still; the TV has said where it is
				m.pos.ahead = m.pos.at - (m.on.offset + at)
			}
			if settled && length > 0 && m.on.mode != "stream" {
				m.on.length = length
			}
		})
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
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

// fetched is what the TV has fetched of its conversion, as for the queue's player.
func (m *member) fetched() Fetch {
	if m.on.mode != "stream" {
		return Fetch{}
	}
	m.g.mu.Lock()
	sent := m.g.formats[m.cast()].sent
	m.g.mu.Unlock()
	if m.own != nil {
		sent = m.own
	}
	if sent != nil {
		return sent.Fetched(m.device.ips...)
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
	if m.on.mode == "stream" && sent != nil && sent.Failed(m.device.ips...) {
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
	nearEnd := m.on.length > 0 && m.sure() >= m.on.length-30 && m.positionTrusted(m.g.now())
	m.g.mu.Unlock()
	all := m.own != nil && m.own.Done()
	if m.on.mode == "stream" && m.own == nil {
		brokeOff := false
		if brokeOff, all = sent.Shared.end(m.device.ips); brokeOff && (!nearEnd || m.heard.stuck) {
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
