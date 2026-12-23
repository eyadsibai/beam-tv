package caster

import (
	"errors"
	"math"
	"time"
)

func (p *queuePlayer) savePosition() {
	c := p.current()
	if c == nil || !p.seen || p.state != "playing" && p.state != "paused" || !p.positionTrusted() {
		return
	}
	if at := p.sure(); p.length > 0 && at > p.length-resumeTail {
		p.kept(p.positions.Forget(c.Src))
	} else {
		p.kept(p.positions.Remember(c.Src, at, p.length))
	}
}

func (p *queuePlayer) Poll() {
	if p.group != nil { // each of its TVs is followed by itself
		p.group.tick()
		return
	}
	if p.state != "starting" && p.state != "playing" && p.state != "paused" || p.waits {
		return
	}
	now := p.now()
	if p.state != "starting" {
		p.tick()
	}
	l := p.tv.screen.look()
	from, upTo, pace, paused := p.runsFrom, p.runsUpTo(), p.runsAt(), p.state == "paused" // what status counts on from until this look
	switch {
	case l.state == "?" && (!p.stand.IsZero() || !p.midRun.IsZero() || !p.goesOn.IsZero()): // as an LG's clock stands, or after a seek or resume, status counts on still (#636, #664, #645)
	case l.state == "?":
		p.stops()
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		p.runsFrom, p.stand = time.Time{}, time.Time{} // and it goes by the TV's clock again
		p.midRun, p.wentOn = time.Time{}, time.Time{}
	case l.state == "PAUSED_PLAYBACK" && (!p.stand.IsZero() || !p.goesOn.IsZero()) && !now.After(p.graceEnd):
		// as a TV still says what it did before a resume or seek: once settled, a pause ends the count
	case l.state == "PAUSED_PLAYBACK" && !p.midRun.IsZero(): // once settled, it's paused where status said
	case l.state == "PAUSED_PLAYBACK":
		if !p.stand.IsZero() || !now.After(p.graceEnd) { // from its own remote: where status said (#645); a pause the load grace defers, too
			p.stops()
		}
		p.runsFrom = time.Time{}
	}
	if l.state == "?" {
		p.clock.sameSince = time.Time{}
		if p.unknowns++; p.unknowns > looksLost || l.gone {
			p.savePosition()
			p.halt()
			p.set("stopped", "Lost the TV")
		}
		return
	}
	p.unknowns = 0
	if p.state == "starting" {
		p.pollStart(l)
		if p.owes && p.state == "playing" {
			p.owes = false
			p.pause()
		}
		return
	}
	settled := now.After(p.graceEnd)
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		p.idles = 0
		if !settled && p.pausing.early && l.state == "PAUSED_PLAYBACK" && p.state == "paused" {
			if at, known, _ := p.tv.screen.place(); known {
				p.settles(p.offset+at, false)
			}
			break
		}
		early := !settled && !p.goesOn.IsZero() && l.state == "PLAYING" && p.state == "playing" && !p.stuck
		if !settled && !early && !(p.loadGrace && (l.state == "PLAYING" || loading(l.state))) {
			break
		}
		if settled {
			p.loadGrace = false
			if l.state == "PLAYING" && p.state == "paused" {
				p.set("playing", "")
			} else if l.state == "PAUSED_PLAYBACK" && p.state == "playing" {
				standing, counted, counting := !p.stand.IsZero(), p.where(), p.counting()
				p.set("paused", "")
				p.held, p.heldMid = standing, false // as a pause from beam: its clock at 0:00 isn't where it is
				if counting {                       // it stays where status said, until the TV's clock comes on to it (#664)
					p.at, p.ahead, p.held, p.heldMid = counted, p.ahead+counted-p.at, true, true
				}
			}
		}
		asked := p.now()
		at, known, length := p.tv.screen.place()
		now = p.now()
		if known && p.stuck && at-p.clock.from >= 2 {
			p.stuck = false // its clock runs after all
		}
		read := halfway(asked, now)
		if early {
			if !known {
				break
			}
			runs, waits := p.taken.says(p.offset+at, read)
			if shown := runsOn(p.at, from, p.length, read, upTo, pace); waits && !from.IsZero() && math.Floor(shown) > math.Floor(p.sure()) {
				p.ease(p.sure(), shown, read, true)
			}
			if !runs {
				break
			}
			if to, ok := p.taken.further(p.length); ok && p.tv.screen.seek(to) {
				p.log("INFO", "the TV landed before where it was; on to "+clock(to))
				p.goesTo(p.offset + at) // that's its old place now
				p.runsFrom, p.goesOn = time.Time{}, time.Time{}
				p.jumped(to)
				break
			}
			settled, p.graceEnd = true, time.Time{} // it's at the new place: it's followed from here, as in normal play
		}
		follow := settled
		if p.midStands(l, known, at, now) {
			p.clock.sameSince = time.Time{} // (the count has this time already: a stall starts after it)
			break
		}
		back := p.cameBack(at)
		p.midRun = time.Time{}
		if known || p.goesOn.IsZero() { // what it says goes again; with no position said, a seek's or resume's count goes on, as for a broadcast (#645)
			if !known && !from.IsZero() && !p.held { // status stays where it came to (held, it does already)
				shown := runsOn(p.at, from, p.length, read, upTo, pace)
				p.at, p.ahead, p.eases = shown, p.ahead+shown-p.at, false
			}
			p.runsFrom, p.goesOn = time.Time{}, time.Time{}
		}
		if back {
			break
		}
		if p.held && known && (p.offset+at >= p.at-1 || p.heldMid && !holds(p.at, p.offset+at)) {
			p.held = false // the TV's clock has come on to where status said, or was taken elsewhere
		}
		if known && !p.stuck {
			tv, shown := p.offset+at, runsOn(p.at, from, p.length, read, upTo, pace)
			if from.IsZero() {
				shown = p.at
			}
			if p.clock.have && at < p.clock.from {
				p.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
			}
			advanced := p.clock.observe(at, now)
			// Before the load grace expires, a clock advancing near the new
			// video's start is evidence of new playback, even while the TV
			// reports a transition. A stale position
			// far into the previous video isn't.
			if !settled && advanced {
				elapsed := now.Sub(p.graceEnd.Add(-graceLoad)).Seconds()
				follow = at <= max(0, p.at-p.offset)+elapsed+1
			}
			again := !from.IsZero() && tv == p.sure() // the second it said before
			switch {
			case p.held || !follow && !again: // (paused in a stand, a TV clock still at 0:00 isn't where it is: #636)
			case p.state != "paused":
				p.follows(tv, shown, read, advanced)
			case paused:
				p.settles(tv, true)
			default: // just now, on its own remote
				p.goesTo(tv)
				p.pausing.said, p.pausing.tv = true, tv
				if shown > tv && stays(shown, tv) {
					p.at, p.ahead = shown, shown-tv
				}
			}
			if p.held && p.ahead > 0 { // status stands there still; the TV has said where it is
				p.ahead = p.at - (p.offset + at)
			}
		}
		if p.standing(l, at, known, now) { // its clock stands at 0:00 after the load, as it plays
			p.goesTo(p.offset)
			p.runsFrom = p.stand
		}
		if settled && length > 0 && p.mode != "stream" {
			p.length = length
		}
		if l.state != "PLAYING" || p.state != "playing" || !known {
			p.clock.sameSince = time.Time{}
		} else if settled && !p.stuck && p.mode == "stream" && p.stand.IsZero() { // (a stand counts on by itself)
			fetched := p.fetched()
			if elapsed, ok := p.clock.stalled(now, fetched); ok {
				p.stuck, p.ticked, p.runsFrom, p.held = true, now, time.Time{}, false
				p.flow = flowClock{until: fetched.Last.Add(flowGap)}
				p.at, p.ahead = max(p.at, p.sure()+elapsed.Seconds()), 0
				if p.length > 0 {
					p.at = min(p.at, p.length)
				}
			}
		}
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		if !settled {
			return
		}
		if p.idles++; p.idles >= looksIdle {
			p.over(l)
		}
		return
	}
	if now.Sub(p.saved) > saveEvery {
		p.saved = now
		p.savePosition()
	}
}

