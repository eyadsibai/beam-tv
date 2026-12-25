package config

import (
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// Rimokon's own names for the kinds, in the order that people read them. Each has a driver.
var (
	OwnKinds        = []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec"}
	OwnSpeakerKinds = []string{"sonos", "heos", "musiccast", ReceiverKind}
)

// What a TV or a speaker is when nothing says its kind: the only ones that Rimokon knew at first.
const (
	DefaultKind        = "lg"
	DefaultSpeakerKind = "sonos"
	ReceiverKind       = "denon-avr"
)

// OneOf is the names as a sentence has them: "a, b or c".
func OneOf(names []string) string {
	last := len(names) - 1
	if last < 1 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:last], ", ") + " or " + names[last]
}

// notCast are the values of a TV's cast field that don't ask for Google Cast.
var notCast = []string{"", "0", "no", "off", "false", "dlna"}

// CastOn says whether a TV's cast field asks for Google Cast.
func CastOn(field string) bool { return !slices.Contains(notCast, textfmt.Lower(field)) }
