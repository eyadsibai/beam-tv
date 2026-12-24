package remotecontrol

import (
	"slices"
	"sync"
)

// A Ticket belongs to one read on one binding. A reconnect, even to the
// same device, starts a fresh generation.
type Ticket struct {
	target               Target
	generation, sequence uint64
}

// Tracker keeps the last layout during a refresh. Bind on selection or
// reconnect, and Invalidate before changing the source within a room.
type Tracker struct {
	mu                   sync.Mutex
	target               Target
	generation, sequence uint64
	strip                Strip
}

func (t *Tracker) Bind(target Target) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.target = target
	t.reset()
}

func (t *Tracker) Invalidate() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.reset()
}

func (t *Tracker) reset() {
	t.generation++
	t.sequence = 0
	t.strip = basic(t.target)
	t.strip.Generation = t.generation
	t.strip.Pending = true
}

func (t *Tracker) Begin() Ticket {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sequence++
	t.strip.Pending = true
	return Ticket{t.target, t.generation, t.sequence}
}

// Accept returns false for duplicates and for results overtaken by a newer
// request or selection. The caller must discard such results entirely.
func (t *Tracker) Accept(ticket Ticket, r Report) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.strip.Pending || ticket.sequence == 0 || ticket.generation != t.generation ||
		ticket.sequence != t.sequence || ticket.target != t.target || r.Target != t.target {
		return false
	}
	t.strip = Decide(r)
	t.strip.Generation, t.strip.Sequence = t.generation, t.sequence
	return true
}

func copyNumber[T int | int64](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Current returns a snapshot. Refreshing the same source only changes Pending.
func (t *Tracker) Current() Strip {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.strip
	s.Controls = slices.Clone(s.Controls)
	s.Position, s.Duration, s.Volume = copyNumber(s.Position), copyNumber(s.Duration), copyNumber(s.Volume)
	return s
}
