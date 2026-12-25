package mpris

import "io"

// Options are what beam mpris is run with: one type for every platform, so a field can't be
// added to one and not the other.
type Options struct {
	Stdout, Stderr io.Writer
	Beam           string // the beam it runs: beam tv <key>, beam tv status, beam vol
	Cast           string // the cast it runs, for the caster's keys
	Remote         bool   // the TV has one: with only something to cast to, only what's cast is shown
	Asked          bool   // the TV is asked now and then what it plays
	Speaker        bool   // a speaker is linked: beam vol is the speaker's, so no volume is offered
}
