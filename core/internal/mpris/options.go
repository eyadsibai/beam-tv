package mpris

import "io"

// Options are what beam mpris is run with: one type for every platform, so a field can't be
// added to one and not the other.
type Options struct {
	Stdout, Stderr io.Writer
	Beam           string // the beam it runs: beam tv <key>, beam tv status, beam vol
	Cast           string // the cast it runs, for the caster's keys
	Kind           string // the TV's kind (lg when none is set up)
	Speaker        bool   // a speaker is linked: beam vol is the speaker's, so no volume is offered
	Calls          Calls  // pausing the TV while this computer is on a call
}
