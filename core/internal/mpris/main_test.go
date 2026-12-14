package mpris

import (
	"os"
	"testing"
)

// Nothing here reads or writes your settings or your log: HOME and XDG's folders are a
// scratch folder's.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "beam-mpris-test-")
	if err != nil {
		panic(err)
	}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "XDG_CACHE_HOME"} {
		os.Setenv(k, dir)
	}
	os.Unsetenv("DBUS_SESSION_BUS_ADDRESS")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
