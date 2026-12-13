// Package speakertest is the speaker drivers' test scaffolding.
package speakertest

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
)

// Main runs a driver's tests with a scratch home and none of the user's settings, its dial
// held to loopback: a test that tries to reach anything else fails, rather than reaching a
// real speaker. It returns the exit code.
func Main(m *testing.M, dial *speakerutil.Dial) int {
	home, err := os.MkdirTemp("", "beam-speaker-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(home)
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_DATA_HOME": filepath.Join(home, "share"),
		"XDG_CACHE_HOME": filepath.Join(home, "cache"), "XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"BEAM_TV": "", "BEAM_SPEAKER": "", "BEAM_SONOS": "", "BEAM_SONOS_PORT": "", "LGTV_HOST": "",
		"BEAM_NO_DISCOVERY": "1"} {
		os.Setenv(k, v)
	}
	real := *dial
	*dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			panic("a test dialled " + addr + ", which isn't loopback")
		}
		return real(ctx, network, addr)
	}
	return m.Run()
}
