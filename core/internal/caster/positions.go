package caster

import (
	"cmp"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

const (
	resumeMin, resumeTail = 30, 60 // resume only past 30 s and more than 60 s before the end
	positionsKept         = 1000
	// LibraryPrefix starts the name of a library's video: library:<name>:<id>
	LibraryPrefix = "library:"
)

// Positions remembers where each video was stopped, by its path or link. The file holds links,
// which may carry tokens, so only this user can read it. The Python library.py reads it too.
type Positions struct {
	Path string
	mu   sync.Mutex
	now  func() time.Time // for the tests
}

func (p *Positions) read() *py.Object {
	if data, err := os.ReadFile(p.Path); err == nil {
		if v, err := py.LoadText(data); err == nil && py.AsObject(v) != nil {
			return py.AsObject(v)
		}
	}
	return py.NewObject()
}

func (p *Positions) get(src string) *py.Object {
	p.mu.Lock()
	defer p.mu.Unlock()
	return py.AsObject(p.read().Get(src))
}

// Saved is where to go on with a video, in seconds: 0 when nothing is remembered, or the place
// is too near the start or the end to be worth it.
func (p *Positions) Saved(src string) int {
	o := p.get(src)
	pos, length := number(o.Get("pos")), number(o.Get("dur"))
	if pos >= resumeMin && (length == 0 || pos < length-resumeTail) {
		return int(pos)
	}
	return 0
}

// Has says whether this computer remembers anything for a video, even a place Saved doesn't
// go on from (which means: start over, not where the server says).
func (p *Positions) Has(src string) bool { return py.Truthy(p.get(src)) }

// Forget is for a video that's done, or started over. A library's keeps a 0, so its row and the
// next play start at the beginning rather than where the server says it was stopped.
func (p *Positions) Forget(src string) error {
	if strings.HasPrefix(src, LibraryPrefix) {
		return p.Remember(src, 0, 0)
	}
	return p.change(func(all *py.Object) {
		delete(all.Vals, src)
		all.Keys = slices.DeleteFunc(all.Keys, func(k string) bool { return k == src })
	})
}

// Remember notes where a video is, and its length, in seconds.
func (p *Positions) Remember(src string, pos, length float64) error {
	now := time.Now
	if p.now != nil {
		now = p.now
	}
	return p.change(func(all *py.Object) {
		all.Set(src, py.NewObject().Set("pos", int(pos)).Set("dur", int(length)).Set("t", int(now().Unix())))
	})
}

func (p *Positions) change(do func(*py.Object)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	all := p.read()
	do(all)
	if len(all.Keys) > positionsKept { // the most recent ones stay
		at := func(key string) float64 {
			switch t := py.AsObject(all.Vals[key]).Get("t").(type) {
			case int:
				return float64(t)
			case py.Number:
				return t.Float()
			}
			return 0
		}
		slices.SortStableFunc(all.Keys, func(a, b string) int { return cmp.Compare(at(a), at(b)) })
		for _, k := range all.Keys[:len(all.Keys)-positionsKept] {
			delete(all.Vals, k)
		}
		all.Keys = all.Keys[len(all.Keys)-positionsKept:]
	}
	return config.WritePrivate(p.Path, []byte(py.Dumps(all, true)))
}
