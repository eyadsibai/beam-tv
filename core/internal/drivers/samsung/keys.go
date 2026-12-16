package samsung

import "strings"

// aliases are the key names lgtv and androidtv take (and the bar's remote sends) where
// Samsung's differ. INFO is KEY_INFO, the same name: Samsung lists it (Info, 457) and
// samsungtvws sends it, but what it does on a Tizen TV is unverified. The Smart Remote has no
// Info key; Samsung's help has Select show a broadcast's details (#305).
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
