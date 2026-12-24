package samsung

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// Each way the TV can turn a pairing down has its cause in the error, and words for it; what
// the error says and its kind stay as they were (#758).
func TestWhyPairingFailed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		set   func(tv *fakeTV, d *Driver)
		at    bool // pair with an address, as setup does
		cause device.PairCause
		kind  error
		says  string // what the error starts with
	}{
		{"No", func(tv *fakeTV, _ *Driver) { tv.deny = "ms.channel.unauthorized" }, false, device.PairDenied, device.ErrNotPaired, "pairing failed: "},
		{"nobody answered", func(tv *fakeTV, _ *Driver) { tv.deny = "ms.channel.timeOut" }, false, device.PairUnanswered, device.ErrNotPaired, "pairing failed: "},
		{"its port refuses", func(_ *fakeTV, d *Driver) { d.tlsPort = "1" }, false, device.PairPortShut, device.ErrUnreachable, "pairing failed: "},
		{"in standby", func(tv *fakeTV, _ *Driver) { tv.power = "standby" }, false, device.PairStandby, device.ErrUnreachable, "pairing failed: "},
		{"in standby, and its port refuses", func(tv *fakeTV, d *Driver) { tv.power, d.tlsPort = "standby", "1" }, false, device.PairStandby,
			device.ErrUnreachable, "pairing failed: "},
		{"in standby, by address", func(tv *fakeTV, _ *Driver) { tv.power = "standby" }, true, device.PairStandby, device.ErrUnreachable,
			"127.0.0.1 doesn't look like a Samsung TV that's on"},
		// Anything else says nothing about standby
		{"an odd power state", func(tv *fakeTV, _ *Driver) { tv.power = "rebooting" }, true, device.PairUnknown, device.ErrUnreachable,
			"127.0.0.1 doesn't look like a Samsung TV that's on"},
		{"not a TV's answer", func(tv *fakeTV, _ *Driver) { tv.info = "text" }, true, device.PairUnknown, device.ErrUnreachable,
			"127.0.0.1 doesn't look like a Samsung TV that's on"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fresh(t, living)
			tv := newFakeTV(t)
			d := tv.driver()
			tv.set(func() { tc.set(tv, d) })
			var out bytes.Buffer
			var err error
			if tc.at {
				_, err = d.PairAt(context.Background(), "127.0.0.1", &out)
			} else {
				_, err = d.Pair(context.Background(), &out)
			}
			if got := device.PairCauseOf(err); got != tc.cause {
				t.Errorf("cause %v, want %v (%v)", got, tc.cause, err)
			}
			if !errors.Is(err, tc.kind) || !strings.HasPrefix(err.Error(), tc.says) {
				t.Errorf("%v", err)
			}
			if _, ok := device.PairAdviceFor("samsung", tc.cause); ok != (tc.cause != device.PairUnknown) {
				t.Errorf("words for it: %v", ok)
			}
		})
	}
}

// Doctor asks a saved TV once what it is, and only a clear answer says it's in standby.
func TestInStandby(t *testing.T) {
	for _, tc := range []struct {
		power, info string
		want        bool
	}{{"standby", "", true}, {"on", "", false}, {"", "", false}, {"rebooting", "", false}, {"standby", "text", false}, {"standby", "no_device", false}} {
		t.Run(tc.power+" "+tc.info, func(t *testing.T) {
			fresh(t, living)
			t.Setenv("SAMSUNGTV_HOST", "127.0.0.9") // the TV asked about is the saved one
			tv := newFakeTV(t)
			tv.set(func() { tv.power, tv.info = tc.power, tc.info })
			if got := tv.driver().InStandby(context.Background()); got != tc.want {
				t.Errorf("in standby: %v", got)
			}
			tv.mu.Lock()
			defer tv.mu.Unlock()
			if tv.infos != 1 || tv.opens != 0 || tv.prompts != 0 {
				t.Errorf("asked %d times, %d connections to its remote, %d prompts", tv.infos, tv.opens, tv.prompts)
			}
		})
	}
	if (&Driver{infoPort: "1"}).InStandby(context.Background()) {
		t.Error("no TV: in standby")
	}
}
