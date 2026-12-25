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
	k := KnownSpeaker(c)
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
	if k := KnownSpeaker(c); k != nil {
		k.Learn(ctx)
	}
}

// KnownSpeaker is nil for a speaker that can't be followed.
func KnownSpeaker(c device.SpeakerConfig) *Known {
	if c.Name == "" || c.Given {
		return nil
	}
	about := device.AboutSpeaker(c.Kind)
	port, err := speaker.Port(c, about.Port)
	if about.ID == nil && !about.ByMAC() || err != nil {
		return nil
	}
	at := func(host string) device.SpeakerConfig {
		there := c
		there.Host = host
		return there
	}
	k := &Known{Kind: c.Kind, Name: c.Name, Host: c.Host, Port: port, ByMAC: about.ByMAC(), Another: errAnotherSpeaker,
		ID: func(ctx context.Context, host string) (string, bool) { return about.ID(ctx, at(host)) },
		Again: func(ctx context.Context, is func(context.Context, string) bool) string {
			return discover.SpeakerAgain(ctx, about.Search, is)
		},
		Save: func(from, to string) bool { return RememberSpeaker(c.Kind, c.Name, from, to) }}
	if about.Knock != nil {
		k.Knock = func(ctx context.Context, host string) bool { return about.Knock(ctx, at(host)) }
	}
	return k
}
