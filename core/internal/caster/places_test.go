package caster

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/places"
)

// put saves a place as it is, with what it's of.
func (k *table) put(src string, p places.Place) {
	k.t.Helper()
	if err := k.positions.store().Save(src, p); err != nil {
		k.t.Fatal(err)
	}
}

// What's seen to its end stays on the list, and plays from its start: a link's own time and a server's
// place don't come back.
func TestAWatchedVideoIsRemembered(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	tv := k.plays(on("192.0.2.1"), a)
	tv.at, tv.length = 580, 600
	k.after(time.Second)
	k.stopsBy(tv, "")
	k.is("idle", "Finished")
	p, ok := k.positions.store().Get(a)
	if !ok || !p.Watched || p.Length != 600 || p.Title != "a.mp4" || p.Media != places.FileMedia(a) {
		t.Errorf("%+v, %v", p, ok)
	}
	k.plays(on("192.0.2.1"), a)
	if k.on.resumed != 0 {
		t.Error("it goes on from", k.on.resumed)
	}

	link := "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=90"
	k.put(link, places.Place{Length: 600, Watched: true})
	if at := k.prep.resumeAt(item{Src: link, Kind: "url"}); at != 0 {
		t.Error("the link goes on from", at)
	}
	if at := k.prep.resumeAt(item{Src: link + "1", Kind: "url"}); at != 901 {
		t.Error("another link goes on from", at)
	}
}

// Stopped in its last 5 %, a minute at most, it's watched. Before that it isn't.
func TestStoppedNearTheEnd(t *testing.T) {
	for at, watched := range map[float64]bool{569: false, 571: true} {
		k := newTable(t)
		a := k.film("a.mp4")
		tv := k.plays(on("192.0.2.1"), a)
		tv.at, tv.length = at, 600
		k.after(time.Second)
		k.do("stop", nil)
		if p, _ := k.positions.store().Get(a); p.Watched != watched || (p.ResumeAt() == 0) != watched {
			t.Errorf("stopped at %v: %+v", at, p)
		}
	}
}

func TestAPlaceOfAnotherFile(t *testing.T) {
	for name, c := range map[string]struct {
		place   places.Place
		resumes bool
	}{
		"this one":                       {places.Place{Pos: 200, Length: 600}, true}, // its size and time are put in below
		"another's":                      {places.Place{Pos: 200, Length: 600, Media: places.Media{Size: 9, Time: 9}}, false},
		"from before, as long":           {places.Place{Pos: 200, Length: 598.5}, true},
		"from before, of another length": {places.Place{Pos: 200, Length: 597}, false},
		"from before, length not known":  {places.Place{Pos: 200}, false},
	} {
		t.Run(name, func(t *testing.T) {
			k := newTable(t)
			a := k.film("a.mp4")
			if name == "this one" {
				c.place.Media = places.FileMedia(a)
			}
			k.put(a, c.place)
			k.do("play", on("192.0.2.1"), a)
			k.settle()
			tv := k.tvs["192.0.2.1"]
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second)
			if c.resumes {
				k.told(tv, "load", "seek 200")
				k.is("playing", "")
				return
			}
			k.told(tv, "load")
			if k.on.resumed != 0 {
				t.Error("resumed from", k.on.resumed)
			}
			lost := "The file isn't the one that was stopped at 3:20: it plays from its start"
			k.is("playing", lost)
			k.after(time.Second)
			k.is("playing", lost)
			k.do("pause", nil) // it's said until the next command
			k.is("paused", "")
		})
	}
}

