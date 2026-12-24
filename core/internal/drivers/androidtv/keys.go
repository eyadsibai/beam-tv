package androidtv

import (
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// keys are the key names lgtv and samsungtv take (and the bar's remote sends), as Android's,
// as androidtv's KEYS. POWER toggles (TV_POWER, STB_POWER and AVR_POWER do nothing on a
// real TV): beam on and off press it only knowing the TV is the other way, and beam key
// POWER presses it as asked.
var keys = map[string]string{
	"UP": "DPAD_UP", "DOWN": "DPAD_DOWN", "LEFT": "DPAD_LEFT", "RIGHT": "DPAD_RIGHT",
	"ENTER": "DPAD_CENTER", "OK": "DPAD_CENTER", "SELECT": "DPAD_CENTER",
	"BACK": "BACK", "RETURN": "BACK", "EXIT": "BACK", "HOME": "HOME", "MENU": "MENU", "INFO": "INFO",
	"VOLUMEUP": "VOLUME_UP", "VOLUMEDOWN": "VOLUME_DOWN", "MUTE": "VOLUME_MUTE",
	"PLAY": "MEDIA_PLAY", "PAUSE": "MEDIA_PAUSE", "PLAYPAUSE": "MEDIA_PLAY_PAUSE", "STOP": "MEDIA_STOP",
	"FF": "MEDIA_FAST_FORWARD", "FASTFORWARD": "MEDIA_FAST_FORWARD", "REW": "MEDIA_REWIND",
	"REWIND": "MEDIA_REWIND", "NEXT": "MEDIA_NEXT", "PREV": "MEDIA_PREVIOUS", "PREVIOUS": "MEDIA_PREVIOUS",
	"CHANNELUP": "CHANNEL_UP", "CHANNELDOWN": "CHANNEL_DOWN", "SOURCE": "TV_INPUT", "INPUT": "TV_INPUT",
	"POWER": "POWER", "SEARCH": "SEARCH", "SETTINGS": "SETTINGS", "GUIDE": "GUIDE",
	"RED": "PROG_RED", "GREEN": "PROG_GREEN", "YELLOW": "PROG_YELLOW", "BLUE": "PROG_BLUE",
	"0": "0", "1": "1", "2": "2", "3": "3", "4": "4", "5": "5", "6": "6", "7": "7", "8": "8", "9": "9",
}

// mediaVerbs are beam's media commands, as key names.
var mediaVerbs = map[string]string{"play": "PLAY", "pause": "PAUSE", "stop": "STOP", "ff": "FF", "rew": "REW",
	"next": "NEXT", "prev": "PREV"}

// keyCode is the key a name stands for, as androidtv's key_code and then the library read
// it: beam's name (any case, with or without _), else Android's own (KEYCODE_ optional).
// ok is false for a name the protocol hasn't got.
func keyCode(name string) (remotev2.KeyCode, bool) {
	n, _ := keyName(name)
	if k, ok := keys[strings.ReplaceAll(n, "_", "")]; ok {
		n = k
	} else if k, ok := keys[n]; ok {
		n = k
	}
	return remotev2.Key(n)
}

// keyName is a key's name as keyCode and isInfo read it: upper case, without the spaces around
// it, and without KEYCODE_, which android says it had (Android's own name, then).
func keyName(name string) (n string, android bool) {
	return strings.CutPrefix(strings.ToUpper(textfmt.Strip(name)), "KEYCODE_")
}
