// Package config reads and writes Beam's plain settings and merges the learned and configured TV fields.
package config

import (
	"os"
	"strings"
)

// Prefixes of the TV and speaker settings.
const (
	TVPrefix      = "BEAM_TV_"
	SonosPrefix   = "BEAM_SONOS_"
	SpeakerPrefix = "BEAM_SPEAKER_"
)

// TVKinds maps the kinds a config may name to Beam's own.
var TVKinds = map[string]string{"lg": "lg", "lgtv": "lg", "webos": "lg", "samsung": "samsung",
	"samsungtv": "samsung", "tizen": "samsung", "android": "androidtv", "androidtv": "androidtv",
	"googletv": "androidtv", "roku": "roku", "rokutv": "roku", "dlna": "dlna", "other": "dlna", "chromecast": "chromecast",
	"googlecast": "chromecast", "nest": "chromecast", "cec": "cec", "hdmi": "cec", "hdmicec": "cec"}

// CastAddressVariable is the one that casting goes by before the TV's own, whatever its kind.
const CastAddressVariable = "CAST_HOST"

// AddressVariable is the variable that gives a TV of the kind another address for one command (or,
// for HDMI-CEC, another adapter): "" for a kind that has none.
func AddressVariable(kind string) string {
	switch kind {
	case "lg":
		return "LGTV_HOST"
	case "samsung":
		return "SAMSUNGTV_HOST"
	case "androidtv":
		return "ANDROIDTV_HOST"
	case "roku":
		return "ROKUTV_HOST"
	case "chromecast", "dlna":
		return CastAddressVariable
	case "cec":
		return "CECTV_ADAPTER"
	}
	return ""
}

// OtherAddress is the address that a TV of the kind has for this command instead of its own:
// what AddressVariable's variable says, "" when it says nothing.
func OtherAddress(kind string) string {
	if v := AddressVariable(kind); v != "" {
		return os.Getenv(v)
	}
	return ""
}

// SpeakerKinds maps the kinds a speaker may be written as to Beam's own.
var SpeakerKinds = map[string]string{"sonos": "sonos", "heos": "heos", "denon": "heos", "marantz": "heos",
	"musiccast": "musiccast", "yamaha": "musiccast", ReceiverKind: ReceiverKind}

// Omission and an explicit default must preserve the same endpoint during setup.
var defaultSpeakerPorts = map[string]string{ReceiverKind: "23"}

// IsTVKey: BEAM_TV_<name>, name lowercase letters, digits and _.
func IsTVKey(key string) bool {
	return strings.HasPrefix(key, TVPrefix) && isName(key[len(TVPrefix):])
}

func isName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Setting is a setting from the environment first, then the saved settings; def when
// neither has a non-empty value.
func Setting(name, def string) (string, error) {
	if err := requireTOML(); err != nil {
		return "", err
	}
	if v := os.Getenv(name); v != "" {
		return v, nil
	}
	s, err := Settings()
	if err != nil {
		return "", err
	}
	if v := s.Value(name); v != "" {
		return v, nil
	}
	return def, nil
}
