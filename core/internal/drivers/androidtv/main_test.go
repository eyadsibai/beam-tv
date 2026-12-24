package androidtv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestMain gives every test here a scratch home, and none of the user's TV settings:
// nothing in this package can read the real config, or reach (or wake) a real TV
// through it. The TVs here are the simulator, on 127.0.0.1.
func TestMain(m *testing.M) {
	sleepPath, _ = exec.LookPath("sleep") // the stand-in adb's, before the PATH goes
	home, err := os.MkdirTemp("", "beam-androidtv-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "ANDROIDTV_HOST": "", "BEAM_NO_DISCOVERY": "1", "BEAM_TEST_KEY_WAIT": "3600", "BEAM_TEST_NO_WOL": "1",
		"PATH": filepath.Join(home, "bin")} /* no adb but a test's own */ {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
