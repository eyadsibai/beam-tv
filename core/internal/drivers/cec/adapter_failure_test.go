package cec

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// The auto-selection failure should only claim detection or failed detection
// for cec-client's own diagnostics, never from unrelated output. The port
// and raw output are never copied into the auto-selection diagnostic.
func TestAutoOpenFailureEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"no adapter", []string{"autodetect FAILED"}, "no HDMI-CEC adapter found"},
		{"held no adapter", []string{"no serial port given. trying autodetect: FAILED"}, "no HDMI-CEC adapter found"},
		{"no adapter error prefix", []string{"ERROR:   autodetect FAILED"}, "no HDMI-CEC adapter found"},
		{"held no adapter error prefix", []string{"ERROR:   no serial port given. trying autodetect: FAILED"}, "no HDMI-CEC adapter found"},
		{"unrelated autodetect prefix", []string{"unrelated text: autodetect FAILED"}, "couldn't open an HDMI-CEC adapter"},
		{"unrelated autodetect suffix", []string{"autodetect FAILED was an earlier message"}, "couldn't open an HDMI-CEC adapter"},
		{"unrelated held autodetect prefix", []string{"ERROR: previous operation: no serial port given. trying autodetect: FAILED"}, "couldn't open an HDMI-CEC adapter"},
		{"unrelated held autodetect suffix", []string{"no serial port given. trying autodetect: FAILED (from another process)"}, "couldn't open an HDMI-CEC adapter"},
		{"busy detected USB", []string{"ERROR: could not open a connection (try 1)", "unable to open the device on port /dev/ttyACM0"}, "couldn't open the detected HDMI-CEC adapter"},
		{"permission denied detected Linux", []string{"ERROR: permission denied", "unable to open the device on port /dev/cec0"}, "couldn't open the detected HDMI-CEC adapter"},
		{"detected named port", []string{"unable to open the device on port RPI"}, "couldn't open the detected HDMI-CEC adapter"},
		{"detected error prefix", []string{"ERROR:   unable to open the device on port /dev/cec0"}, "couldn't open the detected HDMI-CEC adapter"},
		{"unrelated log text", []string{"unrelated text: unable to open the device on port RPI"}, "couldn't open an HDMI-CEC adapter"},
		{"auto placeholder", []string{"ERROR: unable to open the device on port auto"}, "couldn't open an HDMI-CEC adapter"},
		{"invalid port", []string{"unable to open the device on port /dev/cec0; forged text"}, "couldn't open an HDMI-CEC adapter"},
		{"library unavailable", []string{"Cannot load libcec"}, "couldn't open an HDMI-CEC adapter"},
		{"reconnect failed", []string{"Failed to reconnect"}, "couldn't open an HDMI-CEC adapter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := driver("auto").openFailure(tc.lines)
			if err == nil || !errors.Is(err, device.ErrUnreachable) ||
				!strings.HasPrefix(err.Error(), tc.want+". Is it plugged in") {
				t.Fatalf("auto open failure = %v, want %s", err, tc.want)
			}
			for _, raw := range []string{"/dev/ttyACM0", "/dev/cec0;", "forged text", "permission denied"} {
				if strings.Contains(err.Error(), raw) {
					t.Fatalf("diagnostic included raw output %q", raw)
				}
			}
		})
	}
	if err := driver("auto").openFailure([]string{"opening a connection to the CEC adapter...", "waiting for input"}); err != nil {
		t.Fatalf("successful open treated as failure: %v", err)
	}
	err := driver("/dev/cec1").openFailure([]string{"unable to open the device on port /dev/cec0"})
	if err == nil || !strings.HasPrefix(err.Error(), "couldn't open the adapter /dev/cec1.") {
		t.Fatalf("named adapter diagnostic = %v", err)
	}
}

// cec-client can say it couldn't open the adapter on stderr alone (#505). Both ways of
// running it read that: one command with -s, and the held session behind keys.
func TestOpenFailureOnStderr(t *testing.T) {
	ctx := context.Background()
	newFakeLog(t, "FAKE_OPEN=stderr")
	const want = "couldn't open the detected HDMI-CEC adapter. Is it plugged in"
	if _, err := driver("auto").Wake(ctx); !errors.Is(err, device.ErrUnreachable) || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("one command: %v", err)
	}
	if _, err := openSession(t, driver("auto")).Status(ctx); !errors.Is(err, device.ErrUnreachable) || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("held session: %v", err)
	}
}
