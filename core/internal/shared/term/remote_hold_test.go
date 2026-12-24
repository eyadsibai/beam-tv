package term

import (
	"errors"
	"reflect"
	"testing"
)

func TestRemoteHoldLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(*RemoteHold) error
		want []string
	}{
		{"short native", func(h *RemoteHold) error {
			return errors.Join(h.press("OK", "OK", NativeHold), h.releaseKey("OK"))
		}, []string{"tap OK"}},
		{"true hold", func(h *RemoteHold) error {
			return errors.Join(h.press("OK", "OK", NativeHold), h.repeat("OK"), h.repeat("OK"), h.releaseKey("OK"))
		}, []string{"down OK", "up OK"}},
		{"repeat only", func(h *RemoteHold) error {
			return errors.Join(h.press("RIGHT", "RIGHT", RepeatHold), h.repeat("RIGHT"), h.repeat("RIGHT"), h.releaseKey("RIGHT"))
		}, []string{"tap RIGHT", "tap RIGHT", "tap RIGHT"}},
		{"toggle never repeats", func(h *RemoteHold) error {
			return errors.Join(h.press("MUTE", "MUTE", TapOnly), h.repeat("MUTE"), h.releaseKey("MUTE"))
		}, []string{"tap MUTE"}},
		{"cancel pending", func(h *RemoteHold) error {
			return errors.Join(h.press("OK", "OK", NativeHold), h.Cancel(), h.releaseKey("OK"))
		}, nil},
		{"cancel native", func(h *RemoteHold) error {
			return errors.Join(h.press("HOME", "HOME", NativeHold), h.repeat("HOME"), h.Cancel(), h.Cancel(), h.releaseKey("HOME"))
		}, []string{"down HOME", "up HOME"}},
		{"timeout", func(h *RemoteHold) error {
			return errors.Join(h.press("HOME", "HOME", NativeHold), h.repeat("HOME"), h.Cancel(), h.repeat("HOME"), h.releaseKey("HOME"))
		}, []string{"down HOME", "up HOME"}},
		{"another key", func(h *RemoteHold) error {
			return errors.Join(h.press("OK", "OK", NativeHold), h.repeat("OK"), h.press("LEFT", "LEFT", RepeatHold), h.releaseKey("OK"), h.releaseKey("LEFT"))
		}, []string{"down OK", "up OK", "tap LEFT"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			h := NewRemoteHold(func(key string) error { got = append(got, "tap "+key); return nil }, func(key string) (func() error, error) {
				got = append(got, "down "+key)
				return func() error { got = append(got, "up "+key); return nil }, nil
			})
			t.Cleanup(func() { h.Cancel() })
			if err := tc.act(h); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("events %q, want %q", got, tc.want)
			}
			if h.Deadline() != nil {
				t.Error("hold timer still active after release/cancel")
			}
		})
	}
}

func TestRemoteHoldReleaseFailureDoesNotReplay(t *testing.T) {
	lost := errors.New("disconnected")
	releases, taps := 0, 0
	h := NewRemoteHold(func(string) error { taps++; return nil }, func(string) (func() error, error) {
		return func() error { releases++; return lost }, nil
	})
	if err := h.press("OK", "OK", NativeHold); err != nil {
		t.Fatal(err)
	}
	if err := h.repeat("OK"); err != nil {
		t.Fatal(err)
	}
	if h.Deadline() == nil {
		t.Fatal("native hold must have a bounded deadline")
	}
	if err := h.Cancel(); !errors.Is(err, lost) {
		t.Fatalf("cancel error %v", err)
	}
	if err := h.releaseKey("OK"); err != nil || releases != 1 || taps != 0 {
		t.Fatalf("release error %v, releases=%d taps=%d", err, releases, taps)
	}
}

func TestRemoteHoldStartFailureDoesNotTurnIntoTap(t *testing.T) {
	refused := errors.New("hold refused")
	taps := 0
	h := NewRemoteHold(func(string) error { taps++; return nil }, func(string) (func() error, error) {
		return nil, refused
	})
	if err := h.press("OK", "OK", NativeHold); err != nil {
		t.Fatal(err)
	}
	if err := h.repeat("OK"); !errors.Is(err, refused) {
		t.Fatalf("hold refusal %v", err)
	}
	if err := h.releaseKey("OK"); err != nil || taps != 0 || h.Deadline() != nil {
		t.Fatalf("release after refusal: %v, taps=%d", err, taps)
	}
}
