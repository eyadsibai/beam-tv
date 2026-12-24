package cli

import (
	"slices"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The kinds that messages list are those with a driver in the program. Kinds that a test here made
// up are left out.
func TestEveryOwnKindHasADriver(t *testing.T) {
	for _, kind := range config.OwnKinds {
		if !device.Has(kind) || device.About(kind).New == nil {
			t.Errorf("no driver for %s", kind)
		}
		if config.TVKinds[kind] != kind {
			t.Errorf("a TV in the settings can't be written as %s", kind)
		}
	}
	for _, kind := range config.OwnSpeakerKinds {
		if !device.HasSpeaker(kind) || config.SpeakerKinds[kind] != kind {
			t.Errorf("no driver for %s speakers, or it can't be written in the settings", kind)
		}
	}
	for written, kind := range config.TVKinds {
		if !slices.Contains(config.OwnKinds, kind) {
			t.Errorf("%s in the settings means %s, which isn't listed", written, kind)
		}
	}
	for written, kind := range config.SpeakerKinds {
		if !slices.Contains(config.OwnSpeakerKinds, kind) {
			t.Errorf("%s in the settings means the speaker kind %s, which isn't listed", written, kind)
		}
	}
}
