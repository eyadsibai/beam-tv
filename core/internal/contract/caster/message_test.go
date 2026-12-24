//go:build linux || darwin

package caster

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

func (f *fixture) showMessage() *contract.Process {
	f.t.Helper()
	ff, err := message.FFmpeg(context.Background())
	contract.Need(f.t, err == nil, "message needs FFmpeg")
	f.Stub("ffmpeg", "exec "+py.ShellQuote(ff)+` "$@"`)
	p := f.Start("message", "--over", "--for", "1m", "Dinner")
	f.Within(25*time.Second, "message", func() bool { return p.Ended() || strings.Contains(p.Out(), "Showing message") })
	if p.Ended() {
		f.t.Fatalf("message did not start: %+v", p.Wait())
	}
	return p
}

func TestMessageOverFilm(t *testing.T) {
	for _, which := range []string{"resume", "failed resume", "stopped meanwhile", "already paused"} {
		t.Run(which, func(t *testing.T) {
			f := newFixture(t)
			film := f.video("film.mp4", nil, nil)
			f.play(film)
			f.ok("seek", "200")
			f.Until("film at 200", func() bool { return inRange(f.tv.State().Position, 200, 215) })
			if which == "already paused" {
				f.ok("pause")
			}
			before := f.tv.State()
			if r := f.Beam("message", "Dinner"); r.Code != 1 || !strings.Contains(r.Err, "--over") || f.tv.State().URI != before.URI || f.tv.State().State != before.State {
				t.Errorf("active film not protected: %+v", r)
			}
			p := f.showMessage()
			st := f.status()
			if st["state"] != "paused" || st["src"] != film || !inRange(st["position"], 200, 220) || f.tv.State().URI == before.URI {
				t.Fatalf("film lost its place: %v", st)
			}
			if which == "failed resume" {
				must(t, os.Remove(film))
			}
			if which == "stopped meanwhile" {
				f.ok("stop")
			}
			f.Beam("message", "--clear").Want(0, "", "")
			r := p.Wait()
			if which == "failed resume" {
				if r.Code != 1 || !strings.Contains(r.Err, "paused") || !strings.Contains(r.Err, "resume") {
					t.Errorf("missing resume error: %+v", r)
				}
			} else if r.Code != 0 {
				t.Fatalf("message: %+v", r)
			}
			switch which {
			case "failed resume", "already paused":
				st = f.status()
				if st["state"] != "paused" || !inRange(st["position"], 200, 220) {
					t.Fatalf("not paused at saved place: %v", st)
				}
			case "stopped meanwhile":
				equal(t, f.status()["state"], "stopped")
			default:
				st = f.until(object{"state": "playing", "src": film})
				if !inRange(st["position"], 200, 220) || !inRange(f.tv.State().Position, 200, 220) {
					t.Fatalf("resumed at %v, receiver at %v", st["position"], f.tv.State().Position)
				}
			}
		})
	}
}

func TestMessageRefusesBroadcast(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	f.ok("play", f.video("film.mp4", nil, nil), "--to", "living,bedroom")
	f.groupStates(object{"living": "playing", "bedroom": "playing"})
	for _, args := range [][]string{{"message", "Dinner"}, {"message", "--over", "Dinner"}} {
		r := f.Beam(args...)
		if r.Code != 1 || !strings.Contains(r.Err, "broadcast") {
			t.Errorf("expected broadcast refusal: %+v", r)
		}
	}
	for name, tv := range f.tvs {
		if tv.State().State != "PLAYING" {
			t.Errorf("interrupted %s", name)
		}
	}
}

func TestMessageDoesNotResumeAReplacementItem(t *testing.T) {
	f := newFixture(t)
	files := f.three()
	f.play(files...)
	f.ok("seek", "200")
	f.Until("seek", func() bool { return inRange(f.tv.State().Position, 200, 220) })
	p := f.showMessage()
	f.ok("next")
	f.Beam("message", "--clear").Want(0, "", "")
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("changed item: %+v", r)
	}
	st := f.until(object{"title": "b.mp4", "state": "playing"})
	if num(st["position"]) > 30 {
		t.Fatalf("new item inherited the film position: %v", st["position"])
	}
}

func TestMessageOverChromecastFilm(t *testing.T) {
	f, tv := newCastFixture(t)
	film := f.video("film.mp4", nil, nil)
	f.play(film)
	f.ok("seek", "150")
	f.Until("cast film sought", func() bool { return inRange(f.status()["position"], 150, 165) })
	p := f.showMessage()
	equal(t, f.status()["state"], "paused")
	f.Beam("message", "--clear").Want(0, "", "")
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("message failed: %+v", r)
	}
	f.until(object{"state": "playing", "src": film})
	loads := deviceLoads(tv)
	if len(loads) != 3 || !inRange(obj(loads[2])["currentTime"], 150, 175) {
		t.Fatalf("expected a message between two loads of the film and a resume near 150s, got %d loads", len(loads))
	}
}

func TestMessageReleasesThePortWhenAnIdleCasterStarts(t *testing.T) {
	f := newFixture(t)
	film := f.video("film.mp4", nil, nil)
	f.play(film)
	f.ok("stop")
	p := f.showMessage()
	f.ok("play", film)
	f.Within(12*time.Second, "new film", func() bool { st := f.status(); return st["state"] == "playing" && p.Ended() || st["state"] == "error" })
	if !p.Ended() {
		f.Beam("message", "--clear")
		t.Fatalf("message held the port: %v", f.status()["state"])
	}
	if r := p.Wait(); r.Code != 0 || f.status()["state"] != "playing" || f.tv.State().State != "PLAYING" {
		t.Fatalf("message displaced the new film: %+v, %v", r, f.status()["state"])
	}
}
