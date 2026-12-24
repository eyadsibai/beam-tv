package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

// pollTV is a session for beam's own pipe: its power answers come from a script (the
// last repeats), and it notes the keys pressed and the wakes.
type pollTV struct {
	bareTV
	mu      sync.Mutex
	answers []error // nil: on; errOff: standby; anything else fails the poll
	polls   int
	keys    []device.Key
	wakes   int
	every   time.Duration
}

var errOff = errors.New("standby")

func (p *pollTV) PowerOn(ctx context.Context) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a := p.answers[min(p.polls, len(p.answers)-1)]
	p.polls++
	if a == errOff {
		return false, nil
	}
	return a == nil, a
}

func (p *pollTV) PollEvery() time.Duration { return p.every }

func (p *pollTV) Key(ctx context.Context, k device.Key) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if k == "nope" {
		return device.Errorf(device.ErrCantDo, "no HDMI-CEC key 'nope'")
	}
	p.keys = append(p.keys, k)
	return nil
}

func (p *pollTV) Power(ctx context.Context, on bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !on {
		panic("the pipe only wakes")
	}
	p.wakes++
	return nil
}

func pipeCommand(kind string, out, errOut io.Writer) *command {
	return &command{beam: &beam{stdout: out, stderr: errOut}, kind: kind}
}

// Lines in, JSON out: keys, enter and wake reach the TV; the rest is skipped; a command
// that fails is said and the pipe goes on; it ends with its input.
func TestSessionPipeLines(t *testing.T) {
	var out, errOut bytes.Buffer
	tv := &pollTV{answers: []error{nil}, every: time.Hour}
	in := strings.NewReader("key up\ntext hello\ndel 2\nmove 3 4\nenter\nkey nope\nkey\nbogus\nwake\nkey down")
	err := pipeCommand("cec", &out, &errOut).sessionPipe(context.Background(), tv, tv, linesOf(t, in), &out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"power\": \"Active\"}\n{\"ready\": true, \"keyboard\": false}\n"; out.String() != want {
		t.Errorf("out %q, want %q", out.String(), want)
	}
	if want := "cectv pipe: key: no HDMI-CEC key 'nope'\n"; errOut.String() != want {
		t.Errorf("err %q, want %q", errOut.String(), want)
	}
	if want := []device.Key{"up", "ENTER", "down"}; !equalKeys(tv.keys, want) || tv.wakes != 1 || tv.polls != 1 {
		t.Errorf("keys %q, wakes %d, polls %d", tv.keys, tv.wakes, tv.polls)
	}
}

func equalKeys(a, b []device.Key) bool {
	return strings.Join(keyStrings(a), ",") == strings.Join(keyStrings(b), ",")
}

func keyStrings(ks []device.Key) []string {
	var s []string
	for _, k := range ks {
		s = append(s, string(k))
	}
	return s
}

// lockedBuffer is a Buffer written by the pipe while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The power is asked every PollEvery and said only when it changes; a busy TV is asked
// again at the next poll.
func TestSessionPipePolls(t *testing.T) {
	var out lockedBuffer
	tv := &pollTV{answers: []error{nil, nil, device.Errorf(device.ErrBusy, "busy"), errOff}, every: 20 * time.Millisecond}
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- pipeCommand("cec", &out, io.Discard).sessionPipe(context.Background(), tv, tv, linesOf(t, r), &out)
	}()
	want := "{\"power\": \"Active\"}\n{\"ready\": true, \"keyboard\": false}\n{\"power\": \"Standby\"}\n"
	for end := time.Now().Add(5 * time.Second); out.String() != want && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, want) || strings.Count(got, "\n") != 3 {
		t.Errorf("out %q, want %q", got, want)
	}
}

// The first answer must come: a TV that can't say ends the pipe at once, with nothing
// said on out. Later, only a busy TV is asked again; anything else ends it too.
func TestSessionPipeEnds(t *testing.T) {
	var out bytes.Buffer
	busy := device.Errorf(device.ErrBusy, "the adapter is busy")
	tv := &pollTV{answers: []error{busy}, every: time.Hour}
	if err := pipeCommand("cec", &out, io.Discard).sessionPipe(context.Background(), tv, tv, linesOf(t, strings.NewReader("key up\n")), &out); err != busy || out.Len() != 0 || len(tv.keys) != 0 {
		t.Errorf("first poll busy: %v, out %q, keys %q", err, out.String(), tv.keys)
	}
	gone := device.Errorf(device.ErrNoAnswer, "cec-client didn't answer (pow) within 2s")
	tv = &pollTV{answers: []error{nil, gone}, every: 10 * time.Millisecond}
	r, w := io.Pipe()
	defer w.Close()
	if err := pipeCommand("cec", &out, io.Discard).sessionPipe(context.Background(), tv, tv, linesOf(t, r), &out); err != gone {
		t.Errorf("a later poll failing: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tv = &pollTV{answers: []error{nil}, every: time.Hour}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	r2, w2 := io.Pipe()
	defer w2.Close()
	if err := pipeCommand("cec", io.Discard, io.Discard).sessionPipe(ctx, tv, tv, linesOf(t, r2), io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("ctx done: %v", err)
	}
}

// idleTV is a pollTV that holds an adapter (device.Idler): it notes each release.
type idleTV struct {
	*pollTV
	after    time.Duration
	released int
}

func (s *idleTV) IdleAfter() time.Duration { return s.after }

func (s *idleTV) Release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.released++
}

func (s *idleTV) releases() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.released
}

