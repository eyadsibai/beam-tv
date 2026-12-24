package samsung

import (
	"context"
	"errors"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// A TV may say No with no prompt, since it was told No before; that looks just as when somebody
// says it now. The way back is the same for both, and for a prompt that never showed.
func init() {
	device.RegisterPairWords("samsung", device.PairWords{
		device.PairDenied:     {Seen: "The TV refused this computer.", Try: forgetBeam},
		device.PairUnanswered: {Seen: "Nobody answered the prompt on the TV.", Try: "accept the prompt on the TV. If none appears, " + forgetBeam},
		device.PairNoWord:     {Seen: "The TV didn't say whether it lets this computer in.", Try: "accept the prompt on the TV. If none appears, " + forgetBeam},
		device.PairStandby:    {Seen: "The TV is in standby.", Try: "turn it on and run it again."},
		device.PairPortShut: {Seen: "The TV's address answers, but refuses the remote's port.",
			Likely: "the TV is still starting.", Try: "wait a minute and run it again."},
	})
}

// The kinds of a remoteErr that also say why (device.PairCauseOf).
var (
	errDenied   = errors.Join(device.ErrNotPaired, device.ErrPairDenied)
	errPortShut = errors.Join(device.ErrUnreachable, syscall.ECONNREFUSED)
	errNoWord   = errors.Join(device.ErrNoAnswer, device.ErrPairNoWord)
)

// standby is ErrOff for a TV that says it's in standby, else nil: an answer without a power
// state, or with one that isn't known, says nothing about it.
func (in info) standby() error {
	if state, _ := in.dev.Get("PowerState").(string); in.described && state == "standby" {
		return device.ErrOff
	}
	return nil
}

// InStandby asks the TV at the address set up what it is (device.StandbyTeller).
func (d *Driver) InStandby(ctx context.Context) bool {
	in, ok := d.deviceInfo(ctx, d.host, restWait)
	return ok && in.standby() != nil
}
