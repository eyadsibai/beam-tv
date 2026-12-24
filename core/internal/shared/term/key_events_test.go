package term

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestRemoteKeyEventsSplitAndCoalesced(t *testing.T) {
	var r RemoteKeyEvents
	var got []RemoteKeyEvent
	for _, chunk := range []string{"\x1b[1;1", ":1A\x1b[1;1:2A\x1b[", "1;1:3A\x1b[13;1:1u\x1b[13;1:2u\x1b[13;1:3u", "\x1b[O"} {
		got = append(got, r.Feed([]byte(chunk))...)
	}
	want := []RemoteKeyEvent{
		{Key: "\x1b[A", Physical: "\x1b[A", Phase: KeyPress}, {Key: "\x1b[A", Physical: "\x1b[A", Phase: KeyRepeat}, {Key: "\x1b[A", Physical: "\x1b[A", Phase: KeyRelease},
		{Key: "\r", Physical: "\r", Phase: KeyPress}, {Key: "\r", Physical: "\r", Phase: KeyRepeat}, {Key: "\r", Physical: "\r", Phase: KeyRelease},
		{Phase: KeyFocusLost},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events %+v, want %+v", got, want)
	}
}

func TestRemoteKeyEventsOverlongSequenceDoesNotBecomeKeys(t *testing.T) {
	var r RemoteKeyEvents
	if got := r.Feed([]byte("\x1b[" + strings.Repeat("1", maxKeyCSI+1))); len(got) != 0 {
		t.Fatalf("overlong partial sequence produced events %+v", got)
	}
	if got := r.Feed([]byte("111u\x1b[O")); !reflect.DeepEqual(got, []RemoteKeyEvent{{Phase: KeyFocusLost}}) {
		t.Fatalf("discarded sequence or subsequent focus: %+v", got)
	}
}

func TestRemoteKeyEventsTextModifiersAndUnknown(t *testing.T) {
	var r RemoteKeyEvents
	got := r.Feed([]byte("\x1b[104;1:1;104u\x1b[104;1:3u\x1b[97;1;97:769u\x1b[99;5:1u\x1b[1;2:2D\x1b[97;3:1u\x1b[57358u\x1b[?27u\x1b[I"))
	want := []RemoteKeyEvent{
		{Key: "h", Physical: "h", Text: "h", Phase: KeyPress}, {Key: "h", Physical: "h", Phase: KeyRelease}, {Key: "a", Physical: "a", Text: "a\u0301", Phase: KeyPress},
		{Key: "\x03", Physical: "c", Phase: KeyPress}, {Key: "\x1b[1;2D", Physical: "\x1b[D", Phase: KeyRepeat},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events %+v, want %+v", got, want)
	}
}

func TestRemoteKeyEventsModeIsRestored(t *testing.T) {
	var out bytes.Buffer
	restore, err := EnableRemoteKeyEvents(&out)
	if err != nil {
		t.Fatal(err)
	}
	restore()
	restore()
	if got, want := out.String(), "\x1b[>27u\x1b[?1004h\x1b[?1004l\x1b[<u"; got != want {
		t.Fatalf("mode escapes %q, want %q", got, want)
	}
}

// Use the production splitter, including when an escape spans multiple reads.
type RemoteKeyEvents struct{ keyReader }

func (r *RemoteKeyEvents) Feed(b []byte) []RemoteKeyEvent {
	var events []RemoteKeyEvent
	for _, k := range r.read(b) {
		if e, ok := RemoteEvent(k); ok {
			events = append(events, e)
		}
	}
	return events
}
