package mqtt

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// counted counts what a device is asked for.
type counted struct{ reads, writes atomic.Int32 }

func (d *counted) Revision() string { return "one" }

func (d *counted) Observe(context.Context) map[string]string {
	d.reads.Add(1)
	return map[string]string{"power": "ON"}
}

func (d *counted) Set(context.Context, string, string) error {
	d.writes.Add(1)
	return nil
}

// countingBus is a session that a test can write to and look at while the bridge runs.
type countingBus struct {
	sync.Mutex
	topics   []string
	sent     int
	retained map[string]string
	ready    chan struct{}
	once     sync.Once
	messages chan Message
	lost     chan struct{}
}

func (b *countingBus) Publish(_ context.Context, topic, payload string, _ bool) error {
	b.Lock()
	defer b.Unlock()
	b.sent++
	b.retained[topic] = payload
	if payload == "online" && strings.Count(topic, "/") == 2 {
		b.once.Do(func() { close(b.ready) })
	}
	return nil
}

func (b *countingBus) Subscribe(_ context.Context, topics []string) error {
	b.Lock()
	defer b.Unlock()
	b.topics = topics
	return nil
}

func (b *countingBus) Messages() <-chan Message { return b.messages }

func (b *countingBus) Lost() <-chan struct{} { return b.lost }

func (b *countingBus) Close() {}

func (b *countingBus) published() int {
	b.Lock()
	defer b.Unlock()
	return b.sent
}

func (b *countingBus) command(t *testing.T) string {
	t.Helper()
	b.Lock()
	defer b.Unlock()
	for _, topic := range b.topics {
		if strings.HasSuffix(topic, "/power/set") {
			return topic
		}
	}
	t.Fatal("no command topic")
	return ""
}

// served runs a bridge for d until the test ends. Its result comes out of done.
func served(t *testing.T, d Device, notify func(string)) (*countingBus, context.CancelFunc, chan error) {
	t.Helper()
	sandbox(t)
	e := Export{Kind: "tv", Name: "den"}
	x, err := Review(Profile{Broker: "mqtts://broker.example:8883", Export: []Export{e}}, filepath.Join(t.TempDir(), "discovery.json"),
		[]Target{{Export: e, Device: d, Fields: []Field{{Key: "power", Component: "switch", Writable: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	x.notify = notify
	b := &countingBus{retained: map[string]string{}, ready: make(chan struct{}), messages: make(chan Message), lost: make(chan struct{})}
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	done := make(chan error, 1)
	go func() { done <- x.Serve(ctx, b, time.Minute) }()
	select {
	case <-b.ready:
	case err := <-done:
		t.Fatal("ended before it was online:", err)
	case <-time.After(5 * time.Second):
		t.Fatal("never online")
	}
	return b, stop, done
}

// Home Assistant says when it's back. Anyone may say so a hundred times: that must not ask the
// devices, or write to the broker, a hundred times.
func TestManyBirthsAreOneRound(t *testing.T) {
	d := &counted{}
	b, _, _ := served(t, d, nil)
	reads, sent := d.reads.Load(), b.published()
	for range 100 {
		b.messages <- Message{Topic: birth, Payload: "online", At: time.Now()}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := d.reads.Load() - reads; got < 1 || got > 3 {
		t.Errorf("asked the device %d times", got)
	}
	if got := b.published() - sent; got < 1 || got > 12 {
		t.Errorf("published %d times", got)
	}
}

// One that comes too soon after another is answered later, not never.
func TestBirthSoonAfterAnotherIsAnsweredLater(t *testing.T) {
	was := birthsApart
	birthsApart = 300 * time.Millisecond
	t.Cleanup(func() { birthsApart = was })
	d := &counted{}
	b, stop, done := served(t, d, nil)
	defer func() { stop(); <-done }()
	reads := d.reads.Load()
	for range 2 {
		b.messages <- Message{Topic: birth, Payload: "online", At: time.Now()}
	}
	b.messages <- Message{}
	if got := d.reads.Load() - reads; got > 1 {
		t.Errorf("asked %d times at once", got)
	}
	for end := time.Now().Add(5 * time.Second); d.reads.Load()-reads < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the second one was never answered")
		}
	}
}

// Refused commands go to the journal. Whoever sends them must not be able to fill it.
func TestManyRefusedCommandsAreOneLine(t *testing.T) {
	var lines atomic.Int32
	b, _, _ := served(t, &counted{}, func(string) { lines.Add(1) })
	topic := b.command(t)
	for range 300 {
		b.messages <- Message{Topic: topic, Payload: "nonsense", At: time.Now()}
	}
	b.messages <- Message{Topic: "unknown", At: time.Now()} // the last one before it was handled
	if got := lines.Load(); got != 1 {
		t.Errorf("%d lines for the same refused command", got)
	}
}
