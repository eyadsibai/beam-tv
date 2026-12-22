package screen

import (
	"context"
	"os"
	"slices"
	"testing"
)

func TestOffRestoresTheAppAfterMoonlightCouldNotReopen(t *testing.T) {
	w, s, out := newWorld(t)
	ctx := context.Background()
	if err := note(s.appFile(), "netflix"); err != nil {
		t.Fatal(err)
	}
	w.app, w.stopOn, w.how = "moonlight", "open moonlight", "fails"

	if code := again(s).Run(ctx, []string{"on"}); code != 0 || w.app != "home" {
		t.Fatalf("on: exit %d, TV shows %q; output %q", code, w.app, out)
	}
	if app, closed := noted(s.appFile()), noted(s.closedFile()); app != "netflix" || closed != "yes" {
		t.Errorf("after the failed reopen: tv-app = %q, tv-closed = %q; want netflix and yes", app, closed)
	}
	if code := again(s).Run(ctx, []string{"off"}); code != 0 || w.app != "netflix" {
		t.Fatalf("off: exit %d, TV shows %q; want Netflix restored; output %q", code, w.app, out)
	}
	if exists(s.appFile()) || exists(s.closedFile()) {
		t.Error("off kept the TV restore notes")
	}
}

func TestOnLeavesTheNewAppAloneWhenAnotherCommandTurnsTheScreenOff(t *testing.T) {
	w, s, out := newWorld(t)
	w.opening = func() {
		// The open is in flight when an off clears the stream and the user goes to Plex.
		for _, path := range []string{s.streamFile(), s.runningFile(), s.layoutFile()} {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		delete(w.units, unit)
		w.app = "plex"
	}

	if code := again(s).Run(context.Background(), []string{"on"}); code != 0 {
		t.Fatalf("on: exit %d; output %q", code, out)
	}
	open := slices.Index(w.steps, "open moonlight")
	if open < 0 || !slices.Contains(w.steps[open+1:], "close moonlight") {
		t.Fatalf("on did not clean up the in-flight open: %v", w.steps)
	}
	if w.app != "plex" || slices.Contains(w.steps, "launch netflix") {
		t.Errorf("on put back the original app over Plex: TV shows %q; steps %v", w.app, w.steps)
	}
}

func TestOffRecordsTheCloseBeforeItCanBeInterrupted(t *testing.T) {
	w, s, out := newWorld(t)
	if code := again(s).Run(context.Background(), []string{"on"}); code != 0 || w.app != "moonlight" {
		t.Fatalf("on: exit %d, TV shows %q; output %q", code, w.app, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var closed string
	w.closing = func() { closed = noted(s.closedFile()) }
	w.stopOn, w.how, w.stop = "close moonlight", "after", cancel
	w.dead = []string{"launch netflix"}

	firstOff := again(s)
	firstOff.testTimeout = w.timeout
	if code := firstOff.Run(ctx, []string{"off"}); code != 1 || ctx.Err() == nil || w.app != "home" {
		t.Fatalf("interrupted off: exit %d, TV shows %q; output %q", code, w.app, out)
	}
	if closed != "yes" {
		t.Errorf("off began closing Moonlight with tv-closed = %q; want yes before Close", closed)
	}

	w.dead, w.closing = nil, nil
	if code := again(s).Run(context.Background(), []string{"off"}); code != 0 || w.app != "netflix" {
		t.Fatalf("next off: exit %d, TV shows %q; want Netflix restored; output %q", code, w.app, out)
	}
	if exists(s.appFile()) || exists(s.closedFile()) {
		t.Error("the next off kept the TV restore notes")
	}
}
