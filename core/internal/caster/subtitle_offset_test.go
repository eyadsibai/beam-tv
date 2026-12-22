package caster

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSubtitleOffsetIsCumulativeAndItemLocal(t *testing.T) {
	var first subtitleOffset
	for _, row := range []struct {
		word string
		want subtitleOffset
	}{
		{"+0.5", 500},
		{"-1.25", -750},
		{"+.25", -500},
		{"reset", 0},
		{"+1.234", 1234},
		{"+0.0005", 1235},
		{"-0.0005", 1234},
	} {
		next, err := first.adjusted(row.word)
		if err != nil || next != row.want {
			t.Fatalf("adjust %s: got %v, want %v, error %v", row.word, next, row.want, err)
		}
		first = next
	}
	// A new queue item starts at the zero value. Copying one item's state to
	// a seek or conversion preserves it without modifying either item.
	var second subtitleOffset
	if second.seconds() != 0 || first.seconds() != 1.234 {
		t.Fatal("new item inherited an offset or changed an existing item")
	}
}

func TestSubtitleOffsetRejectsInvalidOrOverflowingAdjustment(t *testing.T) {
	first := subtitleOffset(500)
	for _, word := range []string{"", "0.5", "--0.5", "+NaN", "+Inf", "+1m2", "+1e9", "+1000000000000000", "+0.5 seconds"} {
		next, err := first.adjusted(word)
		if err == nil || next != first {
			t.Errorf("invalid adjustment %q changed the saved offset", word)
		}
	}
	for _, word := range []string{"+9223372036.854775807", "-9223372036.854775808"} {
		if next, err := subtitleOffset(0).adjusted(word); err == nil || next != 0 {
			t.Fatal("rounding beyond the representable millisecond range was accepted")
		}
	}
	nearLimit := subtitleOffset(math.MaxInt64 / int64(time.Millisecond))
	if next, err := nearLimit.adjusted("+1"); err == nil || next != nearLimit {
		t.Fatal("cumulative offset overflow was accepted")
	}
	if next, err := (-nearLimit).adjusted("-1"); err == nil || next != -nearLimit {
		t.Fatal("negative cumulative offset overflow was accepted")
	}
}

func renderOffset(t *testing.T, offset subtitleOffset, data []byte, from float64) []byte {
	t.Helper()
	got, err := offset.render(data, from)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const offsetSRT = "1\n00:00:00,100 --> 00:00:00,400\nold\n\n2\n00:00:00,250 --> 00:00:01,000\ncross\n\n3\n00:00:02,000 --> 00:00:04,000\nlater\n"

func TestSubtitleOffsetRendersFromOriginalAcrossLoads(t *testing.T) {
	data := []byte(offsetSRT)
	first, err := subtitleOffset(0).adjusted("+0.5")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		from float64
		want string
	}{
		{0, "1\n00:00:00,600 --> 00:00:00,900\nold\n\n2\n00:00:00,750 --> 00:00:01,500\ncross\n\n3\n00:00:02,500 --> 00:00:04,500\nlater\n"},
		{0.5, offsetSRT},
		{1.25, "2\n00:00:00,000 --> 00:00:00,250\ncross\n\n3\n00:00:01,250 --> 00:00:03,250\nlater\n"},
		{2, "3\n00:00:00,500 --> 00:00:02,500\nlater\n"},
		{0, "1\n00:00:00,600 --> 00:00:00,900\nold\n\n2\n00:00:00,750 --> 00:00:01,500\ncross\n\n3\n00:00:02,500 --> 00:00:04,500\nlater\n"},
	} {
		if got := renderOffset(t, first, data, row.from); string(got) != row.want {
			t.Errorf("at %.2fs: got %q; want %q", row.from, got, row.want)
		}
		if !bytes.Equal(data, []byte(offsetSRT)) {
			t.Fatal("the original subtitles were modified")
		}
	}
	earlier, err := subtitleOffset(0).adjusted("-0.5")
	if err != nil {
		t.Fatal(err)
	}
	const earlierSRT = "2\n00:00:00,000 --> 00:00:00,500\ncross\n\n3\n00:00:01,500 --> 00:00:03,500\nlater\n"
	if got := renderOffset(t, earlier, data, 0); string(got) != earlierSRT {
		t.Errorf("earlier: got %q; want %q", got, earlierSRT)
	}
	if reset, err := earlier.adjusted("reset"); err != nil || !bytes.Equal(renderOffset(t, reset, data, 0), data) {
		t.Fatal("reset did not recover original timing")
	}
}

func TestSubtitleOffsetVTTKeepsMetadataAndCueSettings(t *testing.T) {
	const original = "WEBVTT\n\nNOTE sample times\n00:01.000 --> 00:02.000\n\nSTYLE\n::cue { color: red }\n\ncue1\n00:00.250 --> 00:02.000 line:90% align:start\nText\n"
	const want = "WEBVTT\n\nNOTE sample times\n00:01.000 --> 00:02.000\n\nSTYLE\n::cue { color: red }\n\ncue1\n00:00:00.000 --> 00:00:01.500 line:90% align:start\nText\n"
	earlier, err := subtitleOffset(0).adjusted("-0.5")
	if err != nil {
		t.Fatal(err)
	}
	if got := renderOffset(t, earlier, []byte(original), 0); string(got) != want {
		t.Errorf("got %q; want %q", got, want)
	}
}

