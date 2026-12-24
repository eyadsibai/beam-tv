package follow

import (
	"context"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

var errAnotherSpeaker = AnotherOf("speaker")

// Speaker is c with the address the speaker has now (Known.Where), Found when that isn't the one it was saved
// with. One given by its address, or of a kind that has no id, is as it was.
func Speaker(ctx context.Context, c device.SpeakerConfig, look bool) (device.SpeakerConfig, error) {
	k := knownSpeaker(c)
	if k == nil {
		return c, nil
	}
	host, err := k.Where(ctx, look)
	if err != nil {
		return c, err
	}
	c.Host, c.Found = host, k.Moved()
	return c, nil
}

// LearnSpeaker is Known.Learn for a speaker that setup saved.
func LearnSpeaker(ctx context.Context, c device.SpeakerConfig) {
	if k := knownSpeaker(c); k != nil {
		k.Learn(ctx)
	}
}

// IsSpeaker is Known.Is for a speaker.
func IsSpeaker(ctx context.Context, c device.SpeakerConfig, host string) (same, told bool) {
	if k := knownSpeaker(c); k != nil {
		return k.Is(ctx, host)
	}
	return false, false
}

// knownSpeaker is nil for a speaker that can't be followed.
func knownSpeaker(c device.SpeakerConfig) *Known {
	if c.Name == "" || c.Given {
		return nil
	}
	about := device.AboutSpeaker(c.Kind)
	port, err := speaker.Port(c, about.Port)
	if about.ID == nil || err != nil {
		return nil
	}
	return &Known{Kind: c.Kind, Name: c.Name, Host: c.Host, Port: port, Another: errAnotherSpeaker,
		ID: func(ctx context.Context, host string) (string, bool) {
			there := c
			there.Host = host
			return about.ID(ctx, there)
		},
		Again: func(ctx context.Context, is func(context.Context, string) bool) string {
			return discover.SpeakerAgain(ctx, about.Search, is)
		},
		Save: func(from, to string) bool { return RememberSpeaker(c.Kind, c.Name, from, to) }}
}
