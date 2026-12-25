package caster

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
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
	gave given // what it was handed, for the screens that stop only that

	loading chan struct{} // held while a video is handed over

	mu     sync.Mutex // held while a stop is sent, so that the next video comes after it
	now    int
	landed bool    // the TV took that one
	over   bool    // that one was stopped, or the TV didn't take it
	owed   bool    // an older one wasn't stopped, as that one was to come in its place
	on     *inTurn // the screen whose video the TV took last, if it wasn't stopped since
}

// loadWait is as long as a Cast device may take to take a video.
const loadWait = 45 * time.Second

var errReplaced = errors.New("Something else was sent to this TV")

// screen is a TV's screen, in its turn.
func (t *turns) screen(host string, s screen) screen {
	in := &inTurn{screen: s, turn: t.at(host), wait: cmp.Or(t.wait, loadWait)}
	if d, ok := s.(*dlnaScreen); ok {
		d.unlessOver = in.unlessOver
	}
	if k, ok := s.(interface{ knows(*given) }); ok {
		k.knows(&in.turn.gave)
	}
	return in
}

func (t *turns) at(host string) *turn {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.of == nil {
		t.of = map[string]*turn{}
	}
	if t.of[host] == nil {
		t.of[host] = &turn{loading: make(chan struct{}, 1)}
	}
	return t.of[host]
}

// free waits until no video is being handed to a TV, for one whose load mustn't be what waits.
func (t *turns) free(ctx context.Context, host string) {
	is := t.at(host)
	select {
	case is.loading <- struct{}{}:
		<-is.loading
	case <-time.After(cmp.Or(t.wait, loadWait)):
	case <-ctx.Done():
	}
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
	s.mine, s.over, s.turn.over, s.turn.landed = mine, false, false, false
	s.turn.mu.Unlock()
	ctx := v.until
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case s.turn.loading <- struct{}{}:
		defer func() { <-s.turn.loading }()
	case <-time.After(s.wait):
	case <-ctx.Done():
	}
	s.turn.mu.Lock()
	replaced := mine != s.turn.now
	s.turn.mu.Unlock()
	if replaced {
		return cmp.Or(ctx.Err(), errReplaced)
	}
	if ctx.Err() != nil { // given up on before it was sent: as one the TV didn't take
		s.turn.mu.Lock()
		defer s.turn.mu.Unlock()
		s.untaken(mine)
		return ctx.Err()
	}
	err := s.screen.load(v)
	s.turn.mu.Lock()
	defer s.turn.mu.Unlock()
	if err == nil && mine == s.turn.now {
		s.turn.landed, s.turn.on, s.turn.owed = true, s, false
	} else if err != nil {
		s.untaken(mine)
	}
	return err
}

// untaken is for a video the TV didn't take, or that wasn't sent after all: unless a newer one has
// come since, what's on the TV is stopped when a stop for it was held back, or when it's this
// screen's own. The turn's lock is held.
func (s *inTurn) untaken(mine int) {
	if mine != s.turn.now {
		return
	}
	s.turn.landed, s.turn.over = false, true
	switch {
	case s.turn.on == s: // its own is still on
		s.screen.stopOurs()
		s.turn.on = nil
	case s.turn.owed: // the older one is, another screen's: ours all the same
		s.screen.stopOurs()
		s.turn.on = nil
	}
	s.turn.owed = false
}

// may says whether a stop for this video is right: no other is on the TV. The turn's lock is held.
func (s *inTurn) may(video int) bool { return video == 0 || video == s.turn.now || s.turn.over }

func (s *inTurn) stop()     { s.stops(screen.stop) }
func (s *inTurn) stopOurs() { s.stops(screen.stopOurs) }

func (s *inTurn) stops(stop func(screen)) {
	s.turn.mu.Lock()
	defer s.turn.mu.Unlock()
	if s.over = true; s.may(s.mine) {
		stop(s.screen)
		s.turn.owed, s.turn.on = false, nil
	} else {
		s.heldBack()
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
	switch {
	case !s.over || s.mine != mine:
	case s.may(mine):
		stop()
		s.turn.owed, s.turn.on = false, nil
	default:
		s.heldBack()
	}
}

// heldBack remembers a stop that wasn't sent, as a newer video was to come: if that one isn't
// taken, the stop is owed. The turn's lock is held.
func (s *inTurn) heldBack() {
	if !s.turn.landed {
		s.turn.owed = true
	}
}

// endWait is how long the TVs of a broadcast may take to stop when the service is ending: what
// replaces it waits 5 s.
const endWait = 3 * time.Second

// given is what a TV was handed last, by any screen of it: if one of these is on it, that's ours.
type given struct {
	mu sync.Mutex
	of []gave
}

// gave is a video's address, and the part of it that only this service has: "" for one elsewhere, and
// for a YouTube video, whose address is its id.
type gave struct{ url, token string }

// givenKept is how many are remembered: a TV has the last, or one of the few before it, when it didn't
// take that.
const givenKept = 16

func (g *given) add(url, token string) {
	if g == nil { // (a screen by itself, in the tests)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.of = append(g.of, gave{url, token}); len(g.of) > givenKept {
		g.of = g.of[1:]
	}
}

// urls are their addresses, the newest last.
func (g *given) urls() []any {
	urls := []any{}
	if g != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, v := range g.of {
			urls = append(urls, v.url)
		}
	}
	return urls
}

// ours is whether uri, as a TV names what's on it, is one of them for certain. A TV may give an address
// back in another form (escaped, say): the token tells all the same.
func (g *given) ours(uri string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return uri != "" && slices.ContainsFunc(g.of, func(v gave) bool {
		return uri == v.url || v.token != "" && strings.Contains(uri, v.token)
	})
}