func TestSubtitleOffsetRejectsInvalidConversionStartAndCopiesOriginal(t *testing.T) {
	data := []byte(offsetSRT)
	offset := subtitleOffset(500)
	for _, from := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, math.MaxFloat64} {
		if got, err := offset.render(data, from); err == nil || got != nil {
			t.Fatal("invalid conversion start was accepted")
		}
	}
	// Equal positive subtitle/stream offsets cancel. The result still has
	// its own storage, so a caller cannot overwrite the original slice.
	same := renderOffset(t, offset, data, 0.5)
	same[0] = 'X'
	if string(data) != offsetSRT {
		t.Fatal("unshifted rendering aliased the original")
	}
}

// A test-only explicit load can publish immutable derived captions through
// the existing private media server. Distinct loads have distinct tokens;
// revoking an old one cannot change the new bytes or the original file.
// The production queue/server connection awaits the integration owner.
func TestSubtitleOffsetExplicitLoadsHavePrivateIndependentCaptions(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "original.srt")
	if err := os.WriteFile(source, []byte(offsetSRT), 0o600); err != nil {
		t.Fatal(err)
	}
	offset, err := subtitleOffset(0).adjusted("+0.5")
	if err != nil {
		t.Fatal(err)
	}
	derive := func(name string, from float64) *Sent {
		data, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, renderOffset(t, offset, data, from), 0o600); err != nil {
			t.Fatal(err)
		}
		return &Sent{Subs: path, Cast: true}
	}
	first := derive("load-1.srt", 0)
	server, get, _ := serving(t, first)
	oldPath := first.SubsPath("srt", 0)
	const oldText = "1\n00:00:00,600 --> 00:00:00,900\nold\n\n2\n00:00:00,750 --> 00:00:01,500\ncross\n\n3\n00:00:02,500 --> 00:00:04,500\nlater\n"
	if response, body := get("GET", oldPath); response.StatusCode != 200 || body != oldText {
		t.Fatal("first explicit load's captions are wrong")
	}
	second := derive("load-2.srt", 2)
	server.Send(second)
	defer second.Back()
	newPath := second.SubsPath("srt", 0)
	const newText = "3\n00:00:00,500 --> 00:00:02,500\nlater\n"
	if oldPath == newPath {
		t.Fatal("new load reused the old caption address")
	}
	if response, body := get("GET", newPath); response.StatusCode != 200 || body != newText {
		t.Fatal("new explicit load's captions compounded the shift")
	}
	if response, body := get("GET", oldPath); response.StatusCode != 200 || body != oldText {
		t.Fatal("new load modified the previous caption stream")
	}
	first.Back()
	if response, _ := get("GET", oldPath); response.StatusCode != 404 {
		t.Fatal("previous private caption token was not revoked")
	}
	if response, body := get("GET", second.SubsPath("vtt", 0)); response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/vtt" || body != string(ToVTT([]byte(newText))) {
		t.Fatal("selected VTT captions were not fetched")
	}
	data, err := os.ReadFile(source)
	if err != nil || string(data) != offsetSRT {
		t.Fatal("original subtitle file was modified")
	}
}

func TestSubtitleOffsetPreservesNonCueAndUnrepresentableTiming(t *testing.T) {
	const original = "WEBVTT\n\nWEBVTT-cue\n00:01.000 --> 00:02.000\nValid identifier\n\n" +
		"999999999999999999999:00:00.000 --> 999999999999999999999:00:01.000\nInvalid timeline\n"
	const want = "WEBVTT\n\nWEBVTT-cue\n00:00:01.500 --> 00:00:02.500\nValid identifier\n\n" +
		"999999999999999999999:00:00.000 --> 999999999999999999999:00:01.000\nInvalid timeline\n"
	offset := subtitleOffset(500)
	if got := renderOffset(t, offset, []byte(original), 0); string(got) != want {
		t.Errorf("got %q; want %q", got, want)
	}
}

func TestSubtitleOffsetKeywordCueIdentifiers(t *testing.T) {
	for _, id := range []string{"STYLE", "REGION", "WEBVTT", "WEBVTT chapter"} {
		t.Run(id, func(t *testing.T) {
			original := []byte("WEBVTT\n\n" + id + "\n00:01.000 --> 00:02.000\nText\n")
			want := "WEBVTT\n\n" + id + "\n00:00:00.500 --> 00:00:01.500\nText\n"
			if got := string(ShiftSubs(original, 0.5)); got != want {
				t.Errorf("shift: %q, want %q", got, want)
			}
			if got := string(renderOffset(t, subtitleOffset(-500), original, 0)); got != want {
				t.Errorf("offset: %q, want %q", got, want)
			}
		})
	}
}

func TestSubtitleOffsetVTTInlineTimestamps(t *testing.T) {
	const original = "WEBVTT\n\n00:01.000 --> 00:03.000\nStart <00:01.500>one <00:02.500>two\n"
	const later = "WEBVTT\n\n00:00:02.000 --> 00:00:04.000\nStart <00:00:02.500>one <00:00:03.500>two\n"
	const clipped = "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nStart one <00:00:00.500>two\n"
	if got := string(renderOffset(t, subtitleOffset(1000), []byte(original), 0)); got != later {
		t.Errorf("later: %q", got)
	}
	if got := string(renderOffset(t, subtitleOffset(-2000), []byte(original), 0)); got != clipped {
		t.Errorf("clipped: %q", got)
	}
	if got := string(ShiftSubs([]byte(original), 2)); got != clipped {
		t.Errorf("converted: %q", got)
	}
}
