package samsung

import "strings"

// aliases are the key names lgtv and androidtv take (and the bar's remote sends) where
// Samsung's differ.
var aliases = map[string]string{
	"BACK": "RETURN", "OK": "ENTER", "SELECT": "ENTER",
	"VOLUMEUP": "VOLUP", "VOLUMEDOWN": "VOLDOWN", "CHANNELUP": "CHUP", "CHANNELDOWN": "CHDOWN",
	"INPUT": "SOURCE", "FASTFORWARD": "FF", "REW": "REWIND", "BLUE": "CYAN",
}

// keyCode is a key from the shared vocabulary, in any case, as Samsung's KEY_ code; a
// KEY_ code passes through (upper-cased).
func keyCode(name string) string {
	k := strings.ToUpper(name)
	if strings.HasPrefix(k, "KEY_") {
		return k
	}
	if a, ok := aliases[k]; ok {
		k = a
	}
	return "KEY_" + k
}
