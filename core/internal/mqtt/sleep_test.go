package mqtt

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

// asleep moves a time's wall clock back and leaves the clock that stands still while the computer
// sleeps: what a time from before the sleep looks like after it.
func asleep(at time.Time, slept time.Duration) time.Time {
	wall := (*uint64)(unsafe.Pointer(&at))
	*wall -= uint64(slept/time.Second) << 30
	return at
}

func TestCommandFromBeforeASleepIsOld(t *testing.T) {
	at := asleep(time.Now(), time.Hour)
	if wall := time.Now().Round(0).Sub(at.Round(0)); wall < time.Hour || time.Since(at) > time.Second {
		t.Fatal("this isn't a time from before a sleep:", wall, time.Since(at))
	}
	if (Message{At: at}).fresh() {
		t.Fatal("ran a command from an hour ago")
	}
}

// A command may also have waited in the broker or on the way, and come only after the sleep.
func TestCommandThatArrivesAfterASleepIsNotRun(t *testing.T) {
	var slept atomic.Int64
	now = func() time.Time { return asleep(time.Now(), -time.Duration(slept.Load())) }
	t.Cleanup(func() { now = time.Now })
	d := &counted{}
	b, stop, done := served(t, d, nil)
	defer stop()
	topic := b.command(t)
	b.messages <- Message{Topic: topic, Payload: "ON", At: now()}
	b.messages <- Message{}
	if got := d.writes.Load(); got != 1 {
		t.Fatal("a command before the sleep ran", got, "times")
	}
	slept.Store(int64(time.Hour))
	late, limit := b.messages, time.After(5*time.Second)
	for ended := false; !ended; {
		select {
		case late <- Message{Topic: topic, Payload: "OFF", At: now()}: // unless it has noticed already
			late = nil
		case err := <-done:
			if ended = true; !errors.Is(err, ErrLink) {
				t.Error("ended with", err)
			}
		case <-limit:
			t.Fatal("goes on with the connection from before the sleep")
		}
	}
	if d.writes.Load() != 1 {
		t.Error("ran a command from before the sleep")
	}
}

func TestSleepIsNoticedOnceAndForAll(t *testing.T) {
	var ahead time.Duration
	now = func() time.Time { return asleep(time.Now(), -ahead) }
	t.Cleanup(func() { now = time.Now })
	c := clocks{start: now()}
	for _, step := range []struct {
		ahead time.Duration
		slept bool
	}{{0, false}, {2 * time.Second, false}, {-time.Hour, false}, {-time.Hour, false}, {-time.Hour + 10*time.Second, true}, {-time.Hour + 10*time.Second, true}} {
		ahead = step.ahead
		if got := c.slept(); got != step.slept {
			t.Errorf("%v ahead: slept %t", step.ahead, got)
		}
	}
}
