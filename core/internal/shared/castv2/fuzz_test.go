package castv2

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

// FuzzFrame tests a constructed message's round trip. This target also feeds
// bytes exactly as received, including arbitrary length prefixes and wire types.
func FuzzRawCastFrame(f *testing.F) {
	for _, m := range []Message{
		{Source: Platform, Dest: Sender, Namespace: NSHeartbeat, Payload: `{"type":"PING"}`},
		{Source: Platform, Dest: Sender, Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS","status":[]}`},
		{Source: Platform, Dest: Sender, Namespace: "fixture", PayloadType: Binary, Binary: []byte{0, 0xff}},
	} {
		frame, err := m.Frame()
		if err != nil {
			f.Fatal(err)
		}
		f.Add(frame)
		f.Add(frame[:len(frame)-1])
		f.Add(frame[4:])
		f.Add(append(bytes.Clone(frame), 0, 0, 0, 1, 0xff))
	}
	f.Add([]byte{})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff})
	f.Add(binary.BigEndian.AppendUint32(nil, MaxFrame+1))
	f.Add([]byte{0, 0, 0, 3, 0x12, 0xff, 0xff})
	f.Add([]byte{0, 0, 0, 1, 0x07})
	f.Add([]byte("(07")) // retained from a fuzz run
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > MaxFrame+4 {
			return
		}
		Decode(raw)
		r := bytes.NewReader(raw)
		_, err := ReadFrame(r)
		if len(raw) >= 4 && binary.BigEndian.Uint32(raw[:4]) > MaxFrame && !errors.Is(err, errFrame) {
			t.Fatal("oversized frame header was not refused")
		}
		if err == nil {
			if len(raw) < 4 || uint64(len(raw)-r.Len()) != uint64(binary.BigEndian.Uint32(raw[:4]))+4 {
				t.Fatal("frame reader consumed bytes outside the declared frame")
			}
		}
	})
}

func FuzzCastReply(f *testing.F) {
	f.Add(`{"type":"RECEIVER_STATUS","requestId":1,"status":{"volume":{"level":0.5,"muted":false},"applications":[{"appId":"CC1AD845","transportId":"fixture","namespaces":[{"name":"urn:x-cast:com.google.cast.media"}]}]}}`)
	f.Add(`{"type":"MEDIA_STATUS","requestId":2,"status":[{"mediaSessionId":1,"playerState":"PLAYING","currentTime":0.5,"media":{"duration":60,"contentId":"http://192.0.2.10/media","contentType":"video/mp4"}}]}`)
	f.Add(`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":null,"extendedStatus":{"media":{"duration":1e9999}},"currentTime":-1,"playbackRate":1e9999}]}`)
	f.Add(`{"type":"RECEIVER_STATUS","status":{"applications":[null],"volume":{"level":[]}}}`)
	f.Add(`{"status":[null,1,[]],"requestId":"abc"}`)
	f.Add("\xff\x00")
	f.Add(`{"status":` + strings.Repeat("[", 10001) + strings.Repeat("]", 10001) + `}`)
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > MaxFrame {
			return
		}
		p := parsePayload(text)
		if p == nil {
			return
		}
		if !json.Valid([]byte(text)) {
			t.Fatal("accepted invalid JSON payload")
		}
		requestID(p)
		receiver := parseReceiverStatus(p)
		media := MediaStatus{HasSession: true, SessionID: 1}
		media.update(p)
		for _, n := range []float64{receiver.Level, media.Duration.Value, media.CurrentTime.Value, media.PlaybackRate} {
			if math.IsNaN(n) || math.IsInf(n, 0) {
				t.Fatal("non-finite status number accepted")
			}
		}
	})
}
