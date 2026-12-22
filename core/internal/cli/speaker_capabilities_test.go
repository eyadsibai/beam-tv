package cli

import (
	"context"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

type speakerWithTransport struct{ device.Speaker }

func (speakerWithTransport) TransportCommand(context.Context, string) (string, error) {
	return "", nil
}

type speakerWithPlayback struct{ device.Speaker }

func (speakerWithPlayback) Playback(context.Context) (string, error) { return "PLAYING", nil }

func TestSpeakerPlayPauseCapability(t *testing.T) {
	for _, test := range []struct {
		kind   string
		driver device.Speaker
		want   bool
	}{
		{"sonos", speakerWithTransport{}, true},
		{"sonos", speakerWithPlayback{}, false},
		{"heos", speakerWithPlayback{}, false},
		{"musiccast", speakerWithPlayback{}, false},
		{"heos", speakerWithTransport{}, false},
		{"sonos", nil, false},
	} {
		if got := speakerCanPlayPause(test.kind, test.driver); got != test.want {
			t.Errorf("%s %T capability: %v, want %v", test.kind, test.driver, got, test.want)
		}
	}
}
