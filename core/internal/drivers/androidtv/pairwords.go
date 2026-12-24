package androidtv

import "github.com/eyadsibai/rimokon/core/internal/device"

// An Android TV shows a code, so there's no No to undo. What its errors have already said (a
// wrong code, a closed pairing, how to try again) isn't repeated.
func init() {
	device.RegisterPairWords("androidtv", device.PairWords{
		device.PairClosed: {Likely: "it was cancelled on the TV, or took too long."},
		device.PairPortShut: {Seen: "The TV's address answers, but refuses the port to pair at.",
			Likely: "the TV is in standby or still starting.", Try: "turn it on, wait a minute, and run it again."},
	})
}
