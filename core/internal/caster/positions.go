package caster

import (
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/places"
)

// LibraryPrefix starts the name of a library's video: library:<name>:<id>
const LibraryPrefix = "library:"

// Positions remembers where each video was stopped, by its path or link (places.Store).
type Positions struct {
	Path string
	now  func() time.Time // for the tests
}

func (p *Positions) store() *places.Store { return &places.Store{Path: p.Path, Now: p.now} }

// Saved is where to go on with a video, in seconds: 0 when nothing is remembered, or the place
// is too near the start or the end to be worth it.
func (p *Positions) Saved(src string) int {
	place, _ := p.store().Get(src)
	return place.ResumeAt()
}

// Has says whether this computer remembers anything for a video, even a place Saved doesn't
// go on from (which means: start over, not where the server says).
func (p *Positions) Has(src string) bool {
	_, ok := p.store().Get(src)
	return ok
}

// Forget is for a video that's started over. A library's keeps a 0, so its row and the next play
// start at the beginning rather than where the server says it was stopped.
func (p *Positions) Forget(src string) error {
	if strings.HasPrefix(src, LibraryPrefix) {
		return p.Remember(src, 0, 0)
	}
	return p.store().Forget(func(s string) bool { return s == src })
}

// Remember notes where a video is, and its length, in seconds.
func (p *Positions) Remember(src string, pos, length float64) error {
	return p.store().Save(src, places.Place{Pos: pos, Length: length})
}

// seen notes where a video is that's on a TV, and whether it has come to its end.
func (p *Positions) seen(it item, of places.Media, pos, length float64, ended bool) error {
	return p.store().Save(it.Src, places.Place{Pos: pos, Length: length, Watched: ended, Title: displayTitle(it), Media: of})
}

// remembered is what's remembered of a video: nothing when it's of another file that was at its path, or
// of another server's video.
func (p *preparer) remembered(it item) (place places.Place, ok bool) {
	if place, ok = p.positions.store().Get(it.Src); !ok {
		return place, false
	}
	switch {
	case it.Kind == "file":
		ok = !place.Stale(it.Src)
	case it.Kind == "library" && place.Media.Server != "" && p.library != nil:
		same, _, err := p.library.SameServer(it.Src, place.Media.Server)
		ok = same && err == nil
	}
	return place, ok
}

// sameLength is how far apart two looks at one video's length may be, in seconds. It has to do for a
// file's place from before the file's size and time were kept with it.
const sameLength = 2

// placeLost says why a file's place isn't gone on from, now that its length is known: "" when it is, or
// there's none to go on from.
func (p *preparer) placeLost(it item, length float64) string {
	place, ok := p.positions.store().Get(it.Src)
	if !ok || place.ResumeAt() == 0 {
		return ""
	}
	if off := place.Length - length; place.Stale(it.Src) ||
		place.Media.Time == 0 && (place.Length <= 0 || length <= 0 || off > sameLength || off < -sameLength) {
		return lostPlace + clock(place.Pos) + ": it plays from its start"
	}
	return ""
}