func TestAPlaceOfAnotherServersVideo(t *testing.T) {
	for _, same := range []bool{true, false} {
		k := newTable(t)
		s := &oneVideo{same: same, video: &LibraryVideo{Title: "A film", Duration: 600, Position: 120, MIME: "video/mp4",
			TVURL: "http://192.0.2.9/video?token=secret", Media: Media{URL: "http://192.0.2.9/video"}, Info: &Info{Duration: 600, Streams: []Stream{}}}}
		k.library, k.prep.library = s, s
		src := LibraryPrefix + "films/1"
		k.put(src, places.Place{Pos: 200, Length: 600, Media: places.Media{Server: "two"}})
		it := item{Src: src, Kind: "library"} // queued before a queue had the server
		v, err := k.prep.prepareFor(t.Context(), it, nil, Target{}, k.prep.resumeAt(it), false, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(v.dir)
		if want := map[bool]int{true: 200, false: 120}[same]; v.resume != want || s.server != "two" || v.of.Server != "one" {
			t.Errorf("same %v: from %d, want %d; asked of %q; it's of %q", same, v.resume, want, s.server, v.of.Server)
		}
	}
}

// Asked to play from its start, it does so once, also in the next service and after a try that failed.
// The place before stays until there's a new one.
func TestPlayFromTheStart(t *testing.T) {
	k := newTable(t)
	a, b := k.film("a.mp4"), k.film("b.mp4")
	k.put(a, places.Place{Pos: 200, Length: 600})
	k.put(b, places.Place{Pos: 300, Length: 600})
	k.tvs["192.0.2.1"].off = true
	k.do("play", on("192.0.2.1").Set("from_start", true), a, b)
	k.settle()
	if k.state != "error" || k.positions.Saved(a) != 200 {
		t.Fatalf("%s, and its place is %d", k.state, k.positions.Saved(a))
	}
	k.End()
	k.begin()
	tv := k.tvs["192.0.2.1"]
	tv.off = false
	k.do("resume", on("192.0.2.1"))
	k.settle()
	if k.on.resumed != 0 || k.positions.Saved(a) != 200 {
		t.Errorf("from %d; its place is %d", k.on.resumed, k.positions.Saved(a))
	}
	tv.at, tv.length = 1, 600
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.after(time.Second)
	if at, there := k.positions.store().Get(a); !there || at.Pos > 5 || k.current().fromStart {
		t.Errorf("its place is %+v; it would start over again: %v", at, k.current().fromStart)
	}
	if !k.items[1].fromStart {
		t.Error("the next one isn't to start over")
	}
	// From then on it's as any other
	k.after(9 * time.Second)
	tv.at = 100
	k.after(time.Second)
	k.do("stop", nil)
	k.do("resume", nil)
	k.settle()
	if k.on.resumed != 100 {
		t.Error("it goes on from", k.on.resumed)
	}
	queue, err := os.ReadFile(k.queueFile)
	if err != nil || strings.Count(string(queue), `"from_start": true`) != 1 {
		t.Errorf("%s %v", queue, err)
	}
	// A link's own time, and a library's place, don't count either
	link := "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=90"
	k.do("play", cast(on("192.0.2.2")).Set("from_start", true), link)
	k.settle()
	if h := k.tvs["192.0.2.2"].last; h.app == "" || h.start != 0 {
		t.Errorf("%s: %+v", link, h)
	}
	s := &oneVideo{same: true, video: &LibraryVideo{Title: "A film", Duration: 600, Position: 120, MIME: "video/mp4",
		TVURL: "http://192.0.2.9/video?token=secret", Media: Media{URL: "http://192.0.2.9/video"}, Info: &Info{Duration: 600, Streams: []Stream{}}}}
	k.library, k.prep.library = s, s
	k.do("play", on("192.0.2.1").Set("from_start", true), LibraryPrefix+"films/1")
	k.settle()
	if k.state != "starting" || k.on.resumed != 0 {
		t.Errorf("a library's: %s from %d", k.state, k.on.resumed)
	}
}

func TestSeveralTVsFromTheStart(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	film := w.film("a.mp4")
	w.table.put(film, places.Place{Pos: 200, Length: 600})
	w.do("play", to.Set("from_start", true), film)
	w.states("a playing", "b playing")
	if n := number(w.Status().State.Get("resumed_from")); n != 0 {
		t.Error("resumed from", n)
	}
	w.pass(graceLoad + time.Second)
	w.put(func() { w.tvs["a"].at, w.tvs["b"].at = 100, 100 })
	w.until("they're there", func() bool { return w.place("a") == 100 && w.place("b") == 100 })
	w.pass(saveEvery + time.Second)
	w.until("its new place", func() bool { return w.positions.Saved(film) == 100 })
	w.do("stop", nil)
	w.do("resume", nil)
	w.states("a playing", "b playing")
	if n := number(w.Status().State.Get("resumed_from")); n != 100 {
		t.Error("then resumed from", n)
	}
}

func TestSeveralTVsAndAPlaceOfAnotherFile(t *testing.T) {
	w, to := newWall(t, "a dlna", "b chromecast cast")
	film := w.film("a.mp4")
	w.table.put(film, places.Place{Pos: 200, Length: 600, Media: places.Media{Size: 9, Time: 9}})
	w.do("play", to, film)
	w.states("a playing", "b playing")
	st := w.Status().State
	if number(st.Get("resumed_from")) != 0 || w.last("b").start != 0 {
		t.Errorf("resumed from %v; the Cast device from %v", st.Get("resumed_from"), w.last("b").start)
	}
	for _, name := range []string{"a", "b"} {
		if m := text(w.row(name).Get("message")); !strings.HasPrefix(m, lostPlace) {
			t.Errorf("%s says %q", name, m)
		}
		w.told(name, "load")
	}
}
