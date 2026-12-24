package term

import (
	"reflect"
	"strings"
	"testing"
)

func deliver(t *testing.T, r *RemoteKeyEvents, h *RemoteHold, mode HoldMode, chunk string) []RemoteKeyEvent {
	t.Helper()
	events := r.Feed([]byte(chunk))
	for _, e := range events {
		if err := h.Handle(e, mode); err != nil {
			t.Fatal(err)
		}
	}
	return events
}

func TestHeldKeyFocusLostAfterIncompleteCSI(t *testing.T) {
	for _, broken := range []string{"\x1b[1;", "\x1b[" + strings.Repeat("1", maxKeyCSI+1), "\x1b"} {
		for _, split := range []bool{false, true} {
			var r RemoteKeyEvents
			var got []string
			h := NewRemoteHold(func(k string) error { got = append(got, "tap "+k); return nil }, func(k string) (func() error, error) {
				got = append(got, "down "+k)
				return func() error { got = append(got, "up "+k); return nil }, nil
			})
			deliver(t, &r, h, NativeHold, "\x1b[13;1:1u\x1b[13;1:2u")
			var focus []RemoteKeyEvent
			if split {
				deliver(t, &r, h, NativeHold, broken)
				deliver(t, &r, h, NativeHold, "\x1b")
				focus = deliver(t, &r, h, NativeHold, "[O")
			} else {
				focus = deliver(t, &r, h, NativeHold, broken+"\x1b[O")
			}
			if !reflect.DeepEqual(focus, []RemoteKeyEvent{{Phase: KeyFocusLost}}) {
				t.Errorf("focus-out was lost or turned into a key: %+v", focus)
			}
			if h.Deadline() != nil || !reflect.DeepEqual(got, []string{"down \r", "up \r"}) {
				t.Errorf("focus loss waited for a key-up that might never come: %q", got)
			}
			deliver(t, &r, h, NativeHold, "\x1b[13;1:3u")
			if !reflect.DeepEqual(got, []string{"down \r", "up \r"}) || h.Deadline() != nil {
				t.Errorf("broken CSI length %d split=%t: %q; active=%t", len(broken), split, got, h.Deadline() != nil)
			}
			h.Cancel()
		}
	}
}

func TestModifiedKeyReleaseIdentity(t *testing.T) {
	for _, tc := range []struct{ press, repeat, release, key string }{
		{"\x1b[1;2:1A", "\x1b[1;2:2A", "\x1b[1;1:3A", "\x1b[1;2A"},
		{"\x1b[97;2:1;65u", "\x1b[97;1:2u", "\x1b[97;1:3u", "A"},
		{"\x1b[61;2:1;43u", "\x1b[61;2:2;43u", "\x1b[61;1:3u", "+"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			var r RemoteKeyEvents
			var got []string
			h := NewRemoteHold(func(k string) error { got = append(got, "tap "+k); return nil }, func(k string) (func() error, error) {
				got = append(got, "down "+k)
				return func() error { got = append(got, "up "+k); return nil }, nil
			})
			defer h.Cancel()
			deliver(t, &r, h, NativeHold, tc.press+tc.repeat+tc.release)
			if !reflect.DeepEqual(got, []string{"down " + tc.key, "up " + tc.key}) || h.Deadline() != nil {
				t.Errorf("modified physical key %q: %q; active=%t", tc.key, got, h.Deadline() != nil)
			}
			got = nil
			deliver(t, &r, h, NativeHold, tc.press+tc.release)
			if !reflect.DeepEqual(got, []string{"tap " + tc.key}) {
				t.Errorf("short modified key %q: %q", tc.key, got)
			}
		})
	}
}
