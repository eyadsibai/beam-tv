package androidtv

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

func TestHoldReleasesAfterUncertainStart(t *testing.T) {
	failure := errors.New("connection lost during write")
	for _, fail := range []remotev2.Direction{remotev2.StartLong, remotev2.EndLong} {
		var sent []remotev2.Direction
		end, err := sendLong(func(dir remotev2.Direction) error {
			sent = append(sent, dir)
			if dir == fail {
				return failure
			}
			return nil
		})
		if fail == remotev2.StartLong {
			if !errors.Is(err, failure) || end != nil {
				t.Fatal("an uncertain start must stop immediately")
			}
		} else if err != nil || !errors.Is(end(), failure) || !errors.Is(end(), failure) {
			t.Fatal("a failed release must not be retried or forgotten")
		}
		if !slices.Equal(sent, []remotev2.Direction{remotev2.StartLong, remotev2.EndLong}) {
			t.Fatalf("directions = %v", sent)
		}
	}
}

func TestHoldPipeDeadlines(t *testing.T) {
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	p := keypress.New(func(string) {})
	lines, stop := p.Lines(strings.NewReader("hold HOME\nrelease HOME\n"))
	defer stop()
	hold, release := <-lines, <-lines
	defer hold.Done()
	if hold.Press == nil || release.Press != nil {
		t.Fatal("a queued hold must expire but never its release")
	}
}

func TestHoldPipeLateStart(t *testing.T) {
	t.Setenv("BEAM_TEST_KEY_WAIT", "1")
	tv, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	p := keypress.New(func(string) {})
	defer p.End()
	input := &pipeInput{p: &pipe{s: s}, arrows: newArrowQueue()}
	late := p.At("hold", time.Now().Add(-time.Minute))
	defer late.Done()
	if err := input.do(late.In(bg), "hold", "HOME"); !errors.Is(err, keypress.ErrLate) {
		t.Fatalf("stale start: %v", err)
	}
	if err := input.do(bg, "hold", "ENTER"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := input.do(ctx, "release", "ENTER"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "release", func() bool { return len(pressed(tv)) >= 2 })
	keys := tv.State().Keys
	if len(keys) != 2 || keys[0].Code != int(remotev2.KeyDpadCenter) || keys[0].Direction != 1 || keys[1].Direction != 2 {
		t.Fatalf("late or canceled key was replayed: %+v", keys)
	}
}

func TestHoldPipeStopped(t *testing.T) {
	for _, why := range []string{"cancel", "disconnect"} {
		t.Run(why, func(t *testing.T) {
			tv, d := aTV(t, nil)
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			p := pipeUntil(t, ctx, d)
			p.send("hold HOME")
			eventually(t, "start", func() bool { return len(pressed(tv)) > 0 })
			n := tv.State().Connections
			if why == "cancel" {
				cancel()
				if err := p.soon(why); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel: %v", err)
				}
				eventually(t, "release", func() bool { return len(pressed(tv)) == 2 })
				if keys := tv.State().Keys; len(keys) != 2 || keys[0].Direction != 1 || keys[1].Direction != 2 {
					t.Errorf("cancel: %+v", keys)
				}
			} else {
				tv.Close()
				if err := p.soon(why); !errors.Is(err, device.ErrUnreachable) {
					t.Fatalf("disconnect: %v", err)
				}
				if tv.State().Connections != n || len(pressed(tv)) != 1 {
					t.Error("replayed a lost hold")
				}
			}
			if device.SignalsHeld() {
				t.Error("hold still active after the pipe ended")
			}
		})
	}
}
