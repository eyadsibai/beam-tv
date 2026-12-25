package device

import (
	"context"
	"strconv"
)

// DecibelVolume is a receiver's native half-decibel level. Minimum is a
// distinct receiver-reported setting (no numeric dB value).
type DecibelVolume struct {
	HalfDB  int
	Minimum bool
}

func (v DecibelVolume) String() string {
	if v.Minimum {
		return "minimum"
	}
	return strconv.FormatFloat(float64(v.HalfDB)/2, 'f', -1, 64) + " dB"
}

type ReceiverStatus struct {
	Volume                  *DecibelVolume
	Power, Input, SoundMode string
}

// ReceiverSpeaker is a speaker that uses native dB, power, input and surround
// controls. Its percent-volume methods refuse ambiguous percentage writes.
type ReceiverSpeaker interface {
	VolumeDB(context.Context) (DecibelVolume, error)
	SetVolumeDB(context.Context, DecibelVolume) error
	StepVolumeDB(context.Context, bool) error
	Power(context.Context, bool) error
	Input(context.Context, string) error
	SoundMode(context.Context, string) error
}

// ReceiverLink identifies the configured TV and chosen receiver input. Only
// an explicit link may pass this to a receiver's coordinated power operation.
type ReceiverLink struct {
	TVName, TVKind, TVHost, Input string
	CECAddress                    int // logical address on an explicitly selected CEC adapter
}

type ReceiverLinkPower interface {
	LinkPower(context.Context, ReceiverLink, bool) error
}

// NativeVolumeWrite serializes a potentially louder dB command with percentage
// writes, including ones through a TV link. A percentage limit cannot safely
// be converted to an AVR level. Muting and explicit reductions don't need it.
func (t AudioTarget) NativeVolumeWrite(ctx context.Context, send func() error) error {
	return t.guarded(ctx, func(_ context.Context, limit int, active bool) error {
		if active {
			return volumePolicyError("the active volume limit is a percentage and can't be checked against dB; use vol down or mute")
		}
		return send()
	}, nil)
}
