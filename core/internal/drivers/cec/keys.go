package cec

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// keys are the CEC user control codes (CEC_USER_CONTROL_CODE_* in libcec's
// include/cectypes.h, from the HDMI-CEC specification's <User Control Pressed> operands)
// for the key names the other TVs take, as cectv's KEYS.
var keys = map[string]int{
	"ENTER": 0x00, "OK": 0x00, "SELECT": 0x00,
	"UP": 0x01, "DOWN": 0x02, "LEFT": 0x03, "RIGHT": 0x04,
	"HOME": 0x09, "ROOTMENU": 0x09, // ROOT_MENU
	"MENU": 0x0A, "SETTINGS": 0x0A, // SETUP_MENU
	"CONTENTS": 0x0B,                               // CONTENTS_MENU
	"BACK":     0x0D, "RETURN": 0x0D, "EXIT": 0x0D, // EXIT
	"0": 0x20, "1": 0x21, "2": 0x22, "3": 0x23, "4": 0x24, // NUMBER0 ... NUMBER9
	"5": 0x25, "6": 0x26, "7": 0x27, "8": 0x28, "9": 0x29,
	"CHANNELUP": 0x30, "CHANNELDOWN": 0x31, "PREVIOUSCHANNEL": 0x32,
	"INPUT": 0x34, "SOURCE": 0x34, // INPUT_SELECT
	"INFO":   0x35, // DISPLAY_INFORMATION
	"PAGEUP": 0x37, "PAGEDOWN": 0x38,
	"POWER": 0x40, "VOLUMEUP": 0x41, "VOLUMEDOWN": 0x42, "MUTE": 0x43,
	"PLAY": 0x44, "STOP": 0x45, "PAUSE": 0x46, "RECORD": 0x47,
	"REW": 0x48, "REWIND": 0x48, "FF": 0x49, "FASTFORWARD": 0x49,
	"NEXT": 0x4B, "PREV": 0x4C, "PREVIOUS": 0x4C, // FORWARD, BACKWARD
	"GUIDE":     0x53,                  // ELECTRONIC_PROGRAM_GUIDE
	"PLAYPAUSE": 0x61,                  // PAUSE_PLAY_FUNCTION
	"MUTEON":    0x65, "MUTEOFF": 0x66, // MUTE_FUNCTION, RESTORE_VOLUME_FUNCTION
	"BLUE": 0x71, "RED": 0x72, "GREEN": 0x73, "YELLOW": 0x74, // F1_BLUE ... F4_YELLOW
}

// audioKeys are the keys an audio system takes, when there is one: cec-client's volup,
// voldown and mute.
var audioKeys = map[string]string{"VOLUMEUP": "volup", "VOLUMEDOWN": "voldown", "MUTE": "mute"}

// mediaKeys are beam's media verbs as keys.
var mediaKeys = map[string]string{"play": "PLAY", "pause": "PAUSE", "stop": "STOP", "ff": "FF", "rew": "REW",
	"next": "NEXT", "prev": "PREV"}

var rawCode = regexp.MustCompile(`^0X[0-9A-F]{1,2}$`)

// keyName is a key's name as cectv looks it up: name.strip().upper().replace("_", "").
func keyName(name string) string {
	return strings.ReplaceAll(upper(textfmt.Strip(name)), "_", "")
}

// upper is Python's str.upper(): unicode.ToUpper, and the letters that become two (ß is
// SS, ﬀ is FF), so a name cectv took, Go takes.
func upper(s string) string {
	var b strings.Builder
	for _, r := range s {
		if u, ok := upperSpecial[r]; ok {
			b.WriteString(u)
			continue
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String()
}

// upperSpecial are Unicode's SpecialCasing.txt unconditional upper-case mappings to more
// than one letter, those of the Latin letters (the ones that can spell a key's name).
var upperSpecial = map[rune]string{'ß': "SS", 'ﬀ': "FF", 'ﬁ': "FI", 'ﬂ': "FL", 'ﬃ': "FFI", 'ﬄ': "FFL",
	'ﬅ': "ST", 'ﬆ': "ST", 'ŉ': "ʼN", 'ǰ': "J̌", 'ẖ': "H̱", 'ẗ': "T̈", 'ẘ': "W̊", 'ẙ': "Y̊", 'ẚ': "Aʾ"}

// keyCode is a key's CEC user control code: a name from the shared vocabulary, or a raw
// code (0x00-0xFF). An unknown name is an Error of kind ErrCantDo naming the keys there are.
func keyCode(name string) (int, error) {
	n := keyName(name)
	if code, ok := keys[n]; ok {
		return code, nil
	}
	if rawCode.MatchString(n) {
		code, _ := strconv.ParseInt(n[2:], 16, 0)
		return int(code), nil
	}
	return 0, device.Errorf(device.ErrCantDo, fmt.Sprintf("no HDMI-CEC key %s (keys: %s, 0-9)", textfmt.Repr(name), keyList()))
}

// keyList is the key names, digits left out, sorted.
func keyList() string {
	var names []string
	for k := range keys {
		if len(k) != 1 || k[0] < '0' || k[0] > '9' {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