func (p *queuePlayer) pollStart(l looked) {
	stopped := p.tv.cast() && l.state == "STOPPED"
	looked := p.now()
	since := looked.Sub(p.graceEnd.Add(-graceLoad)).Seconds()
	var at float64
	var known bool
	read := looked
	if l.state == "PLAYING" {
		at, known, _ = p.tv.screen.place()
		read = halfway(looked, p.now())
	}
	plays := p.clock.news(l, at, known, p.tv.lg, looked, since)
	if !plays && loading(l.state) { // movesOn asks where it is: halfway through its answer, too
		plays = p.clock.movesOn(p.tv.screen, l)
		read = halfway(looked, p.now())
	}
	if p.server.Debug {
		p.clock.note(l, p.log)
	}
	fetched := p.fetched()
	now := p.now()
	flows := !plays && loading(l.state) && fetched.flowing(now)
	switch {
	case flows: // it plays, though its clock stands still: where it is goes by the stream
		p.set("playing", "")
		p.seen, p.stuck, p.ticked = true, true, now
		p.flow = flowClock{until: fetched.Last.Add(flowGap)}
		p.at = p.offset + now.Sub(fetched.First).Seconds()
		if p.server.Debug {
			p.log("INFO", "starting: the TV fetches the stream as it plays it, so it plays")
		}
	case plays:
		p.set("playing", "")
		p.seen = true
		if p.clock.have && !p.jumps { // where its clock is now
			p.at = p.offset + p.clock.from
			if p.clock.ran && l.state != "PLAYING" { // (a PLAYING's is below)
				p.runs(read)
			}
		}
		if p.jumps {
			to := p.pending
			p.jumps = false
			for try := 0; try < 3 && !p.tv.screen.seek(to); try++ {
				p.nap(time.Second)
			}
			p.at = to
			p.clock.from = to - p.offset // as for a seek
			p.graceEnd = p.now().Add(graceSeek)
			p.loadGrace, p.clock.sameSince = false, time.Time{}
		} else if l.state == "PLAYING" && p.clock.known {
			// Where it is, unless that's further than the time since the load: the clock of
			// the video before
			p.clock.observe(p.clock.at, p.now())
			if p.clock.at <= since+1 {
				p.at = p.offset + p.clock.at
				if p.clock.ran {
					p.runs(read)
				} else if from := p.clock.stands(); p.tv.lg && !from.IsZero() {
					p.stand, p.runsFrom = from, from // it plays from when it said so, though its clock stands (#636)
				}
			}
		}
	case p.refused() != nil:
		p.fail(p.refused())
	case stopped && l.why == "ERROR":
		if !p.inHD() {
			p.fail(errors.New("The Cast device couldn't play the video"))
		}
	case stopped && l.why == "FINISHED" && p.mode != "app" && now.After(p.graceEnd):
		p.finished() // a short one, over between two looks: it's what we loaded
	case now.After(p.deadline) && p.server.Refused() != nil:
		p.fail(p.server.Refused())
	case now.After(p.deadline) && fetched.Bytes > 0: // so it isn't the firewall
		p.fail(errors.New("The TV fetched the start of the video but didn't play it"))
	case now.After(p.deadline):
		p.fail(errors.New("The TV didn't start playing. If it never fetched the video, run: rimokon firewall"))
	}
}

// fetched is what the TV has fetched of the conversion it was given (nothing when it was given a
// file, which it fetches in parts as it likes).
func (p *queuePlayer) fetched() Fetch {
	if a := p.attempt; p.mode == "stream" && a != nil && a.sent != nil {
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
	nearEnd := p.length > 0 && p.sure() >= p.length-30 && p.positionTrusted()
	// A DLNA TV doesn't say which: near the end, or with all of a conversion sent, it's the end
	ended := nearEnd || p.mode == "stream" && p.attempt.sent.Done()
	if p.tv.cast() { // a Cast device does, but for its YouTube app, which may not
		ended = l.why == "FINISHED" || l.why == "" && p.mode == "app" && nearEnd && !l.taken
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
