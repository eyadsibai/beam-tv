package caster

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/caster/recent"
)

func TestSubtitleOffsetOnPlayer(t *testing.T) {
	k := newTable(t)
	film := k.film("old.mp4")
	sub := filepath.Join(k.dir, "old.srt")
	const cue = "1\n00:01:40,000 --> 00:01:42,000\nhello\n"
	if err := os.WriteFile(sub, []byte(cue), 0600); err != nil {
		t.Fatal(err)
	}
	tv := k.plays(on("192.0.2.1"), film, k.film("next.mp4"))
	first := k.attempt.sent
	if first == nil || first.Subs == "" {
		t.Fatal("missing test captions")
	}
	k.do("sub-offset", nil, "+0.75")
	k.do("sub-offset", nil, "-0.25")
	if err := k.Do("sub-offset", []any{"later"}, nil); err == nil {
		t.Fatal("bad offset accepted")
	}
	st := k.Status().State
	if number(st.Get("subtitle_offset_ms")) != 500 || st.Get("subtitle_offset_pending") != true {
		t.Fatalf("pending offset missing: %v", st)
	}
	if k.attempt.sent != first || len(tv.told) > 0 || k.state != "playing" {
		t.Fatal("changing captions disturbed playback")
	}
	if s := savedQueue(k.dir); number(s.Get("subtitle_offset_ms")) != 500 {
		t.Fatal("queue did not retain offset")
	}
	captions := func(s *Sent, at float64) string {
		path := s.SubsPath("srt", at)
		rr := httptest.NewRecorder()
		s.serveSubs(rr, httptest.NewRequest("GET", path, nil), path, strings.Split(strings.TrimPrefix(path, "/"), "/"))
		return rr.Body.String()
	}
	if got := captions(first, 0); got != cue {
		t.Fatalf("changed active captions: %s", got)
	}
	k.do("seek", nil, "100")
	if s := k.attempt.sent; s == first || !strings.Contains(captions(s, 100), "00:00:00,500 --> 00:00:02,500") {
		t.Fatal("conversion seek did not apply offset from original")
	}
	if k.Status().State.Get("subtitle_offset_pending") != false {
		t.Fatal("still pending after reload")
	}
	k.do("sub-offset", nil, "reset")
	if number(k.Status().State.Get("subtitle_offset_ms")) != 0 {
		t.Fatal("reset")
	}
	k.do("sub-offset", nil, "+1")
	k.do("next", nil)
	k.settle()
	if number(k.Status().State.Get("subtitle_offset_ms")) != 0 {
		t.Fatal("offset leaked to next item")
	}
	if err := k.Do("sub-offset", []any{"+1"}, nil); err == nil {
		t.Fatal("accepted offset without captions")
	}
	if data, _ := os.ReadFile(sub); string(data) != cue {
		t.Fatal("modified original")
	}
}

func TestRecentOnPlayer(t *testing.T) {
	k := newTable(t)
	store := recent.New(k.dir)
	ctx := context.Background()
	count := func(want int) {
		t.Helper()
		s, err := store.List(ctx)
		if err != nil || len(s.Items) != want {
			t.Fatalf("recent count %d want %d, %v", len(s.Items), want, err)
		}
		if want > 0 && (s.Items[0].Title != "movie.mp4" || s.Items[0].Device != "tv1") {
			t.Fatalf("wrong recent item: %+v", s.Items[0])
		}
	}
	opts := on("192.0.2.1")
	film := k.film("movie.mp4")
	k.plays(opts, film)
	count(0)
	if err := store.SetEnabled(ctx, true, false); err != nil {
		t.Fatal(err)
	}
	k.after(time.Second)
	count(0)
	k.do("play", opts, film)
	k.settle()
	count(0)
	k.begins(k.tvs["192.0.2.1"])
	count(1)
	k.do("seek", nil, "10")
	k.after(time.Second)
	count(1)
	k.plays(opts, film)
	count(2)
}

func TestRecentOnBroadcast(t *testing.T) {
	w, to := newWall(t, "a lg", "b dlna")
	store := recent.New(w.dir)
	if err := store.SetEnabled(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	w.plays(to, w.film("group.mp4"))
	w.until("recording each confirmed member", func() bool {
		s, err := store.List(context.Background())
		return err == nil && len(s.Items) == 2 && s.Items[0].Device != s.Items[1].Device
	})
}

func TestRecentCommands(t *testing.T) {
	k := newTable(t)
	var out strings.Builder
	c := &command{stateDir: k.dir, stdout: &out, stderr: &out}
	run := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := c.run(append([]string{"recent"}, args...), nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := run("--json"); !strings.Contains(got, `"enabled":false`) {
		t.Fatal(got)
	}
	run("enable")
	k.plays(on("192.0.2.1"), k.film("abc.mp4"))
	if got := run("--json"); !strings.Contains(got, "abc.mp4") || strings.Contains(got, k.dir) || strings.Contains(got, "192.0.2.") {
		t.Fatal("private source or missing title")
	}
	s, _ := recent.New(k.dir).List(context.Background())
	if len(s.Items) != 1 {
		t.Fatal(s)
	}
	run("disable")
	if got := run(); !strings.Contains(got, "abc.mp4") {
		t.Fatal("disabled list disappeared")
	}
	run("remove", s.Items[0].ID)
	if got := run(); strings.Contains(got, "abc.mp4") {
		t.Fatal("removed item retained")
	}
	run("enable")
	k.plays(on("192.0.2.1"), k.film("abc.mp4"))
	run("clear")
	if got := run("--json"); !strings.Contains(got, `"items":[]`) || !strings.Contains(got, `"enabled":true`) {
		t.Fatal(got)
	}
	k.plays(on("192.0.2.1"), k.film("abc.mp4"))
	run("disable", "--purge")
	if got := run("--json"); !strings.Contains(got, `"items":[]`) || !strings.Contains(got, `"enabled":false`) {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"clear", "extra"}, {"enable", "--purge"}, {"remove"}, {"disable", "maybe"}} {
		if c.run(append([]string{"recent"}, args...), nil) == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestOffsetCommand(t *testing.T) {
	c := &command{}
	if _, _, err := c.parse("sub-offset", []string{"+0.5"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"reset", "more"}, {"not-a-number"}} {
		if _, _, err := c.parse("sub-offset", args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestRecentOnPlayerAfterRenaming(t *testing.T) {
	k := newTable(t)
	store := recent.New(k.dir)
	ctx := context.Background()
	if err := store.SetEnabled(ctx, true, false); err != nil {
		t.Fatal(err)
	}
	const host = "192.0.2.1"
	k.plays(on(host), k.film("first.mp4"))
	k.plays(on(host).Set("tv", "cinema"), k.film("second.mp4"))
	k.plays(on(host).Set("tv", ""), k.film("unnamed.mp4"))
	s, err := store.List(ctx)
	if err != nil || len(s.Items) != 2 || s.Items[0].Device != "cinema" || s.Items[0].Title != "second.mp4" || s.Items[1].Device != "tv1" {
		t.Fatalf("previous name reused for a new play: %+v, %v", s.Items, err)
	}
}
