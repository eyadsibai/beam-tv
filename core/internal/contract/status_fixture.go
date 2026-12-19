//go:build linux || darwin

package contract

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

// InactiveScreenJSON is the screen part of beam status --json in a fresh
// packaged test home. Linux has tv-screen installed but no running wireless
// screen; on macOS tv-screen cannot report its status.
func InactiveScreenJSON() json.RawMessage {
	if runtime.GOOS != "linux" {
		return json.RawMessage(`{}`)
	}
	return json.RawMessage(`{
    "active": false,
    "mode": "",
    "layout": "",
    "output": "",
    "sunshine": false,
    "streaming": false,
    "audio": "tv"
  }`)
}

// StatusGolden reads an exact status JSON fixture with the empty screen
// placeholder filled in for the platform. Tests that stub tv-screen keep
// their own screen expectations.
func StatusGolden(t testing.TB, name string) string {
	t.Helper()
	s := Golden(t, name)
	const empty = `"screen": {}`
	if strings.Count(s, empty) != 1 {
		t.Fatalf("fixture %s must have one empty screen placeholder", name)
	}
	return strings.Replace(s, empty, `"screen": `+string(InactiveScreenJSON()), 1)
}
