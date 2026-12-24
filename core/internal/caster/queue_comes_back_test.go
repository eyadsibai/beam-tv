package caster

import (
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// A queue that waits, and the service that comes after the one it waited in (#829).

// again ends the service, and starts another.
func (k *table) again() {
	k.End()
	k.begin()
}

// file is what's kept of the queue.
func (k *table) file() *py.Object {
	k.t.Helper()
	data, err := os.ReadFile(k.queueFile)
	if err != nil {
		k.t.Fatal(err)
	}
	v, err := py.LoadText(data)
	if err != nil {
		k.t.Fatal(err)
	}
	return py.AsObject(v)
}

func (k *table) write(o *py.Object) {
	k.t.Helper()
	if err := os.WriteFile(k.queueFile, []byte(py.Dumps(o, true)), 0o600); err != nil {
		k.t.Fatal(err)
	}
}

// Whatever starts one of its videos in the new service does so on the TV that the queue waited for.
func TestAQueueThatWaitedStaysOnItsTV(t *testing.T) {
	for cmd, want := range map[string]string{"resume": "b.mp4", "toggle": "b.mp4", "restart": "b.mp4", "next": "c.mp4", "prev": "a.mp4", "jump 3": "c.mp4"} {
		t.Run(cmd, func(t *testing.T) {
			k, tv := shortOne(t, "a.mp4", "b.mp4", "c.mp4")
			k.again()
			words := strings.Fields(cmd)
			k.do(words[0], on("192.0.2.2"), words[1:]...)
			k.settle()
			k.is("starting", "Starting on the TV…")
			if tv.last.title != want || k.tv.name != "tv1" {
				t.Errorf("%s has %q, want %q on tv1", k.tv.name, tv.last.title, want)
			}
			if k.file().Has("waits") || k.file().Has("tv") {
				t.Errorf("its file says that it still waits: %s", py.Dumps(k.file(), true))
			}
		})
	}
}

func TestAnAddToAQueueThatWaitedOnlyAdds(t *testing.T) {
	k, tv := shortOne(t, "a.mp4", "b.mp4")
	k.again()
	tv.told = nil
	k.do("add", on("192.0.2.2"), k.film("c.mp4"))
	k.do("move", nil, "3", "1")
	k.do("remove", nil, "2")
	for _, when := range []string{"at once", "in one more service"} {
		k.is("paused", "")
		if st := k.Status(); !st.waits || k.index != 1 || len(k.items) != 2 || k.items[0].Title != "c.mp4" || st.TV != "tv1" {
			t.Errorf("%s: it waits: %t, at %d of %v, for %q", when, st.waits, k.index, k.items, st.TV)
		}
		k.again()
	}
	if len(tv.told) > 0 || len(k.tvs["192.0.2.2"].told) > 0 {
		t.Errorf("the TVs were told %q and %q", tv.told, k.tvs["192.0.2.2"].told)
	}
	if err := k.Do("seek", []any{"10"}, nil); err == nil || err.Error() != "that video is waiting to start; resume it first" {
		t.Errorf("a jump: %v", err)
	}
}

// The file has the name of a TV that's in the settings, and not its address: it may get another.
func TestTheFileHasNoAddressThatTheSettingsHave(t *testing.T) {
	k, _ := shortOne(t, "a.mp4", "b.mp4")
	if on := py.Dumps(k.file().Get("tv"), true); on != `{"name": "tv1", "via": "chromecast"}` {
		t.Errorf("the file has the TV %s", on)
	}
	k.settings["tv1"].host = "192.0.2.2"
	k.again()
	k.do("resume", on("192.0.2.3"))
	k.settle()
	if k.tv.host != "192.0.2.2" || k.tvs["192.0.2.2"].last.title != "b.mp4" {
		t.Errorf("it plays at %s, not where the TV is now", k.tv.host)
	}

	// One that isn't in them is found by nothing else
	k = newTable(t)
	delete(k.settings, "tv1")
	k.plays(on("192.0.2.1"), k.film("a.mp4"), k.film("b.mp4"))
	k.wait(1)
	k.again()
	k.do("resume", on("192.0.2.3"))
	k.settle()
	if note := k.Note(); k.tv.host != "192.0.2.1" || k.tv.name != "tv1" || note != "" {
		t.Errorf("it plays on %q at %s, and says %q", k.tv.name, k.tv.host, note)
	}
}

func TestAQueueThatWaitedForATVThatIsGone(t *testing.T) {
	for _, c := range []struct {
		name string
		cmd  string
		opts *py.Object
		at   string
		note string
	}{
		{"the command's TV", "resume", on("192.0.2.2"), "192.0.2.2", "the TV tv1 isn't in the settings any more; playing on tv2 instead"},
		{"a command that found none", "next", nil, "192.0.2.3", "the TV tv1 isn't in the settings any more; playing on the default one instead"},
		{"another queue", "play", on("192.0.2.2"), "192.0.2.2", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			k, _ := shortOne(t, "a.mp4", "b.mp4", "c.mp4")
			delete(k.settings, "tv1")
			k.again()
			k.is("paused", "")
			k.do("add", on("192.0.2.2"), k.film("d.mp4")) // which plays nothing, and still knows the name
			if k.is("paused", ""); k.Note() != "" || k.tv.name != "tv1" {
				t.Errorf("an add: the TV is %q", k.tv.name)
			}
			var args []string
			if c.cmd == "play" {
				args = []string{k.film("e.mp4")}
			}
			k.lines = nil
			k.do(c.cmd, c.opts, args...)
			if note := k.Note(); note != c.note || k.Note() != "" {
				t.Errorf("it says %q, want %q, once", note, c.note)
			}
			if logged := slices.Contains(k.lines, c.note); logged != (c.note != "") {
				t.Errorf("the log has %q", k.lines)
			}
			k.settle()
			k.is("starting", "Starting on the TV…")
			if k.tv.host != c.at {
				t.Errorf("it plays at %s, want %s", k.tv.host, c.at)
			}
		})
	}
}

