package caster

import (
	"context"
	"io"
	"slices"
	"sync"
	"time"
)

// sharing is one ffmpeg for every TV in a broadcast that plays the same format, so a video is
// converted once, however many play it. What it makes stays in memory for each TV to read at its
// own pace: all of it from the start for a while, as TVs come a little apart and some fetch the
// start twice; then what the slowest still has to read. ffmpeg waits while too much is held, so
// a paused broadcast holds it too, and a TV that stops reading while the others wait is let go.
// When no TV reads it any more, it ends: one that comes back then has a conversion of its own.
type sharing struct {
	convert *Conversion
	env     []string // ffmpeg's (ffmpegEnv)
	server  *Server  // whose relays ffmpeg reads (nil: none)
	at      float64
	expect  [][]string // each TV that will fetch it, by its addresses
	log     func(level, line string)

	join   time.Duration // how long the start is kept
	stuck  time.Duration // how long a TV may stop reading while others wait
	window int           // the bytes held for the slowest
	tick   time.Duration // how often the times are looked at

	mu       sync.Mutex
	changed  *sync.Cond
	buf      []byte // from base on
	base     int
	readers  []*reader
	came     map[string]bool // the addresses that have fetched it
	finished map[string]bool // and those that read it to its end
	alone    map[string]bool // those that came after its start had gone, with a conversion of their own
	lost     map[string]bool // of those, the ones whose own broke off the last time
	started  time.Time
	unread   time.Time          // since when no TV has been reading it
	cancel   context.CancelFunc // ends ffmpeg
	done     bool
	failed   bool // ffmpeg didn't get to the end of the video
	killed   bool
	paused   bool
}

// reader is a TV's place in it.
type reader struct {
	from string
	kick func() // ends what it's being sent
	pos  int
	last time.Time // when it last took something
}

const sharedStep = 4 << 20 // the start goes in steps: each copies the rest

func share(c *Conversion, from *Server, at float64, expect [][]string, log func(level, line string)) *sharing {
	var env []string
	if from != nil {
		env = from.ffmpegEnv(c)
	}
	s := &sharing{convert: c, env: env, server: from, at: at, expect: expect, log: log, join: 30 * time.Second, stuck: 20 * time.Second,
		window: 64 << 20, tick: time.Second, came: map[string]bool{}, finished: map[string]bool{}, alone: map[string]bool{}, lost: map[string]bool{}}
	s.changed = sync.NewCond(&s.mu)
	return s
}

// attach is a new reader, from the start; the first one starts ffmpeg. nil when the start has
// gone.
func (s *sharing) attach(from string, kick func()) *reader {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.base > 0 || s.killed {
		return nil
	}
	if s.started.IsZero() {
		s.started = time.Now()
		ctx, cancel := context.WithCancel(context.Background())
		s.cancel = cancel
		go s.run(ctx)
	}
	s.came[from] = true
	r := &reader{from: from, kick: kick, last: time.Now()}
	s.readers = append(s.readers, r)
	return r
}

func (s *sharing) run(ctx context.Context) {
	beat := make(chan struct{})
	go func() { // the waits below look at the time too
		t := time.NewTicker(s.tick)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				s.changed.Broadcast()
			case <-beat:
				return
			}
		}
	}()
	read := s.server.readRelays(s.convert)
	_, err := s.convert.run(ctx, s.env, s, s.at, s.log)
	read() // ffmpeg has ended
	close(beat)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done, s.failed = true, err != nil
	s.changed.Broadcast()
}

// Write takes what ffmpeg made, once there's room for it.
func (s *sharing) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room(); s.killed {
		return 0, errHungUp
	}
	s.buf = append(s.buf, p...)
	s.changed.Broadcast()
	return len(p), nil
}

// holding says whether the start is still kept, for TVs that haven't fetched it or will again.
func (s *sharing) holding() bool {
	since := time.Since(s.started)
	all := !slices.ContainsFunc(s.expect, func(tv []string) bool {
		return !slices.ContainsFunc(tv, func(ip string) bool { return s.came[plainIP(ip)] })
	})
	return len(s.buf) < 4*s.window && (since < s.join || !all && since < 2*s.join)
}

