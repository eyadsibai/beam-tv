package caster

import (
	"bytes"
	"errors"
	"math"
	"regexp"
	"time"
)

// subtitleOffset is one queue item's cumulative delay, in milliseconds.
// Its zero value is the original timing. Copying it for a seek or reload
// preserves the item; a new item gets a fresh zero value.
type subtitleOffset int64

var subtitleAdjustment = regexp.MustCompile(`^[+-](?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)$`)

// Use the representable duration range, so a sequence of otherwise valid
// adjustments cannot overflow or produce an unrepresentable timeline.
const maxSubtitleOffset = subtitleOffset(math.MaxInt64 / int64(time.Millisecond))

func (o subtitleOffset) adjusted(word string) (subtitleOffset, error) {
	if word == "reset" {
		return 0, nil
	}
	if !subtitleAdjustment.MatchString(word) {
		return o, errors.New("subtitle offset is a signed number of seconds, or reset")
	}
	change, err := time.ParseDuration(word + "s")
	if err != nil {
		return o, errors.New("subtitle offset is outside the supported duration range")
	}
	// Subtitle timestamps are millisecond-precise. Round only the
	// increment to that precision and keep the cumulative value integral.
	if o < -maxSubtitleOffset || o > maxSubtitleOffset {
		return o, errors.New("subtitle offset is outside the supported duration range")
	}
	delta := subtitleOffset(change.Milliseconds())
	switch remainder := change % time.Millisecond; {
	case remainder >= time.Millisecond/2:
		delta++
	case remainder <= -time.Millisecond/2:
		delta--
	}
	next := o + delta
	if next < -maxSubtitleOffset || next > maxSubtitleOffset {
		return o, errors.New("subtitle offset is outside the supported duration range")
	}
	return next, nil
}

func (o subtitleOffset) seconds() float64 {
	return float64(o) / 1000
}

// render derives captions from the original bytes for an explicit load.
// A positive offset delays the source cues; a conversion beginning further
// into the video advances them by its source start. Every load recomputes
// from the original, avoiding compounded offsets or lost clipped cues.
func (o subtitleOffset) render(original []byte, from float64) ([]byte, error) {
	if math.IsNaN(from) || math.IsInf(from, 0) || from < 0 || from > float64(math.MaxInt64)/float64(time.Second) {
		return nil, errors.New("invalid subtitle stream start")
	}
	if o < -maxSubtitleOffset || o > maxSubtitleOffset {
		return nil, errors.New("subtitle offset is outside the supported duration range")
	}
	shift := o.seconds() - from
	if shift == 0 {
		return bytes.Clone(original), nil
	}
	return shiftSubtitleCues(original, shift), nil
}
