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
	if at := p.sure(); at >= float64(p.on.keeps) {
		p.keep(c, at, false)
	}
}

// keep saves where the video that's on is, or that it was seen to its end.
func (p *queuePlayer) keep(c *item, at float64, ended bool) {
	if p.attempt != nil && p.attempt.video.live() { // there's no going back to it
		return
	}
	err := p.positions.seen(*c, p.on.of, at, p.on.length, ended)
	p.kept(err)
	if err == nil && c.fromStart { // asked for once: this is its place now
		c.fromStart = false
		p.saveQueue()
	}
}

// Poll follows the TV: what it says it's doing, whether that and where it says it is belong to what
// it was last told, then where status is, and what follows from that. A broadcast's TV is followed by
// the same steps (member.look, which says where the rules differ).
func (p *queuePlayer) Poll() {
	// Never advance the queue or retry a lost stop on the next tick.
	if p.unconfirmed != nil {
		return
	}
	if p.group != nil { // each of its TVs is followed by itself
		p.group.tick()
		return
	}
	if p.asked.waits {
		p.catchUp()
		return
	}
	if p.state != "starting" && p.state != "playing" && p.state != "paused" || p.attempt != nil && p.attempt.again {
		return
	}
	if c := p.current(); c != nil && c.Kind == computerSound {
		if why := p.refused(); why != nil { // a TV may say that it plays nothing at all
			p.fail(why)
			return
		}
	}
	now := p.now()
	if p.state != "starting" {
		p.tick()
	}
	l := p.tv.screen.look()
	was := queueCount{from: p.pos.runsFrom, upTo: p.runsUpTo(), pace: p.runsAt(), paused: p.state == "paused"}
	p.recounts(l, now)
	if l.state == "?" {
		p.unanswered(l)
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
	switch {
	case l.state == "PLAYING" || l.state == "PAUSED_PLAYBACK" || loading(l.state):
		p.heard.idles = 0
		now = p.heeds(l, now, was)
	case l.state == "STOPPED" || l.state == "NO_MEDIA_PRESENT":
		if !now.After(p.heard.graceEnd) {
			return
		}
		if p.heard.idles++; p.heard.idles >= looksIdle {
			p.over(l)
		}
		return
	}
	if c := p.current(); now.Sub(p.saves.last) > saveEvery || c != nil && c.fromStart {
		p.saves.last = now
		p.savePosition()
	}
}

// queueCount is what status counted on from until this look: the look may change that before the TV
// has said where it is.
type queueCount struct {
	from   time.Time // zero: it didn't
	upTo   time.Duration
	pace   float64
	paused bool

	read time.Time // when the TV was where it says, most likely (halfway)
}

// cameTo is where status had come to by then.
func (p *queuePlayer) cameTo(was queueCount) float64 {
	if was.from.IsZero() {
		return p.pos.at
	}
	return runsOn(p.pos.at, was.from, p.on.length, was.read, was.upTo, was.pace)
}

// recounts is what the TV's state alone does to status's count.
func (p *queuePlayer) recounts(l looked, now time.Time) {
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
}

// unanswered is for a look that got no answer.
func (p *queuePlayer) unanswered(l looked) {
	p.heard.clock.sameSince = time.Time{}
	switch p.heard.unknowns++; {
	case p.heard.unknowns > looksLost || l.gone:
		p.savePosition()
		p.letGo()
		p.set("stopped", "Lost the TV")
	case p.state == "starting" && p.heard.silent(p.now()):
		p.fail(p.unplayed(true))
	}
}

// unplayed is why the video hasn't started in time. silent: the TV answers nothing, either.
func (p *queuePlayer) unplayed(silent bool) error {
	if why := p.server.Refused(); why != nil {
		return why
	}
	a := p.attempt
	ours := a == nil || a.video == nil || a.video.app == "" && a.video.remote == ""
	return unplayed(p.tv.screen.played(), ours, a != nil && a.sent != nil && a.sent.Reached(), silent)
}

// heeds goes by a TV that plays, is paused or loads, once that belongs to what it was last told: its
// grace is over (settled), or it's seen to be at the new place already (early), or a load's clock
// runs near the new video's start (nearStart). It returns the time: later than now, if it asked where
// the TV is.
func (p *queuePlayer) heeds(l looked, now time.Time, was queueCount) time.Time {
	settled := now.After(p.heard.graceEnd)
	if !settled && p.pos.pausing.early && l.state == "PAUSED_PLAYBACK" && p.state == "paused" {
		if at, known, _ := p.tv.screen.place(); known {
			p.settles(p.on.offset+at, false)
		}
		return now
	}
	early := !settled && !p.pos.goesOn.IsZero() && l.state == "PLAYING" && p.state == "playing" && !p.heard.stuck
	if !settled && !early && !(p.heard.loadGrace && (l.state == "PLAYING" || loading(l.state))) {
		return now
	}
	if settled {
		p.heard.loadGrace = false
		p.turns(l.state)
	}
	asked := p.now()
	r := reply{looked: l}
	r.at, r.known, r.length = p.tv.screen.place()
	r.now = p.now()
	was.read = halfway(asked, r.now)
	p.heard.runsAfterAll(r)
	if early {
		if !p.arrived(r, was) {
			return r.now
		}
		settled, p.heard.graceEnd = true, time.Time{} // it's at the new place: it's followed from here, as in normal play
	}
	if !p.goesAgain(r, was) {
		return r.now
	}
	if r.known && !p.heard.stuck {
		p.clocked(r, was, settled)
	}
	if p.standing(l, r.at, r.known, r.now) { // its clock stands at 0:00 after the load, as it plays
		p.pos.goesTo(p.on.offset)
		p.pos.runsFrom = p.pos.stand
	}
	if settled && r.length > 0 && p.on.mode != "stream" {
		p.on.length = r.length
	}
	p.stalls(r, settled)
	return r.now
}

// turns is for a TV that was paused, or went on, from its own remote.
func (p *queuePlayer) turns(state string) {
	if state == "PLAYING" && p.state == "paused" {
		p.set("playing", p.message)
	} else if state == "PAUSED_PLAYBACK" && p.state == "playing" {
		standing, counted, counting := !p.pos.stand.IsZero(), p.where(), p.counting()
		p.set("paused", p.message)
		p.pos.held, p.pos.heldMid = standing, false // as a pause from beam: its clock at 0:00 isn't where it is
		if counting {                               // it stays where status said, until the TV's clock comes on to it (#664)
			p.pos.at, p.pos.ahead, p.pos.held, p.pos.heldMid = counted, p.pos.ahead+counted-p.pos.at, true, true
		}
	}
}

// arrived is whether a TV that plays in the grace of a seek or a resume runs from the new place
// already. One that landed before where a seek onward was from is taken further on.
func (p *queuePlayer) arrived(r reply, was queueCount) bool {
	if !r.known {
		return false
	}
	runs, waits := p.pos.taken.says(p.on.offset+r.at, was.read)
	if shown := p.cameTo(was); waits && !was.from.IsZero() && math.Floor(shown) > math.Floor(p.sure()) {
		p.ease(p.sure(), shown, was.read, true)
	}
	if !runs {
		return false
	}
	if to, ok := p.pos.taken.further(p.on.length); ok && p.tv.screen.seek(to) {
		p.log("INFO", "the TV landed before where it was; on to "+clock(to))
		p.pos.goesTo(p.on.offset + r.at) // that's its old place now
		p.pos.runsFrom, p.pos.goesOn = time.Time{}, time.Time{}
		p.jumped(to)
		return false
	}
	return true
}

// goesAgain is whether what the TV says of its place goes again: not while status counts on by
// itself through a stand (midStands), or holds where that count came to (cameBack).
func (p *queuePlayer) goesAgain(r reply, was queueCount) bool {
	if p.midStands(r.looked, r.known, r.at, r.now) {
		p.heard.clock.sameSince = time.Time{} // (the count has this time already: a stall starts after it)
		return false
	}
	back := p.cameBack(r.at)
	p.pos.midRun = time.Time{}
	if r.known || p.pos.goesOn.IsZero() { // with no position said, a seek's or resume's count goes on, as for a broadcast (#645)
		if !r.known && !was.from.IsZero() && !p.pos.held { // status stays where it came to (held, it does already)
			shown := p.cameTo(was)
			p.pos.at, p.pos.ahead, p.pos.eases = shown, p.pos.ahead+shown-p.pos.at, false
		}
		p.pos.runsFrom, p.pos.goesOn = time.Time{}, time.Time{}
	}
	if back {
		return false
	}
	if p.pos.held && r.known && holdEnds(p.pos.at, p.on.offset+r.at, p.pos.heldMid) {
		p.pos.held = false
	}
	return true
}

// clocked is for a TV whose clock is believed to say where it is, if that's of this video: before a
// load's grace is over, it's only once the clock is seen to run near the video's start.
func (p *queuePlayer) clocked(r reply, was queueCount, settled bool) {
	tv, shown := p.on.offset+r.at, p.cameTo(was)
	if p.heard.clock.have && r.at < p.heard.clock.from {
		p.heard.wentOn = time.Time{} // taken back: it isn't seen to run on from there yet
	}
	advanced := p.heard.clock.observe(r.at, r.now)
	goes := settled || advanced && p.heard.nearStart(r.at, p.pos.at-p.on.offset, r.now)
	again := !was.from.IsZero() && tv == p.sure() // the second it said before
	switch {
	case p.pos.held || !goes && !again: // (paused in a stand, a TV clock still at 0:00 isn't where it is: #636)
	case p.state != "paused":
		p.follows(tv, shown, was.read, advanced)
	case was.paused:
		p.settles(tv, true)
	default: // just now, on its own remote
		p.pos.goesTo(tv)
		p.pos.pausing.said, p.pos.pausing.tv = true, tv
		if shown > tv && stays(shown, tv) {
			p.pos.at, p.pos.ahead = shown, shown-tv
		}
	}
	if p.pos.held && p.pos.ahead > 0 { // status stands there still; the TV has said where it is
		p.pos.ahead = p.pos.at - tv
	}
}

// stalls has where a TV is go by the stream, once its clock has stood still for long as it plays on.
func (p *queuePlayer) stalls(r reply, settled bool) {
	if r.state != "PLAYING" || p.state != "playing" || !r.known {
		p.heard.clock.sameSince = time.Time{}
		return
	}
	if !settled || p.heard.stuck || p.on.mode != "stream" || !p.pos.stand.IsZero() { // (a stand counts on by itself)
		return
	}
	fetched := p.fetched()
	if elapsed, ok := p.heard.clock.stalled(r.now, fetched); ok {
		p.heard.stuck, p.pos.ticked, p.pos.runsFrom, p.pos.held = true, r.now, time.Time{}, false
		p.pos.flow = flowClock{until: fetched.Last.Add(flowGap)}
		p.pos.at, p.pos.ahead = max(p.pos.at, p.sure()+elapsed.Seconds()), 0
		if p.on.length > 0 {
			p.pos.at = min(p.pos.at, p.on.length)
		}
	}
}

func (p *queuePlayer) pollStart(l looked) {
	stopped := p.tv.cast() && l.state == "STOPPED"
	looked := p.now()
	since := p.heard.sinceLoad(looked)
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
	if flows || plays {
		confirmRecent(p.history, p.tv)
		if p.interrupted {
			p.retireMove()
			p.interrupted = false
		}
	}
	switch {
	case flows: // it plays, though its clock stands still: where it is goes by the stream
		p.set("playing", p.on.notice)
		p.on.played, p.heard.stuck, p.pos.ticked = true, true, now
		p.pos.flow = flowClock{until: fetched.Last.Add(flowGap)}
		p.pos.at = p.on.offset + now.Sub(fetched.First).Seconds()
		if p.server.Debug {
			p.log("INFO", "starting: the TV fetches the stream as it plays it, so it plays")
		}
	case plays:
		p.set("playing", p.on.notice)
		p.on.played = true
		if p.asked.jumps {
			if p.takesHeldJump() {
				break
			}
			p.missesHeldJump()
		}
		if p.heard.clock.have { // where its clock is now
			p.pos.at = p.on.offset + p.heard.clock.from
			if p.heard.clock.ran && l.state != "PLAYING" { // (a PLAYING's is below)
				p.runs(read)
			}
		}
		if l.state == "PLAYING" && p.heard.clock.known {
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
		if !p.inHD(true) {
			p.fail(errors.New("The Cast device couldn't play the video"))
		}
	case stopped && l.why == "FINISHED" && p.on.mode != "app" && now.After(p.heard.graceEnd):
		p.finished() // a short one, over between two looks: it's what we loaded
	case now.After(p.heard.deadline):
		p.fail(p.unplayed(false))
	}
}

// takesHeldJump takes a TV that has begun to play to where it's to be. It may not take a jump yet: it's
// asked three times.
func (p *queuePlayer) takesHeldJump() bool {
	to := p.asked.pending
	p.asked.jumps = false
	for range 3 {
		if p.tv.screen.seek(to) {
			p.pos.at = to
			p.heard.clock.from = to - p.on.offset // as for a seek
			p.heard.doubts(p.now().Add(graceSeek))
			return true
		}
		p.nap(time.Second)
	}
	return false
}

// missesHeldJump is for a TV that refused that: it plays on from its start, and is believed (#782).
func (p *queuePlayer) missesHeldJump() {
	to := clock(p.asked.pending)
	p.log("WARN", "the TV"+noJump+" to "+to+": the video plays from its start")
	p.message = heldJump + to
	p.on.keeps, p.on.resumed = p.on.resumed, 0
	p.pos.goesTo(p.on.offset)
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
		return gaveUp(p.current().Kind, a.sent.Reached(), p.server)
	}
	return nil
}

// over is for a TV that has stopped: at the end of the video, or because somebody stopped it or
// another app took over.
func (p *queuePlayer) over(l looked) {
	nearEnd := p.on.length > 0 && p.sure() >= p.on.length-30 && p.positionTrusted()
	// A DLNA TV doesn't say which: near the end, or with all of a conversion sent, it's the end
	// (this computer's sound has no other end than ffmpeg's giving up)
	ended := nearEnd || p.on.mode == "stream" && (p.attempt.sent.Done() || p.current().Kind == computerSound && p.attempt.sent.Failed())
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
