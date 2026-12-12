package sonos

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestMain gives every test here a scratch home and none of the user's settings, and lets
// the driver dial loopback only: a test that tries to reach anything else fails, rather
// than reaching a real speaker.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "beam-sonos-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "BEAM_SPEAKER": "", "BEAM_SONOS": "", "BEAM_SONOS_PORT": "", "LGTV_HOST": "",
		"BEAM_NO_DISCOVERY": "1"} {
		os.Setenv(k, v)
	}
	real := dial
	dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			panic("a test dialled " + addr + ", which isn't loopback")
		}
		return real(ctx, network, addr)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
