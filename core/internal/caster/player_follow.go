package caster

import (
	"errors"
	"math"
	"time"
)

func (p *queuePlayer) savePosition() {
	c := p.current()
	if c == nil || !p.on.played || p.state != "playing" && p.state != "paused" || !p.positionTrusted() {
		return
	}
	if at := p.sure(); p.on.length > 0 && at > p.on.length-resumeTail {
		p.kept(p.positions.Forget(c.Src))
	} else {
		p.kept(p.positions.Remember(c.Src, at, p.on.length))
	}
}

func (p *queuePlayer) Poll() {
	if p.group != nil { // each of its TVs is followed by itself
		p.group.tick()
		return
	}
	if p.state != "starting" && p.state != "playing" && p.state != "paused" || p.asked.waits {
		return
	}
	now := p.now()
	if p.state != "starting" {
		p.tick()
	}
	l := p.tv.screen.look()
	from, upTo, pace, paused := p.pos.runsFrom, p.runsUpTo(), p.runsAt(), p.state == "paused" // what status counts on from until this look
	switch {
	case l.state == "?" && (!p.pos.stand.IsZero() || !p.pos.midRun.IsZero() || !p.pos.goesOn.IsZero()): // as an LG's clock stands, or after a seek or resume, status counts on still (#636, #664, #645)
	case l.state == "?":
		p.stops()
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		p.pos.runsFrom, p.pos.stand = time.Time{}, time.Time{} // and it goes by the TV's clock again
		p.pos.midRun, p.heard.wentOn = time.Time{}, time.Time{}
	case l.state == "PAUSED_PLAYBACK" && (!p.pos.stand.IsZero() || !p.pos.goesOn.IsZero()) && !now.After(p.heard.graceEnd):
		// as a TV still says what it did before a resume or seek: once settled, a pause ends the count
	case l.state == "PAUSED_PLAYBACK" && !p.pos.midRun.IsZero(): // once settled, it's paused where status said
	case l.state == "PAUSED_PLAYBACK":
		if !p.pos.stand.IsZero() || !now.After(p.heard.graceEnd) { // from its own remote: where status said (#645); a pause the load grace defers, too
			p.stops()
		}
		p.pos.runsFrom = time.Time{}
	}
	if l.state == "?" {
		p.heard.clock.sameSince = time.Time{}
		if p.heard.unknowns++; p.heard.unknowns > looksLost || l.gone {
			p.savePosition()
			p.halt()
			p.set("stopped", "Lost the TV")
		}
		return
	}
	p.heard.unknowns = 0
	if p.state == "starting" {
		p.pollStart(l)
		if p.asked.owes && p.state == "playing" {
			p.asked.owes = false
			p.pause()
		}
		return
	}
	settled := now.After(p.heard.graceEnd)
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		p.heard.idles = 0
		if !settled && p.pos.pausing.early && l.state == "PAUSED_PLAYBACK" && p.state == "paused" {
			if at, known, _ := p.tv.screen.place(); known {
				p.settles(p.on.offset+at, false)
			}
			break
		}
		early := !settled && !p.pos.goesOn.IsZero() && l.state == "PLAYING" && p.state == "playing" && !p.heard.stuck
		if !settled && !early && !(p.heard.loadGrace && (l.state == "PLAYING" || loading(l.state))) {
			break
		}
		if settled {
			p.heard.loadGrace = false
			if l.state == "PLAYING" && p.state == "paused" {
				p.set("playing", "")
			} else if l.state == "PAUSED_PLAYBACK" && p.state == "playing" {
				standing, counted, counting := !p.pos.stand.IsZero(), p.where(), p.counting()
				p.set("paused", "")
				p.pos.held, p.pos.heldMid = standing, false // as a pause from beam: its clock at 0:00 isn't where it is
				if counting {                               // it stays where status said, until the TV's clock comes on to it (#664)
					p.pos.at, p.pos.ahead, p.pos.held, p.pos.heldMid = counted, p.pos.ahead+counted-p.pos.at, true, true
				}
			}
		}
		asked := p.now()
		at, known, length := p.tv.screen.place()
		now = p.now()
		if known && p.heard.stuck && at-p.heard.clock.from >= 2 {
			p.heard.stuck = false // its clock runs after all
		}
		read := halfway(asked, now)
		if early {
			if !known {
				break
			}
			runs, waits := p.pos.taken.says(p.on.offset+at, read)
			if shown := runsOn(p.pos.at, from, p.on.length, read, upTo, pace); waits && !from.IsZero() && math.Floor(shown) > math.Floor(p.sure()) {
				p.ease(p.sure(), shown, read, true)
			}
			if !runs {
				break
			}
			if to, ok := p.pos.taken.further(p.on.length); ok && p.tv.screen.seek(to) {
				p.log("INFO", "the TV landed before where it was; on to "+clock(to))
				p.pos.goesTo(p.on.offset + at) // that's its old place now
				p.pos.runsFrom, p.pos.goesOn = time.Time{}, time.Time{}
				p.jumped(to)
				break
			}
			settled, p.heard.graceEnd = true, time.Time{} // it's at the new place: it's followed from here, as in normal play
		}
		follow := settled
		if p.midStands(l, known, at, now) {
			p.heard.clock.sameSince = time.Time{} // (the count has this time already: a stall starts after it)
			break
		}
		back := p.cameBack(at)
		p.pos.midRun = time.Time{}
		if known || p.pos.goesOn.IsZero() { // what it says goes again; with no position said, a seek's or resume's count goes on, as for a broadcast (#645)
			if !known && !from.IsZero() && !p.pos.held { // status stays where it came to (held, it does already)
				shown := runsOn(p.pos.at, from, p.on.length, read, upTo, pace)
				p.pos.at, p.pos.ahead, p.pos.eases = shown, p.pos.ahead+shown-p.pos.at, false
			}
			p.pos.runsFrom, p.pos.goesOn = time.Time{}, time.Time{}
		}
		if back {
			break
		}
		if p.pos.held && known && (p.on.offset+at >= p.pos.at-1 || p.pos.heldMid && !holds(p.pos.at, p.on.offset+at)) {
			p.pos.held = false // the TV's clock has come on to where status said, or was taken elsewhere
		}
		if known && !p.heard.stuck {
			tv, shown := p.on.offset+at, runsOn(p.pos.at, from, p.on.length, read, upTo, pace)
			if from.IsZero() {
				shown = p.pos.at
			}
			if p.heard.clock.have && at < p.heard.clock.from {
				p.heard.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
			}
			advanced := p.heard.clock.observe(at, now)
			// Before the load grace expires, a clock advancing near the new
			// video's start is evidence of new playback, even while the TV
			// reports a transition. A stale position
			// far into the previous video isn't.
			if !settled && advanced {
				elapsed := now.Sub(p.heard.graceEnd.Add(-graceLoad)).Seconds()
				follow = at <= max(0, p.pos.at-p.on.offset)+elapsed+1
			}
			again := !from.IsZero() && tv == p.sure() // the second it said before
			switch {
			case p.pos.held || !follow && !again: // (paused in a stand, a TV clock still at 0:00 isn't where it is: #636)
			case p.state != "paused":
				p.follows(tv, shown, read, advanced)
			case paused:
				p.settles(tv, true)
			default: // just now, on its own remote
				p.pos.goesTo(tv)
				p.pos.pausing.said, p.pos.pausing.tv = true, tv
				if shown > tv && stays(shown, tv) {
					p.pos.at, p.pos.ahead = shown, shown-tv
				}
			}
			if p.pos.held && p.pos.ahead > 0 { // status stands there still; the TV has said where it is
				p.pos.ahead = p.pos.at - (p.on.offset + at)
			}
		}
		if p.standing(l, at, known, now) { // its clock stands at 0:00 after the load, as it plays
			p.pos.goesTo(p.on.offset)
			p.pos.runsFrom = p.pos.stand
		}
		if settled && length > 0 && p.on.mode != "stream" {
			p.on.length = length
		}
		if l.state != "PLAYING" || p.state != "playing" || !known {
			p.heard.clock.sameSince = time.Time{}
		} else if settled && !p.heard.stuck && p.on.mode == "stream" && p.pos.stand.IsZero() { // (a stand counts on by itself)
			fetched := p.fetched()
			if elapsed, ok := p.heard.clock.stalled(now, fetched); ok {
				p.heard.stuck, p.pos.ticked, p.pos.runsFrom, p.pos.held = true, now, time.Time{}, false
				p.pos.flow = flowClock{until: fetched.Last.Add(flowGap)}
				p.pos.at, p.pos.ahead = max(p.pos.at, p.sure()+elapsed.Seconds()), 0
				if p.on.length > 0 {
					p.pos.at = min(p.pos.at, p.on.length)
				}
			}
		}
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		if !settled {
			return
		}
		if p.heard.idles++; p.heard.idles >= looksIdle {
			p.over(l)
		}
		return
	}
	if now.Sub(p.saves.last) > saveEvery {
		p.saves.last = now
		p.savePosition()
	}
}

