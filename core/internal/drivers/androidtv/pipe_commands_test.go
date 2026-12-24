package androidtv

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A last command with no newline after it is one too (printf 'key HOME' | rimokon pipe).
func TestPipeDoesALastLineWithNoEnd(t *testing.T) {
	sim, d := aTV(t, nil)
	p := pipeTo(t, d)
	io.WriteString(p.in, "key HOME")
	p.in.Close()
	if err := p.ends(); err != nil {
		t.Error(err)
	}
	home := codes(t, "HOME")
	eventually(t, "the key", func() bool { return slices.Equal(pressed(sim), home) })
}

// What waits for the pad's arrows waits for the last one's gap too, so that a click after
// them is no closer than they are to one another.
func TestArrowQueueWaitsForTheLastOnesGap(t *testing.T) {
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	q := newArrowQueue()
	pressing, press := make(chan struct{}), make(chan struct{})
	var out time.Time
	go q.send(ctx, func(string) { close(pressing); <-press; out = time.Now() })
	q.add([]string{"UP"})
	<-pressing
	if q.waiting.Load() != 1 {
		t.Error("the arrow going out isn't waited for")
	}
	close(press)
	q.wait(ctx)
	if took := time.Since(out); took < arrowGap*3/4 {
		t.Errorf("waited %v after the last arrow, want %v", took, arrowGap)
	}
}

// A seek to before the start goes to the start, and so nowhere from a few seconds into it.
func TestPipeSeeksNoEarlierThanTheStart(t *testing.T) {
	a := withAdb(t, map[string][]adbSays{sh(nowPlayingScript): {film(3)}})
	w, _, errs := watching()
	var tasks sync.WaitGroup
	if err := (&pipeInput{p: w.p, tasks: &tasks, watch: w}).seek(bg, "-500"); err != nil {
		t.Error(err)
	}
	tasks.Wait()
	if got := strings.Join(a.calls(), "\n"); strings.Contains(got, "dispatch") || errs.String() != "" {
		t.Errorf("ran %s, said %s", got, errs)
	}
}
