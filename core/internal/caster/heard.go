package caster

import "time"

// heard is what the looks at a TV have found, and how far to believe them. The goroutine that looks
// alone has it: the service's for the queue, the TV's own in a broadcast, without the lock.
type heard struct {
	deadline  time.Time  // to have started by
	graceEnd  time.Time  // until then it may say what it did before
	loadGrace bool       // that's of a load: its clock may be followed before it's over (#719)
	clock     clockWatch // its clock, look after look
	stuck     bool       // that stands still as it plays: where it is goes by the stream
	wentOn    time.Time  // the look its clock last moved at, whatever later looks said (zero: not seen to)

	idles, unknowns int // looks in a row that found it stopped, or got no answer
}

// loaded is for a TV that has taken a video at now.
func (h *heard) loaded(now time.Time) { h.graceEnd, h.loadGrace = now.Add(graceLoad), true }

// starts is for the wait until it plays.
func (h *heard) starts(deadline time.Time) {
	h.deadline, h.clock, h.stuck = deadline, clockWatch{}, false
}

// silent is whether a TV that hasn't started in time doesn't answer, either: not for a look or two, as
// it may have started meanwhile.
func (h *heard) silent(now time.Time) bool { return h.unknowns >= looksIdle && now.After(h.deadline) }

// doubts has what it says of its place not believed until end, after a seek, a pause or a resume;
// and its clock may stand meanwhile.
func (h *heard) doubts(end time.Time) {
	h.graceEnd, h.loadGrace, h.clock.sameSince = end, false, time.Time{}
}

// reply is what a look at a TV found, with where the TV said it is when it was asked that too.
type reply struct {
	looked
	at     float64 // by its own clock: from a conversion's start
	known  bool    // it said so
	length float64
	now    time.Time // when it had
}

// runsAfterAll is for a clock that stood still, once it moves.
func (h *heard) runsAfterAll(r reply) {
	if r.known && h.stuck && r.at-h.clock.from >= 2 {
		h.stuck = false
	}
}

// sinceLoad is how many seconds ago the TV took the video, while the grace is the load's.
func (h *heard) sinceLoad(now time.Time) float64 {
	return now.Sub(h.graceEnd.Add(-graceLoad)).Seconds()
}

// nearStart is whether a TV that says at in a load's grace can be in the new video, started at start:
// it's no further on than it can have played since. A stale position far into the video before isn't.
// A clock that's seen to run, too, is evidence that it plays, even while the TV says it's loading.
func (h *heard) nearStart(at, start float64, now time.Time) bool {
	return at <= max(0, start)+h.sinceLoad(now)+1
}
