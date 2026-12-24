package lg

import "github.com/eyadsibai/rimokon/core/internal/device"

// What an unpaired LG TV lets this computer see: that somebody said No, or nobody anything, and
// whether its port answers. Its power state it tells only a client it knows.
func init() {
	device.RegisterPairWords("lg", device.PairWords{
		device.PairDenied:     {Seen: "The TV refused this computer.", Try: "run it again and choose Yes on the TV."},
		device.PairUnanswered: {Seen: "Nobody answered the prompt on the TV.", Try: "run it again and choose Yes on the TV within 2 minutes."},
		device.PairPortShut: {Seen: "The TV's address answers, but refuses the remote's port.",
			Likely: "LG Connect Apps (or Mobile TV On) is off, or the TV is in standby.",
			Try:    "turn the TV on, then check that setting under Network."},
	})
}
