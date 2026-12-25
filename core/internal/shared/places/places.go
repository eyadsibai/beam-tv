// Package places keeps where each video was stopped, in cast's positions.json: for the caster, which
// writes it, and for the lists of videos and of a library's items. The file holds paths and links, which
// may carry tokens, so only this user can read it, and none of that goes in an error.
package places

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const (
	most     = 1000 // the ones watched last stay
	earliest = 30   // seconds: a video that was hardly begun starts over
	// A video is watched once this part of it is left, or this many seconds if that's less
	tailPart, tailMost = 0.05, 60
	lockWait           = time.Second // a cast isn't held up for longer
)

// ErrUnreadable is a file that's there and isn't ours, or can't be read.
var ErrUnreadable = errors.New("couldn't read the saved places")

// Watched is whether a video of this length counts as watched at pos, both in seconds. One whose length
// isn't known never does.
func Watched(pos, length float64) bool {
	return length > 0 && pos >= length-min(length*tailPart, tailMost)
}

// ResumeAt is where to go on with a video that was stopped at pos: 0 when that's too near its start, or
// it's watched.
func ResumeAt(pos, length float64) int {
	if pos < earliest || Watched(pos, length) {
		return 0
	}
	return int(pos)
}

// Media tells a video from another one that has its path, or its name in a library.
type Media struct {
	Size, Time int64  // a file's, the time in nanoseconds
	Server     string // a library item's (library.Identity)
}

// FileMedia is a file's, none when it isn't there.
func FileMedia(path string) Media {
	st, err := os.Stat(path)
	if err != nil {
		return Media{}
	}
	return Media{Size: st.Size(), Time: st.ModTime().UnixNano()}
}

// Place is where a video was when Rimokon last saw it.
type Place struct {
	Pos, Length float64
	Watched     bool
	Media       Media // none in a place from before it was kept
	Title       string
	At          time.Time

	marked bool // it says whether it's watched: an older one goes by its place
}

// ResumeAt is where to go on with it.
func (p Place) ResumeAt() int {
	switch {
	case p.Watched, p.marked && p.Pos < earliest:
		return 0
	case p.marked:
		return int(p.Pos)
	}
	return ResumeAt(p.Pos, p.Length)
}

// Stale is whether it's of another file than the one that's at path now. One from before that was kept can't say.
func (p Place) Stale(path string) bool { return p.Media.Time != 0 && p.Media != FileMedia(path) }

// Old is whether it's from before a place said which video it's of.
func (p Place) Old() bool { return !p.marked }

// Store is the file. What's read is always the file as it is now, never what this process last knew: a
// place that was cleared isn't written back.
type Store struct {
	Path string
	Now  func() time.Time // nil: the time
}

// Default is cast's own.
func Default() *Store {
	return &Store{Path: filepath.Join(filepath.Dir(config.StateDir()), "cast", "positions.json")}
}

func (s *Store) read() (*py.Object, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return py.NewObject(), nil
	}
	if err == nil {
		if v, err := py.LoadText(data); err == nil && py.AsObject(v) != nil {
			return py.AsObject(v), nil
		}
	}
	return nil, ErrUnreadable
}

// Places are all of them, by path, link or library item.
func (s *Store) Places() (map[string]Place, error) {
	o, err := s.read()
	if err != nil {
		return nil, err
	}
	all := map[string]Place{}
	for _, src := range o.Keys {
		if p, ok := placeOf(py.AsObject(o.Vals[src])); ok {
			all[src] = p
		}
	}
	return all, nil
}

// Get is a video's place, and whether there's one. A file that can't be read has none.
func (s *Store) Get(src string) (Place, bool) {
	o, err := s.read()
	if err != nil {
		return Place{}, false
	}
	return placeOf(py.AsObject(o.Get(src)))
}

func placeOf(o *py.Object) (p Place, ok bool) {
	if !py.Truthy(o) {
		return p, false
	}
	n := map[string]float64{}
	for _, k := range []string{"pos", "dur", "t", "size", "mtime"} {
		if !o.Has(k) {
			continue
		}
		if n[k], ok = number(o.Get(k)); !ok {
			return p, false // not one that cast wrote
		}
	}
	p = Place{Pos: n["pos"], Length: n["dur"], At: time.Unix(int64(n["t"]), 0)}
	p.Watched, p.marked = o.Get("watched").(bool)
	p.Title, _ = o.Get("title").(string)
	p.Media.Server, _ = o.Get("server").(string)
	// (a float hasn't the digits of a time in nanoseconds)
	p.Media.Size, p.Media.Time = whole(o.Get("size")), whole(o.Get("mtime"))
	return p, true
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case py.Number:
		return n.Float(), true
	}
	return 0, false
}

func whole(v any) int64 {
	n, _ := v.(py.Number)
	i, _ := strconv.ParseInt(string(n), 10, 64)
	return i
}

// Save notes where a video is, now. One that's watched is at its start again.
func (s *Store) Save(src string, p Place) error {
	if p.Watched = p.Watched || Watched(p.Pos, p.Length); p.Watched {
		p.Pos = 0
	}
	o := py.NewObject().Set("pos", int(p.Pos)).Set("dur", int(p.Length)).Set("t", int(s.now().Unix())).Set("watched", p.Watched)
	if p.Title != "" {
		o.Set("title", p.Title)
	}
	if p.Media.Server != "" {
		o.Set("server", p.Media.Server)
	}
	if p.Media.Time != 0 {
		o.Set("size", int(p.Media.Size)).Set("mtime", int(p.Media.Time))
	}
	return s.change(func(all *py.Object) bool { all.Set(src, o); return true })
}

// Forget drops the places that gone says.
func (s *Store) Forget(gone func(src string) bool) error {
	if _, err := os.Stat(s.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return s.change(func(all *py.Object) bool {
		was := len(all.Keys)
		all.Keys = slices.DeleteFunc(all.Keys, func(src string) bool {
			if !gone(src) {
				return false
			}
			delete(all.Vals, src)
			return true
		})
		return len(all.Keys) != was
	})
}

// Clear drops them all, also those of a file that can't be read.
func (s *Store) Clear() error {
	unlock, err := s.lock()
	if err != nil || unlock == nil {
		return err
	}
	defer unlock()
	return config.WritePrivate(s.Path, []byte("{}"))
}

// change reads, changes and writes the file while no other process does.
func (s *Store) change(do func(all *py.Object) bool) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	all, err := s.read()
	if err != nil {
		all = py.NewObject() // a cast goes on remembering
	}
	if !do(all) {
		return nil
	}
	if len(all.Keys) > most {
		at := func(src string) float64 {
			t, _ := number(py.AsObject(all.Vals[src]).Get("t"))
			return t
		}
		slices.SortStableFunc(all.Keys, func(a, b string) int { return cmp.Compare(at(a), at(b)) })
		for _, src := range all.Keys[:len(all.Keys)-most] {
			delete(all.Vals, src)
		}
		all.Keys = all.Keys[len(all.Keys)-most:]
	}
	return config.WritePrivate(s.Path, []byte(py.Dumps(all, true)))
}

// lock holds the others off. unlock is nil when there's no folder yet, so nothing to hold.
func (s *Store) lock() (unlock func(), err error) {
	path := strings.TrimSuffix(s.Path, ".json") + ".lock"
	unlock, err = runtime.Lock(path, lockWait)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return unlock, err
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