// A session that holds the adapter lets it go once the pipe hasn't used it for its
// IdleAfter (the first poll counts as a use), and only then: lines and polls in time keep it.
func TestSessionPipeIdle(t *testing.T) {
	var out, errOut bytes.Buffer
	tv := &idleTV{pollTV: &pollTV{answers: []error{nil}, every: time.Hour}, after: 150 * time.Millisecond}
	in, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- pipeCommand("cec", &out, &errOut).sessionPipe(context.Background(), tv, tv, linesOf(t, in), &out)
	}()
	for i := 0; i < 4; i++ { // a key every 50 ms: never idle
		time.Sleep(50 * time.Millisecond)
		io.WriteString(w, "key up\n")
	}
	if n := tv.releases(); n != 0 {
		t.Errorf("released %d times while in use", n)
	}
	time.Sleep(400 * time.Millisecond)
	if n := tv.releases(); n != 1 {
		t.Errorf("released %d times once idle, want 1", n)
	}
	io.WriteString(w, "bogus\n") // a line it skips isn't a use
	time.Sleep(300 * time.Millisecond)
	if n := tv.releases(); n != 1 {
		t.Errorf("released %d times, want 1", n)
	}
	io.WriteString(w, "key down\n")
	time.Sleep(400 * time.Millisecond)
	if n := tv.releases(); n != 2 {
		t.Errorf("released %d times after the next key, want 2", n)
	}
	w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// drainedReader gives its lines, then signals that they've all been read (drained) and
// blocks until stop closes: the pipe then has every line waiting.
type drainedReader struct {
	r       io.Reader
	drained chan struct{}
	stop    chan struct{}
	once    sync.Once
}

func (d *drainedReader) Read(b []byte) (int, error) {
	n, err := d.r.Read(b)
	if n > 0 {
		return n, nil
	}
	d.once.Do(func() { close(d.drained) })
	<-d.stop
	return 0, err
}

// orderTV is a pollTV whose first poll waits until every line is waiting, and which notes
// how many polls each key came after.
type orderTV struct {
	*pollTV
	drained    chan struct{}
	pollsAtKey []int
}

func (o *orderTV) PowerOn(ctx context.Context) (bool, error) {
	select {
	case <-o.drained:
	case <-ctx.Done(): // the lines never came: the test fails, rather than hang
		return false, ctx.Err()
	}
	return o.pollTV.PowerOn(ctx)
}

func (o *orderTV) Key(ctx context.Context, k device.Key) error {
	o.mu.Lock()
	o.pollsAtKey = append(o.pollsAtKey, o.polls)
	o.mu.Unlock()
	return o.pollTV.Key(ctx, k)
}

// A line that has come goes before a poll that's due, as cectv's queue was read first:
// with 20 lines waiting and the poll timer long fired, every key comes after the first
// poll alone. (Taken in either order, at random, they'd interleave.)
func TestSessionPipeLinesFirst(t *testing.T) {
	var out, errOut bytes.Buffer
	in := &drainedReader{r: strings.NewReader(strings.Repeat("key up\n", 20)), drained: make(chan struct{}),
		stop: make(chan struct{})}
	defer close(in.stop)
	tv := &orderTV{pollTV: &pollTV{answers: []error{nil}, every: time.Nanosecond}, drained: in.drained}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- pipeCommand("cec", &out, &errOut).sessionPipe(ctx, tv, tv, linesOf(t, in), &out) }()
	end := time.Now().Add(10 * time.Second)
	for {
		tv.mu.Lock()
		n := len(tv.pollsAtKey)
		tv.mu.Unlock()
		if n == 20 || time.Now().After(end) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	for i, n := range tv.pollsAtKey {
		if n != 1 {
			t.Fatalf("key %d came after %d polls: %v", i+1, n, tv.pollsAtKey)
		}
	}
	if len(tv.pollsAtKey) != 20 {
		t.Errorf("%d keys", len(tv.pollsAtKey))
	}
}

// stopTV is a pollTV whose key is cut short by Ctrl-C (ctx done while it waits).
type stopTV struct {
	*pollTV
	cancel context.CancelFunc
}

func (s *stopTV) Key(ctx context.Context, k device.Key) error {
	s.cancel()
	<-ctx.Done()
	return ctx.Err()
}

// Stopped mid-command, the pipe ends saying nothing: no "key: context canceled".
func TestSessionPipeStopped(t *testing.T) {
	var out, errOut bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tv := &stopTV{pollTV: &pollTV{answers: []error{nil}, every: time.Hour}, cancel: cancel}
	err := pipeCommand("cec", &out, &errOut).sessionPipe(ctx, tv, tv, linesOf(t, strings.NewReader("key up\nkey down\n")), &out)
	if !errors.Is(err, context.Canceled) || errOut.Len() != 0 {
		t.Errorf("%v, said %q", err, errOut.String())
	}
}

// linesOf is in as the pipe's commands; no key is ever too old for these tests.
func linesOf(t *testing.T, in io.Reader) <-chan keypress.Line {
	t.Helper()
	lines, stop := keypress.New(func(cmd string) { t.Errorf("%s: dropped", cmd) }).Lines(in)
	t.Cleanup(stop)
	return lines
}
