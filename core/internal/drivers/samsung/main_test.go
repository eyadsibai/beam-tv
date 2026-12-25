package samsung

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain gives every test here a scratch home, and none of the user's TV settings:
// nothing in this package can read the real config, or reach (or wake) a real TV
// through it. The fake TVs are on 127.0.0.1.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-samsung-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "SAMSUNGTV_HOST": "", "BEAM_NO_DISCOVERY": "1", "BEAM_TEST_KEY_WAIT": "3600", "BEAM_TEST_NO_WOL": "1"} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