// room waits until there's room for more, and drops what every TV has read.
func (s *sharing) room() {
	for !s.killed {
		slowest := s.base + len(s.buf)
		if len(s.readers) == 0 {
			slowest = s.base
		}
		for _, r := range s.readers {
			slowest = min(slowest, r.pos)
		}
		holding := s.holding()
		if !holding && slowest-s.base >= sharedStep {
			s.buf = append([]byte(nil), s.buf[slowest-s.base:]...)
			s.base = slowest
		}
		head := s.base + len(s.buf)
		if head-slowest < s.window {
			return
		}
		// Full. With no TV left to read it, after a while for one to come back, it ends
		if len(s.readers) == 0 && !s.paused && !holding && time.Since(s.unread) > s.stuck {
			s.log("INFO", "no TV in the broadcast reads the stream any more; ending its conversion")
			s.retire()
			continue
		}
		// One that has stopped reading, while another has read it all and waits, is let go
		waits := slices.ContainsFunc(s.readers, func(r *reader) bool { return r.pos == head })
		if i := slices.IndexFunc(s.readers, func(r *reader) bool { return r.pos == slowest }); waits && !s.paused && !holding &&
			time.Since(s.readers[i].last) > s.stuck {
			s.log("INFO", "a TV in the broadcast stopped reading the stream; letting it go")
			s.readers[i].kick()
			s.readers = slices.Delete(s.readers, i, i+1)
			continue
		}
		s.changed.Wait()
	}
}

// read sends a TV the stream from its start, as ffmpeg makes it, until it ends, ctx is done, or
// the TV hangs up or is let go.
func (s *sharing) read(ctx context.Context, r *reader, to io.Writer) {
	defer context.AfterFunc(ctx, func() { s.mu.Lock(); s.changed.Broadcast(); s.mu.Unlock() })()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.readers = slices.DeleteFunc(s.readers, func(x *reader) bool { return x == r }); len(s.readers) == 0 {
			s.unread = time.Now()
		}
		s.changed.Broadcast()
	}()
	chunk := make([]byte, 1<<16)
	for {
		s.mu.Lock()
		for ctx.Err() == nil && !s.killed && !s.done && r.pos == s.base+len(s.buf) {
			s.changed.Wait()
		}
		if ctx.Err() != nil || s.killed || !slices.Contains(s.readers, r) {
			s.mu.Unlock()
			return
		}
		n := copy(chunk, s.buf[r.pos-s.base:])
		if n == 0 { // ffmpeg is done, and it has it all
			s.finished[r.from] = s.finished[r.from] || !s.failed
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		if _, err := to.Write(chunk[:n]); err != nil {
			return
		}
		s.mu.Lock()
		r.pos, r.last = r.pos+n, time.Now()
		s.changed.Broadcast()
		s.mu.Unlock()
	}
}

// pause says that the broadcast is paused, when no TV reads and none is stuck, or that it goes
// on, when each starts afresh.
func (s *sharing) pause(paused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused, s.unread = paused, time.Now()
	for _, r := range s.readers {
		r.last = time.Now()
	}
	s.changed.Broadcast()
}

// kill ends it, for good.
func (s *sharing) kill() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retire()
}

// retire ends it, for good. The lock is held.
func (s *sharing) retire() {
	s.killed, s.done = true, true
	if s.cancel != nil {
		s.cancel()
	}
	s.buf = nil
	s.changed.Broadcast()
}

// goesAlone notes that a TV came after the start had gone, for a conversion of its own: how this
// one ends is no longer that TV's.
func (s *sharing) goesAlone(from string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alone[from] = true
}

// endsAlone notes how a TV's own conversion ended: whether it broke off.
func (s *sharing) endsAlone(from string, brokeOff bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lost[from] = brokeOff
}

// finish notes that a TV has had it all, from a conversion of its own.
func (s *sharing) finish(from string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished[from] = true
}

// end says how the stream ended for a TV: brokeOff when the ffmpeg it read stopped partway (its
// own, for one that has one), all when the TV has had all of it.
func (s *sharing) end(addresses []string) (brokeOff, all bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	has := func(m map[string]bool) bool {
		return slices.ContainsFunc(addresses, func(ip string) bool { return m[plainIP(ip)] })
	}
	if has(s.alone) {
		brokeOff = has(s.lost)
	} else {
		brokeOff = s.done && s.failed && !s.killed
	}
	return brokeOff, has(s.finished)
}