func (p *queuePlayer) pollStart(l looked) {
	stopped := p.tv.cast() && l.state == "STOPPED"
	looked := p.now()
	since := looked.Sub(p.heard.graceEnd.Add(-graceLoad)).Seconds()
	var at float64
	var known bool
	read := looked
	if l.state == "PLAYING" {
		at, known, _ = p.tv.screen.place()
		read = halfway(looked, p.now())
	}
	plays := p.heard.clock.news(l, at, known, p.tv.lg, looked, since)
	if !plays && loading(l.state) { // movesOn asks where it is: halfway through its answer, too
		plays = p.heard.clock.movesOn(p.tv.screen, l)
		read = halfway(looked, p.now())
	}
	if p.server.Debug {
		p.heard.clock.note(l, p.log)
	}
	fetched := p.fetched()
	now := p.now()
	flows := !plays && loading(l.state) && fetched.flowing(now)
	switch {
	case flows: // it plays, though its clock stands still: where it is goes by the stream
		p.set("playing", "")
		p.on.played, p.heard.stuck, p.pos.ticked = true, true, now
		p.pos.flow = flowClock{until: fetched.Last.Add(flowGap)}
		p.pos.at = p.on.offset + now.Sub(fetched.First).Seconds()
		if p.server.Debug {
			p.log("INFO", "starting: the TV fetches the stream as it plays it, so it plays")
		}
	case plays:
		p.set("playing", "")
		p.on.played = true
		if p.heard.clock.have && !p.asked.jumps { // where its clock is now
			p.pos.at = p.on.offset + p.heard.clock.from
			if p.heard.clock.ran && l.state != "PLAYING" { // (a PLAYING's is below)
				p.runs(read)
			}
		}
		if p.asked.jumps {
			to := p.asked.pending
			p.asked.jumps = false
			for try := 0; try < 3 && !p.tv.screen.seek(to); try++ {
				p.nap(time.Second)
			}
			p.pos.at = to
			p.heard.clock.from = to - p.on.offset // as for a seek
			p.heard.doubts(p.now().Add(graceSeek))
		} else if l.state == "PLAYING" && p.heard.clock.known {
			// Where it is, unless that's further than the time since the load: the clock of
			// the video before
			p.heard.clock.observe(p.heard.clock.at, p.now())
			if p.heard.clock.at <= since+1 {
				p.pos.at = p.on.offset + p.heard.clock.at
				if p.heard.clock.ran {
					p.runs(read)
				} else if from := p.heard.clock.stands(); p.tv.lg && !from.IsZero() {
					p.pos.stand, p.pos.runsFrom = from, from // it plays from when it said so, though its clock stands (#636)
				}
			}
		}
	case p.refused() != nil:
		p.fail(p.refused())
	case stopped && l.why == "ERROR":
		if !p.inHD() {
			p.fail(errors.New("The Cast device couldn't play the video"))
		}
	case stopped && l.why == "FINISHED" && p.on.mode != "app" && now.After(p.heard.graceEnd):
		p.finished() // a short one, over between two looks: it's what we loaded
	case now.After(p.heard.deadline) && p.server.Refused() != nil:
		p.fail(p.server.Refused())
	case now.After(p.heard.deadline) && fetched.Bytes > 0: // so it isn't the firewall
		p.fail(errors.New("The TV fetched the start of the video but didn't play it"))
	case now.After(p.heard.deadline):
		p.fail(errors.New("The TV didn't start playing. If it never fetched the video, run: rimokon firewall"))
	}
}

