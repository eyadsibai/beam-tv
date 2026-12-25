package lg

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMain gives every test here a scratch home, and none of the user's TV settings:
// nothing in this package can read the real config, or reach (or wake) a real TV
// through it.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-lg-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "LGTV_HOST": "", "BEAM_NO_DISCOVERY": "1", "BEAM_TEST_KEY_WAIT": "3600"} {
		os.Setenv(k, v)
	}
	pointerFresh = time.Hour // most TVs here answer no ping before a key; TestKeyNeedsAnAnswer asks for one
	// The fake keyboard counts keys and screenshots, not seconds. The two
	// tests that measure elapsed time restore the real spacing.
	gridSecond = 100 * time.Millisecond
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