// A service from before this wrote neither word. One that reads this file sees the rest as it always was.
func TestAQueueFileFromAnotherVersion(t *testing.T) {
	k, _ := shortOne(t, "a.mp4", "b.mp4")
	o := k.file()
	if !slices.Equal(o.Keys, []string{"items", "index", "waits", "tv"}) {
		t.Fatalf("the file has %q", o.Keys)
	}
	older := func(k *table) {
		k.End()
		k.write(py.NewObject().Set("items", o.Get("items")).Set("index", o.Get("index")))
		k.begin()
		k.is("idle", "")
	}
	older(k)
	if err := k.Do("seek", []any{"10"}, nil); err == nil || err.Error() != "nothing is playing" {
		t.Errorf("a jump: %v", err)
	}
	k.do("add", on("192.0.2.2"), k.film("c.mp4")) // as for any queue that was stopped: it's what's played
	k.settle()
	if k.index != 2 || k.tvs["192.0.2.2"].last.title != "c.mp4" {
		t.Errorf("an add plays %d, %q", k.index, k.tvs["192.0.2.2"].last.title)
	}
	older(k)
	k.do("resume", on("192.0.2.3"))
	k.settle()
	if k.index != 1 || k.tvs["192.0.2.3"].last.title != "b.mp4" {
		t.Errorf("a resume plays %d, %q", k.index, k.tvs["192.0.2.3"].last.title)
	}

	// And one that somebody has been at
	for name, c := range map[string]struct {
		change func(o *py.Object)
		state  string
	}{
		"no such video":    {func(o *py.Object) { o.Set("index", -1) }, "idle"},
		"no videos":        {func(o *py.Object) { o.Set("items", []any{}) }, "idle"},
		"waits is no bool": {func(o *py.Object) { o.Set("waits", "yes") }, "idle"},
		"no TV":            {func(o *py.Object) { o.Set("tv", nil) }, "paused"},
		"the TV is a word": {func(o *py.Object) { o.Set("tv", "tv1") }, "paused"},
		"no such way":      {func(o *py.Object) { o.Set("tv", py.NewObject().Set("name", 5).Set("via", "pigeon")) }, "paused"},
	} {
		t.Run(name, func(t *testing.T) {
			k, _ := shortOne(t, "a.mp4", "b.mp4")
			k.End()
			o := k.file()
			c.change(o)
			k.write(o)
			k.begin()
			k.is(c.state, "")
			if c.state == "idle" {
				return
			}
			if k.tv.via != "dlna" {
				t.Errorf("its TV is reached by %q", k.tv.via)
			}
			k.do("resume", nil)
			k.settle()
			if k.tv.host != "192.0.2.3" { // the default one
				t.Errorf("it plays at %s", k.tv.host)
			}
		})
	}
}

// What ends the wait ends it in the file.
func TestAQueueThatNoLongerWaitsComesBackStopped(t *testing.T) {
	for name, do := range map[string]func(k *table){
		"stop":  func(k *table) { k.do("stop", nil) },
		"clear": func(k *table) { k.do("clear", nil) },
		"remove": func(k *table) {
			k.do("remove", nil, "2") // the last one
		},
		"a broadcast": func(k *table) {
			group := []any{py.NewObject().Set("name", "tv2").Set("kind", "dlna").Set("host", "192.0.2.2").Set("via", "dlna")}
			k.do("play", py.NewObject().Set("group", group), k.film("c.mp4"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			k, _ := shortOne(t, "a.mp4", "b.mp4")
			k.again()
			do(k)
			if k.asked.waits || k.file().Has("waits") {
				t.Errorf("it still waits; the file has %s", py.Dumps(k.file(), true))
			}
			k.again()
			k.is("idle", "")
		})
	}
}

// An add at an upgrade has the new service resume the old one's video first. A queue that waited there
// waits here: it's only added to.
func TestAnAddAtAnUpgradeLeavesAQueueWaiting(t *testing.T) {
	k, tv := shortOne(t, "a.mp4", "b.mp4")
	k.again()
	tv.told = nil
	s := newService("", 0, &serviceLog{w: io.Discard})
	s.player = k.queuePlayer
	guard := func(token string) *py.Object {
		return on("192.0.2.2").Set("instance", s.instance).Set("takeover", token).Set("queue_key", queueKey(k.Status().State))
	}
	if err := s.do(resumeForAdd, nil, guard("one")); err != nil {
		t.Fatal(err)
	}
	if err := s.do(resumeForAdd, nil, guard("two")); err != changedDuringTakeover {
		t.Errorf("a second one: %v", err)
	}
	k.is("paused", "")
	if err := s.do(addAfterResume, []any{k.film("c.mp4")}, guard("one")); err != nil {
		t.Fatal(err)
	}
	k.is("paused", "")
	if st := k.Status(); !st.waits || len(k.items) != 3 || k.index != 1 || len(tv.told) > 0 {
		t.Errorf("it waits: %t, at %d of %d; the TV was told %q", st.waits, k.index, len(k.items), tv.told)
	}
}
