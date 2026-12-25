package places

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

func newStore(t *testing.T, text string) *Store {
	t.Helper()
	s := &Store{Path: filepath.Join(t.TempDir(), "cast", "positions.json")}
	if text != "" {
		if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.Path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// Resumed from half a minute in until it's watched: its last 5 %, which is a minute at most.
func TestWhereAVideoGoesOn(t *testing.T) {
	for _, c := range []struct {
		pos, length float64
		at          int
		watched     bool
	}{
		{29.9, 600, 0, false}, {30, 600, 30, false}, {569, 600, 569, false}, {569.9, 600, 569, false}, {570, 600, 0, true}, {600, 600, 0, true},
		{7139, 7200, 7139, false}, {7140, 7200, 0, true}, {1139, 1200, 1139, false}, {1140, 1200, 0, true},
		{20, 31, 0, false}, {30, 31, 0, true}, {29.45, 31, 0, true}, {30, 40, 30, false}, // short ones
		{50, 0, 50, false}, {5e5, 0, 5e5, false}, // how long it is isn't known
	} {
		if at, watched := ResumeAt(c.pos, c.length), Watched(c.pos, c.length); at != c.at || watched != c.watched {
			t.Errorf("%v of %v: from %d, watched %v", c.pos, c.length, at, watched)
		}
		// A saved one says the same, though it's saved in whole seconds
		s := newStore(t, "")
		if err := s.Save("/a.mkv", Place{Pos: c.pos, Length: c.length + 0.9}); err != nil {
			t.Fatal(err)
		}
		p, ok := s.Get("/a.mkv")
		if want := ResumeAt(c.pos, c.length+0.9); !ok || p.ResumeAt() != want || p.Watched != Watched(c.pos, c.length+0.9) {
			t.Errorf("%v of %v saved: %+v, from %d, want %d", c.pos, c.length+0.9, p, p.ResumeAt(), want)
		}
	}
}

func TestAPlaceIsKeptWithWhatItIsOf(t *testing.T) {
	s := newStore(t, `{"/old.mkv": {"pos": 200, "dur": 600, "t": 7}, "/odd.mkv": {"pos": "x"}, "/none.mkv": {}, "/end.mkv": {"pos": 575, "dur": 600}}`)
	s.Now = func() time.Time { return time.Unix(1000, 0) }
	file := filepath.Join(t.TempDir(), "film.mkv")
	write := func(text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Unix(1700000000, 123456789) // a float would lose its last digits
	write("film", at)
	if err := s.Save(file, Place{Pos: 200.7, Length: 600.9, Title: "Film", Media: FileMedia(file)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("library:jf:1", Place{Pos: 1, Length: 60, Watched: true, Media: Media{Server: "id-1"}}); err != nil {
		t.Fatal(err)
	}
	all, err := s.Places()
	if err != nil || len(all) != 4 {
		t.Fatal(all, err)
	}
	if p := all[file]; p.Pos != 200 || p.Length != 600 || p.Title != "Film" || !p.At.Equal(time.Unix(1000, 0)) || p.Watched || p.Old() ||
		p.Media != (Media{Size: 4, Time: at.UnixNano()}) || p.Stale(file) {
		t.Errorf("%+v", p)
	}
	if p := all["library:jf:1"]; !p.Watched || p.Pos != 0 || p.Length != 60 || p.Media.Server != "id-1" || p.Stale("library:jf:1") {
		t.Errorf("%+v", p)
	}
	if p := all["/old.mkv"]; !p.Old() || p.ResumeAt() != 200 || p.Stale("/old.mkv") {
		t.Errorf("%+v", p)
	}
	if data, _ := os.ReadFile(s.Path); !strings.Contains(string(data), `"/odd.mkv": {"pos": "x"}`) {
		t.Errorf("what it can't read isn't left alone: %s", data)
	}
	if p := all["/end.mkv"]; p.ResumeAt() != 0 {
		t.Errorf("%+v", p)
	}
	// Another file in its place, one that's the same size too; and none
	place := all[file]
	write("other", at)
	if !place.Stale(file) {
		t.Error("another size")
	}
	write("fil2", at.Add(time.Nanosecond))
	if !place.Stale(file) {
		t.Error("another time")
	}
	os.Remove(file)
	if !place.Stale(file) {
		t.Error("gone")
	}
	if st, err := os.Stat(s.Path); err != nil || st.Mode().Perm() != 0o600 {
		t.Error(st, err)
	}
}

// Two processes, each with a Store of its own: neither loses what the other saves, clears or forgets.
func TestPlacesFromTwoProcesses(t *testing.T) {
	a := newStore(t, "")
	b := &Store{Path: a.Path}
	var all sync.WaitGroup
	for n, s := range []*Store{a, b} {
		all.Add(1)
		go func() {
			defer all.Done()
			for i := range 20 {
				if err := s.Save(fmt.Sprintf("/%d-%d.mkv", n, i), Place{Pos: 100, Length: 600}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	b.Forget(func(src string) bool { return strings.HasPrefix(src, "library:") })
	all.Wait()
	if places, err := a.Places(); err != nil || len(places) != 40 {
		t.Errorf("%d places, %v", len(places), err)
	}
	if err := b.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := a.Save("/new.mkv", Place{Pos: 100}); err != nil {
		t.Fatal(err)
	}
	if places, _ := b.Places(); len(places) != 1 {
		t.Errorf("after clearing: %v", places)
	}
}

func TestAPlaceThatCantBeSaved(t *testing.T) {
	s := newStore(t, `{"/a.mkv": {"pos": 200}}`)
	unlock, err := runtime.Lock(filepath.Join(filepath.Dir(s.Path), "positions.lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := s.Save("/b.mkv", Place{Pos: 100}); err == nil || strings.Contains(err.Error(), "/b.mkv") {
		t.Errorf("while another holds it: %v", err)
	}
	if took := time.Since(began); took > 5*lockWait {
		t.Errorf("it waited %s", took)
	}
	unlock()
	if p, ok := s.Get("/a.mkv"); !ok || p.Pos != 200 {
		t.Errorf("%+v", p)
	}
	// A folder that can't be written to: what's there stays
	dir := filepath.Dir(s.Path)
	if os.Getuid() != 0 {
		if err := os.Remove(filepath.Join(dir, "positions.lock")); err != nil {
			t.Fatal(err)
		}
		os.Chmod(dir, 0o500)
		if err := s.Clear(); err == nil {
			t.Error("cleared")
		}
		os.Chmod(dir, 0o700)
		if _, ok := s.Get("/a.mkv"); !ok {
			t.Error("the place is gone")
		}
	}
}

func TestPlacesThatCantBeRead(t *testing.T) {
	for _, text := range []string{"{", "[]", "null", `{"/secret.mkv": `} {
		s := newStore(t, text)
		if _, err := s.Places(); err != ErrUnreadable {
			t.Errorf("%q: %v", text, err)
		}
		if _, ok := s.Get("/secret.mkv"); ok {
			t.Errorf("%q: a place", text)
		}
		if err := s.Clear(); err != nil {
			t.Error(err)
		}
		if all, err := s.Places(); err != nil || len(all) != 0 {
			t.Error(all, err)
		}
	}
	// None yet: nothing is made for a look, or to have it forgotten or cleared
	s := newStore(t, "")
	all, err := s.Places()
	if err := s.Clear(); err != nil {
		t.Error(err)
	}
	if err := s.Forget(func(string) bool { return true }); err != nil {
		t.Error(err)
	}
	if _, there := os.Stat(filepath.Dir(s.Path)); err != nil || len(all) != 0 || there == nil {
		t.Error(all, err, there)
	}
}

func TestTheThousandWatchedLastStay(t *testing.T) {
	s := newStore(t, "")
	var text strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&text, `, "/%d.mkv": {"pos": 100, "dur": 600, "t": %d}`, i, 1000+i)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte("{"+text.String()[2:]+"}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Now = func() time.Time { return time.Unix(3000, 0) }
	if err := s.Save("/new.mkv", Place{Pos: 100}); err != nil {
		t.Fatal(err)
	}
	all, _ := s.Places()
	_, first := all["/0.mkv"]
	_, second := all["/1.mkv"]
	if _, there := all["/new.mkv"]; len(all) != 1000 || first || !second || !there {
		t.Errorf("%d kept: first %v, second %v, new %v", len(all), first, second, there)
	}
}
