package keypress

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) {
	os.Unsetenv("BEAM_TEST_KEY_WAIT")
	testguard.Main(m)
}

// told is what the person was told of the presses.
type told struct {
	mu   sync.Mutex
	said []string
}

func (s *told) say(what string) { s.mu.Lock(); defer s.mu.Unlock(); s.said = append(s.said, what) }

func (s *told) all() string { s.mu.Lock(); defer s.mu.Unlock(); return strings.Join(s.said, " ") }

func (s *told) wait(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); s.all() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("said %q, want %q", s.all(), want)
		}
	}
}

var bg = context.Background()

func ago(d time.Duration) time.Time { return time.Now().Add(-d) }

// A press goes out while it's fresh; an old one never does. What has no press is never late.
func TestGo(t *testing.T) {
	var s told
	p := New(s.say)
	fresh := p.At("key", time.Now())
	if err := Go(fresh.In(bg)); err != nil || fresh.Late() {
		t.Error("a fresh key: ", err)
	}
	old := p.At("click", ago(Wait))
	if err := Go(old.In(bg)); !errors.Is(err, ErrLate) || !old.Late() {
		t.Error("an old one: ", err)
	}
	s.wait(t, "click")
	var none *Press
	if err := Go(none.In(bg)); err != nil || none.Late() {
		t.Error("no press: ", err)
	}
	none.Done()
}

// The person is told as soon as a press is too late, though nothing asks about it; not of one that
// went, or was done with some other way.
func TestSaidAtOnce(t *testing.T) {
	var s told
	p := New(s.say)
	p.wait = 200 * time.Millisecond
	gone, refused := p.At("gone", time.Now()), p.At("refused", time.Now())
	if err := Go(gone.In(bg)); err != nil {
		t.Skip("this computer is too slow just now")
	}
	refused.Done()
	stuck := p.At("stuck", time.Now())
	s.wait(t, "stuck")
	if err := Go(stuck.In(bg)); !errors.Is(err, ErrLate) {
		t.Error("said to be dropped, and it goes out: ", err)
	}
	if gone.Late() || refused.Late() {
		t.Error("late, though it was handled")
	}
}

// It's said once for a burst: again once a key went through, or after a while.
func TestSaidOnceForABurst(t *testing.T) {
	var s told
	p := New(s.say)
	drop := func(what string, made time.Time) { Go(p.At(what, made).In(bg)) }
	for range 5 {
		drop("a", ago(Wait))
	}
	s.wait(t, "a")
	drop("b", ago(Wait)) // pressed before it was said, too
	Go(p.At("c", time.Now()).In(bg))
	drop("d", ago(Wait)) // one went, but this is still from before
	p.mu.Lock()
	p.said = ago(2 * Wait)
	p.mu.Unlock()
	drop("e", ago(Wait)) // from after it, and one went between
	s.wait(t, "a e")
	p.mu.Lock()
	p.said = ago(2 * Wait)
	p.mu.Unlock()
	drop("f", ago(Wait)) // none did, and it's still on screen
	p.mu.Lock()
	p.said = ago(again)
	p.mu.Unlock()
	drop("g", ago(Wait))
	s.wait(t, "a e g")
	p.End()
	p.mu.Lock()
	p.said = time.Time{}
	p.mu.Unlock()
	drop("h", ago(Wait))
	if s.all() != "a e g" {
		t.Errorf("said %q", s.all())
	}
}

// A press made before its connection was open may be older, but not by much; one made after it may not.
func TestOpening(t *testing.T) {
	p := New(func(string) {})
	opened := Opening(p.In(bg))
	during, tooOld := p.At("key", ago(OpenWait-Wait)), p.At("key", ago(OpenWait))
	if err := Go(tooOld.In(bg)); !errors.Is(err, ErrLate) {
		t.Error("older than an opening may take: ", err)
	}
	opened()
	if err := Go(during.In(bg)); err != nil {
		t.Error("pressed before it was open: ", err)
	}
	p.mu.Lock()
	p.opened = ago(2 * Wait)
	p.mu.Unlock()
	if err := Go(p.At("key", ago(Wait)).In(bg)); !errors.Is(err, ErrLate) {
		t.Error("pressed since: ", err)
	}
	Opening(bg)() // no remote: nothing to note
}

// The commands come in order, while nobody takes them; what's typed has no press, so it's never late.
func TestLines(t *testing.T) {
	var s told
	p := New(s.say)
	p.wait = 100 * time.Millisecond
	r, w := io.Pipe()
	lines, stop := p.Lines(r)
	defer stop()
	in := []string{"key UP\n", "text key a\n", "click\n", "enter\n", "move 1 2\n", "del 2\n", "scroll 1\n", "wake\n", "seek 3\n", "key"}
	for _, l := range in {
		io.WriteString(w, l) // returns once it's read, though nobody took it
	}
	w.Close()
	time.Sleep(500 * time.Millisecond) // all of them are too old by now, and it has been said
	var got, late []string
	for l := range lines {
		got = append(got, l.Text)
		if l.Late() {
			late = append(late, l.Text)
		}
		l.Done()
	}
	if !reflect.DeepEqual(got, in) {
		t.Errorf("got %q", got)
	}
	if want := []string{"key UP\n", "click\n", "move 1 2\n", "scroll 1\n", "key"}; !reflect.DeepEqual(late, want) {
		t.Errorf("dropped %q, want %q", late, want)
	}
	if said := s.all(); said == "" || strings.Contains(said, " ") {
		t.Errorf("said %q, want one of them", said)
	}
}

// Once stopped, the rest of a file is whoever reads it next's.
func TestLinesStopped(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	lines, stop := New(func(string) {}).Lines(r)
	io.WriteString(w, "enter\n")
	<-lines
	stop()
	if _, ok := <-lines; ok { // closed once the reading has ended
		t.Error("a line nobody gave")
	}
	io.WriteString(w, "enter\n")
	b := make([]byte, 10)
	if n, _ := r.Read(b); string(b[:n]) != "enter\n" {
		t.Errorf("the next reader got %q", b[:n])
	}
}

// A press whose remote was cut off isn't handed over, however quick it was.
func TestAPressEndsWithItsContext(t *testing.T) {
	p := New(func(string) {})
	defer p.End()
	k := p.At("up", time.Now())
	defer k.Done()
	why := errors.New("the pass has ended")
	ctx, end := context.WithCancelCause(k.In(context.Background()))
	end(why)
	if err := Go(ctx); err != why {
		t.Errorf("Go: %v", err)
	}
	if err := Go(p.At("up", time.Now()).In(context.Background())); err != nil {
		t.Errorf("the next: %v", err)
	}
}
