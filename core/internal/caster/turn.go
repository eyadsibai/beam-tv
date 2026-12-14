package caster

import (
	"cmp"
	"errors"
	"sync"
	"time"
)

// turns is whose each TV is: the one's that was last to hand it a video. A TV may take its time
// to answer, so a play that was given up can still be at it when the next one starts. The next
// one's video goes after it, and its stop must not stop that.
type turns struct {
	wait time.Duration // how long a video waits for the one before it; loadWait when 0

	mu sync.Mutex
	of map[string]*turn // by the TV's address
}

type turn struct {
	loading chan struct{} // held while a video is handed over

	mu   sync.Mutex // held while a stop is sent, so that the next video comes after it
	now  int
	over bool // that one was stopped, or the TV didn't take it
}

// loadWait is as long as a Cast device may take to take a video.
const loadWait = 45 * time.Second

var errReplaced = errors.New("Something else was sent to this TV")

// screen is a TV's screen, in its turn.
func (t *turns) screen(host string, s screen) screen {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.of == nil {
		t.of = map[string]*turn{}
	}
	if t.of[host] == nil {
		t.of[host] = &turn{loading: make(chan struct{}, 1)}
	}
	in := &inTurn{screen: s, turn: t.of[host], wait: cmp.Or(t.wait, loadWait)}
	if d, ok := s.(*dlnaScreen); ok {
		d.unlessOver = in.unlessOver
	}
	return in
}

type inTurn struct {
	screen
	turn *turn
	wait time.Duration
	// under the turn's lock
	mine int // the video it handed the TV last; 0 for none
	over bool
}

func (s *inTurn) load(v handed) error {
	s.turn.mu.Lock()
	s.turn.now++
	mine := s.turn.now
	s.mine, s.over, s.turn.over = mine, false, false
	s.turn.mu.Unlock()
	select {
	case s.turn.loading <- struct{}{}:
		defer func() { <-s.turn.loading }()
	case <-time.After(s.wait):
	}
	s.turn.mu.Lock()
	replaced := mine != s.turn.now
	s.turn.mu.Unlock()
	if replaced {
		return errReplaced
	}
	err := s.screen.load(v)
	if err != nil {
		s.turn.mu.Lock()
		s.turn.over = s.turn.over || mine == s.turn.now
		s.turn.mu.Unlock()
	}
	return err
}

// may says whether a stop for this video is right: no other is on the TV. The turn's lock is held.
func (s *inTurn) may(video int) bool { return video == 0 || video == s.turn.now || s.turn.over }

func (s *inTurn) stop() {
	s.turn.mu.Lock()
	defer s.turn.mu.Unlock()
	if s.over = true; s.may(s.mine) {
		s.screen.stop()
	}
	if s.mine == s.turn.now {
		s.turn.over = true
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
	if s.over && s.mine == mine && s.may(mine) {
		stop()
	}
}

// endWait is how long the TVs of a broadcast may take to stop when the service is ending: what
// replaces it waits 5 s.
const endWait = 3 * time.Second
