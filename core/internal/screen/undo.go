package screen

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"
)

// How long each part of putting the desktop back may take. No signal ends that, so a program
// that never answers mustn't hold the terminal: what wasn't done by then is told, and left.
const (
	monitorLimit = 10 * time.Second
	soundLimit   = 10 * time.Second
	unitsLimit   = 30 * time.Second // Sunshine takes some 10 s to stop while Moonlight is connected
	filesLimit   = 10 * time.Second
	stopLimit    = unitLimit + 10*time.Second // Sunshine again, while nobody waits for the terminal
)

// What's put back, as the messages call it.
const (
	theMonitors = "the monitors"
	theSound    = "the sound"
	theStream   = "the screen from before"
	ownSunshine = "your own Sunshine"
	theApp      = "what the TV showed"
)

// undoList is what puts the desktop back, built up as a screen is started: each entry goes
// on before its step is taken (a step that was interrupted may have happened), so each must
// look at what's there and do nothing when there's nothing to undo. The last entry runs first.
type undoList []undo

type undo struct {
	what  func() string // what it puts back; "" when that's nothing to speak of
	limit time.Duration
	do    func(ctx context.Context)
}

func (u *undoList) add(limit time.Duration, what func() string, do func(ctx context.Context)) {
	*u = append(*u, undo{what, limit, do})
}

// named is the what of an undo that always has something to put back.
func named(what string) func() string { return func() string { return what } }

// undo says that the command failed and what's put back, and does that, also after the
// signal that ended ctx.
func (s *Screen) undo(ctx context.Context, failed string, list *undoList) {
	var what []string
	for _, u := range slices.Backward(*list) {
		if w := u.what(); w != "" {
			what = append(what, w)
		}
	}
	if len(what) > 0 {
		failed += "; putting back " + listed(what)
	}
	s.warn("%s", failed)
	ctx = later(ctx)
	for _, u := range slices.Backward(*list) {
		s.within(ctx, u.limit, u.what(), u.do)
	}
	*list = nil
}

// Nudged says what Beam is still at, when a signal asks it to end once more. (It may be
// called at any time, by another goroutine.)
func (s *Screen) Nudged() {
	if now := s.waits.Load(); now != nil {
		s.warn("still putting things back, waiting for %s", *now)
	}
}

// limited is how long a lock wait is: less in tests.
func (s *Screen) limited(d time.Duration) time.Duration {
	if s.hurry > 0 {
		return time.Duration(float64(d) * s.hurry)
	}
	return d
}

// withTimeout keeps production deadlines unchanged. A fake-world test can
// supply a deadline that expires when the fake reports a non-answer.
func (s *Screen) withTimeout(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if s.testTimeout != nil {
		return s.testTimeout(ctx, limit)
	}
	return context.WithTimeout(ctx, limit)
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// listed is a, b and c.
func listed(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// within does one part of putting things back, for so long at most, and says whether that was
// enough. (A signal isn't a lack of time: through does the part again then.)
func (s *Screen) within(ctx context.Context, limit time.Duration, what string, do func(ctx context.Context)) bool {
	if late(ctx) {
		now := or(what, "Sunshine") + " (" + limit.String() + " at most)"
		s.waits.Store(&now)
		defer s.waits.Store(nil)
	}
	short, stop := s.withTimeout(ctx, limit)
	defer stop()
	do(short)
	if short.Err() == nil {
		return true
	}
	if ctx.Err() == nil && what != "" {
		s.notBack(what)
	}
	return false
}

func (s *Screen) notBack(what string) {
	s.warn("couldn't put back %s: no answer in time (rimokon screen off tries again)", what)
}

// through does a step that must be done even if a signal comes: the program running then is
// cut short and the step done again (so it must be one that can be), without the signal.
// What takes long in it has a limit of its own (within). cut is called first if one came.
func through(ctx context.Context, cut func(), step func(ctx context.Context)) {
	if ctx.Err() == nil {
		step(ctx)
		if ctx.Err() == nil {
			return
		}
	}
	if cut != nil {
		cut()
	}
	step(later(ctx))
}

// later is ctx for what's done after a signal too, or after a failure: neither this signal nor
// the next ends it.
func later(ctx context.Context) context.Context {
	return context.WithValue(context.WithoutCancel(ctx), lateKey{}, true)
}

type lateKey struct{}

// late says whether ctx is later's: nobody waits for the screen any more, only for the terminal.
func late(ctx context.Context) bool { return ctx.Value(lateKey{}) != nil }

// keepNotes is an undo that gives files back what's in them now, or their absence. But of
// what couldn't be put back the note stays, for off to go by.
func (s *Screen) keepNotes(paths ...string) func(context.Context) {
	type kept struct {
		path string
		text []byte
		mode os.FileMode
		at   time.Time
	}
	var was []kept
	for _, p := range paths {
		k := kept{path: p}
		if st, err := os.Stat(p); err == nil {
			k.text, err = os.ReadFile(p)
			if err != nil {
				continue // not readable: nothing here will write it either
			}
			k.mode, k.at = st.Mode().Perm(), st.ModTime()
			if k.text == nil {
				k.text = []byte{}
			}
		}
		was = append(was, k)
	}
	return func(context.Context) {
		for _, k := range was {
			if k.path == s.outFile() && s.left != "" { // also in place of a note of one that's gone
				note(k.path, s.left)
				continue
			}
			if k.text == nil {
				switch {
				case k.path == s.sinkFile() && s.mute:
				default:
					os.Remove(k.path)
				}
			} else if now, err := os.ReadFile(k.path); err != nil || string(now) != string(k.text) {
				os.WriteFile(k.path, k.text, k.mode)
			}
			if k.text != nil { // the command that started that stream may still wait for the TV (taken)
				os.Chtimes(k.path, k.at, k.at)
			}
		}
	}
}
