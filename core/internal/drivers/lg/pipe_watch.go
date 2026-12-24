package lg

import (
	"github.com/eyadsibai/rimokon/core/internal/py"
)

// sayVolume says the TV's own volume and mute when getVolume's subscription tells of a
// change: the TV's remote was used, or a key the pipe sent landed (#617). The subscription's
// own answer is where it starts and says nothing (the bar has it from beam status); when
// that answer has no level it can read (refused, none, out of range), the first level after
// it is a change and is said. The line is the TV's even with a speaker linked, whose level
// stays the one the bar shows. An answer without a level is no change. Called with p.mu held.
func (p *pipeState) sayVolume(payload *py.Object) {
	first := !p.volumeHeard
	p.volumeHeard = true
	vol, err := volumeOf(payload)
	if err != nil || !vol.Known || p.volume != nil && *p.volume == vol {
		return
	}
	p.volume = &vol
	if !first {
		p.emit(obj("volume", intNum(vol.Level), "muted", vol.Muted))
	}
}
