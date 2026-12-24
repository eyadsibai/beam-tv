package lg

import (
	"context"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// The subscription goes over a loopback socket. Feed the TV's event queue
// directly so the focus check's deadline is independent of network timing.
func keyboardCheckTV(t *testing.T) *TV {
	t.Helper()
	server := wstest.New(t, nil)
	socket, err := ws.Dial(context.Background(), server.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(socket.Abort)
	return &TV{ws: socket, events: make(chan message, 4), done: make(chan struct{})}
}

func focusReport(id string, focus bool) message {
	return py.NewObject().Set("id", id).Set("payload", py.NewObject().Set("currentWidget", py.NewObject().Set("focus", focus)))
}

func TestKeyboardFocusHasOneDeadline(t *testing.T) {
	tv := keyboardCheckTV(t)
	// Neither another subscription's focus nor a keyboard message without
	// a focus value answers the question. Keep both arriving throughout the
	// wait, so a per-event timer never gets to expire.
	noise := []message{focusReport("other", true), py.NewObject().Set("id", "kbdcheck")}
	stop, fed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(fed)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-ticker.C:
				select {
				case tv.events <- noise[i%len(noise)]:
				default:
				}
			}
		}
	}()
	type result struct {
		focus bool
		err   error
	}
	answer, ended := make(chan result, 1), make(chan struct{})
	go func() {
		defer close(ended)
		focus, err := tvKeyboardOpen(tv)
		answer <- result{focus, err}
	}()
	defer func() {
		close(stop)
		<-fed
		close(tv.done)
		<-ended
	}()
	// Allow ample scheduling slack around the 800 ms budget. A check that
	// restarts its wait on every event does not return while noise continues.
	select {
	case got := <-answer:
		if got.focus || got.err != nil {
			t.Fatalf("no focus report: got %t, %v", got.focus, got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("keyboard focus check restarted its wait on unrelated events")
	}
}

func TestKeyboardFocusUsesMatchingReport(t *testing.T) {
	for _, want := range []bool{true, false} {
		tv := keyboardCheckTV(t)
		tv.events <- focusReport("other", !want)
		tv.events <- focusReport("kbdcheck", want)
		got, err := tvKeyboardOpen(tv)
		if got != want || err != nil {
			t.Errorf("focus report %t: got %t, %v", want, got, err)
		}
	}
}
