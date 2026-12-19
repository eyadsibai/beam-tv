package remotev2

import "strings"

// KeyCode is a key of the remote protocol (RemoteKeyCode in remotemessage.proto).
type KeyCode int

// Direction is how a key is pressed (RemoteDirection).
type Direction int

// The directions. A press is Short; a long press is StartLong, then EndLong.
const (
	StartLong Direction = 1
	EndLong   Direction = 2
	Short     Direction = 3
)

// The keys this package itself needs by name.
const (
	KeyDpadCenter KeyCode = 23
	KeyPower      KeyCode = 26
	KeyVolumeUp   KeyCode = 24
	KeyVolumeDown KeyCode = 25
	KeyVolumeMute KeyCode = 164
)

// Key is the key a name stands for, as androidtvremote2's send_key_command reads one: any
// case, with or without "KEYCODE_" in front ("power", "POWER" and "KEYCODE_POWER" are
// all 26). ok is false for a name the protocol hasn't got.
func Key(name string) (code KeyCode, ok bool) {
	name = strings.ToUpper(name)
	if !strings.HasPrefix(name, "KEYCODE_") {
		name = "KEYCODE_" + name
	}
	code, ok = keyCodes[name]
	return code, ok
}

// KeyNames is every key name the protocol has, KEYCODE_ prefix and all.
func KeyNames() []string {
	out := make([]string, 0, len(keyCodes))
	for name := range keyCodes {
		out = append(out, name)
	}
	return out
}
