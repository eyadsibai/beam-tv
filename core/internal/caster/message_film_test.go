package caster

import (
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
