package caster

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

type ignoresMessagePause struct{ screen }

func (ignoresMessagePause) pause() {}

func TestMessageOnlyHoldsTheCheckedFilm(t *testing.T) {
	for _, change := range []string{"changed", "refused pause", "untrusted place", "added", "bad seek", "paused meanwhile"} {
		t.Run(change, func(t *testing.T) {
			k := newTable(t)
			host := k.settings["tv1"].host
			a, b := k.film("a.mp4"), k.film("b.mp4")
			tv := k.plays(cast(on(host)), a)
			s := Service{player: k.queuePlayer}
			o := py.NewObject().Set("name", "tv1").Set("host", host).Set("cast", true).Set("over", true).
				Set("by", int(time.Now().Add(time.Minute).UnixMilli())).Set("token", "test")
			if err := s.do(messageCheck, nil, o); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "changed":
				// A different playback of the same file starts while FFmpeg renders.
				k.plays(cast(on(host)), a)
			case "untrusted place":
				k.heard.stuck = true
				k.pos.flow = flowClock{}
			case "refused pause":
				k.tv.screen = ignoresMessagePause{k.tv.screen}
			}
			err := s.do(messageHold, nil, o)
			if change == "changed" || change == "refused pause" || change == "untrusted place" {
				if err == nil || k.state != "playing" || k.attempt == nil || tv.say.state != "PLAYING" {
					t.Fatalf("took over a film without confirming its pause: %v state=%s TV=%s", err, k.state, tv.say.state)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "added":
				if err := s.do("add", []any{b}, nil); err != nil {
					t.Fatal(err)
				}
			case "bad seek":
				if err := s.do("seek", []any{"invalid"}, nil); err == nil {
					t.Fatal("accepted invalid seek")
				}
			case "paused meanwhile":
				if err := s.do("pause", nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.do(messageReturn, nil, o.Set("resume", true)); err != nil {
				t.Fatal(err)
			}
			if change == "paused meanwhile" {
				k.is("paused", "")
				return
			}
			k.settle()
			k.begins(tv)
			if k.index != 0 || k.items[k.index].Src != a {
				t.Fatal("resumed another film")
			}
		})
	}
}

// Like a TV put into standby while a message is on the screen. The old
// connection has gone quiet, but a normal user-initiated search can find it.
type sleepingAfterMessage struct{ screen }

func (sleepingAfterMessage) answers(context.Context) bool { return false }

func TestMessageOnlyAutomaticReturnAvoidsWaking(t *testing.T) {
	for _, which := range []string{"paused before", "return cancelled", "automatic"} {
		t.Run(which, func(t *testing.T) {
			k := newTable(t)
			host := k.settings["tv1"].host
			tv := k.plays(cast(on(host)), k.film("film.mp4"))
			tv.at, tv.length = 7, 600
			k.after(time.Second)
			s := Service{player: k.queuePlayer}
			if which == "paused before" {
				if err := s.do("pause", nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			o := py.NewObject().Set("name", "tv1").Set("host", host).Set("cast", true).Set("over", true).
				Set("by", int(time.Now().Add(time.Minute).UnixMilli())).Set("token", "test")
			for _, cmd := range []string{messageCheck, messageHold} {
				if err := s.do(cmd, nil, o); err != nil {
					t.Fatal(err)
				}
			}
			place := int(k.sure())
			k.tv.screen = sleepingAfterMessage{k.tv.screen}
			if err := s.do(messageReturn, nil, o.Set("resume", which != "return cancelled")); err != nil {
				t.Fatal(err)
			}
			k.settle()
			s.checkFilm()
			if k.state != "paused" || len(k.runs) > 0 {
				t.Fatalf("unexpected automatic result %s, commands %v", k.state, k.runs)
			}
			if which == "automatic" && k.message != errMessageResume.Error() {
				t.Fatal("automatic failure wasn't reported")
			}
			if err := s.do("resume", nil, nil); err != nil {
				t.Fatal(err)
			}
			k.settle()
			if k.state != "starting" || k.on.resumed != place || place < 1 {
				t.Fatalf("explicit resume: state=%s (%s), place=%d want %d", k.state, k.message, k.on.resumed, place)
			}
		})
	}
}

func TestMessageAnotherTVExplainsBeforeOfferingOver(t *testing.T) {
	k := newTable(t)
	k.plays(cast(on(k.settings["tv1"].host)), k.film("film.mp4"))
	s := Service{player: k.queuePlayer}
	// Vary the address and transport independently. Either can identify
	// another receiver, even if the other one matches.
	for _, other := range []struct {
		tv   string
		cast bool
	}{{"tv2", true}, {"tv1", false}} {
		for _, over := range []bool{false, true} {
			o := py.NewObject().Set("name", other.tv).Set("host", k.settings[other.tv].host).Set("cast", other.cast).Set("over", over).
				Set("by", int(time.Now().Add(time.Minute).UnixMilli())).Set("token", "test")
			err := s.do(messageCheck, nil, o)
			if err == nil || !strings.Contains(err.Error(), "another TV") || !strings.Contains(err.Error(), "until") || strings.Contains(err.Error(), "--over") {
				t.Errorf("%s, over=%v: %v", other.tv, over, err)
			}
		}
	}
}
