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

// doubts has what it says of its place not believed until end, after a seek, a pause or a resume;
// and its clock may stand meanwhile.
func (h *heard) doubts(end time.Time) {
	h.graceEnd, h.loadGrace, h.clock.sameSince = end, false, time.Time{}
}