// fetched is what the TV has fetched of the conversion it was given (nothing when it was given a
// file, which it fetches in parts as it likes).
func (p *queuePlayer) fetched() Fetch {
	if a := p.attempt; p.on.mode == "stream" && a != nil && a.sent != nil {
		return a.sent.Fetched()
	}
	return Fetch{}
}

// refused is why ffmpeg gave up on a link: some of its media is at an address the relay doesn't
// fetch from. nil when that isn't why, or it went on without.
func (p *queuePlayer) refused() *Error {
	if a := p.attempt; a != nil && a.sent != nil && a.sent.Failed() {
		return p.server.Refused()
	}
	return nil
}

// over is for a TV that has stopped: at the end of the video, or because somebody stopped it or
// another app took over.
func (p *queuePlayer) over(l looked) {
	nearEnd := p.on.length > 0 && p.sure() >= p.on.length-30 && p.positionTrusted()
	// A DLNA TV doesn't say which: near the end, or with all of a conversion sent, it's the end
	ended := nearEnd || p.on.mode == "stream" && p.attempt.sent.Done()
	if p.tv.cast() { // a Cast device does, but for its YouTube app, which may not
		ended = l.why == "FINISHED" || l.why == "" && p.on.mode == "app" && nearEnd && !l.taken
	}
	why := p.refused() // a refusal near the end isn't the end either, as in a broadcast
	if ended && why == nil {
		p.finished()
		return
	}
	p.savePosition()
	p.takeBack()
	if why != nil {
		p.fail(why)
		return
	}
	if p.tv.cast() && l.why == "ERROR" {
		p.fail(errors.New("The Cast device stopped playing the video"))
		return
	}
	p.set("stopped", "Stopped on the TV")
}
