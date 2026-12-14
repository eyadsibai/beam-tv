package caster

import (
	"sync"
	"time"
)

// turns is whose each TV is: the one's that was last to hand it a video. A TV may take its time
// to answer, so a play that was given up can still be at it when the next one starts, and its
// stop must not stop that.
type turns struct {
	mu sync.Mutex
	of map[string]*turn // by the TV's address
}

type turn struct {
	mu  sync.Mutex // held while a stop is sent, so that the next video comes after it
	now int
}

// screen is a TV's screen, in its turn.
func (t *turns) screen(host string, s screen) screen {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.of == nil {
		t.of = map[string]*turn{}
	}
	if t.of[host] == nil {
		t.of[host] = &turn{}
	}
	in := &inTurn{screen: s, turn: t.of[host]}
	if d, ok := s.(*dlnaScreen); ok {
		d.unlessOver = in.unlessOver
	}
	return in
}

type inTurn struct {
	screen
	turn *turn
	// under the turn's lock
	mine int // the video it handed the TV last; 0 for none
	over bool
}

func (s *inTurn) load(v handed) error {
	s.turn.mu.Lock()
	s.turn.now++
	s.mine, s.over = s.turn.now, false
	s.turn.mu.Unlock()
	return s.screen.load(v)
}

func (s *inTurn) stop() {
	s.turn.mu.Lock()
	defer s.turn.mu.Unlock()
	s.over = true
	if s.mine == 0 || s.mine == s.turn.now {
		s.screen.stop()
	}
}

// unlessOver plays what was handed last, unless it has been stopped. If it's stopped while the TV
// takes its time, the TV is stopped once more: it may start playing after all.
func (s *inTurn) unlessOver(play, stop func()) {
	s.turn.mu.Lock()
	mine, over := s.mine, s.over
	s.turn.mu.Unlock()
	if over {
		return
	}
	play()
	s.turn.mu.Lock()
	defer s.turn.mu.Unlock()
	if s.over && s.mine == mine && mine == s.turn.now {
		stop()
	}
}

// endWait is how long the TVs of a broadcast may take to stop when the service is ending: what
// replaces it waits 5 s.
const endWait = 3 * time.Second
