package caster

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestScreenPatternMedia(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		if os.Getenv("RIMOKON_CONTRACT_STRICT") == "1" {
			t.Fatal(err)
		}
		t.Skip("real pattern test needs FFmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Decode the real source filters of each colour, before compression. TV
	// H.264 uses studio range, so allow rounding in the YUV->RGB conversion.
	want := [][3]int{{255, 255, 255}, {128, 128, 128}, {64, 64, 64}, {13, 13, 13},
		{255, 0, 0}, {0, 255, 0}, {0, 0, 255}, {0, 0, 0}}
	for i, rgb := range want {
		p := screenPatterns[i]
		cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-filter_threads", "1", "-f", "lavfi", "-i", p.source+":s=32x32:r=12",
			"-vf", "scale=1:1", "-frames:v", "1", "-pix_fmt", "rgb24", "-threads", "1", "-f", "rawvideo", "pipe:1")
		data, err := cmd.Output()
		if err != nil || len(data) != 3 {
			t.Fatalf("%s: decode colour: %v, %v", p.title, err, data)
		}
		for channel, target := range rgb {
			if got := int(data[channel]); got < target-4 || got > target+4 {
				t.Errorf("%s: RGB %v, want %v", p.title, data, rgb)
				break
			}
		}
	}
	// Exercise the actual H.264 encoding and moving gradient, not just its
	// filter's option string. Sample two points in time in the generated MP4.
	dir := t.TempDir()
	white, err := makeScreenPattern(ctx, dir, screenPatterns[0])
	if err != nil {
		t.Fatal(err)
	}
	frame := func(path, at string) []byte {
		t.Helper()
		data, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-ss", at, "-i", path,
			"-frames:v", "1", "-vf", "scale=8:8", "-pix_fmt", "rgb24", "-threads", "1", "-f", "rawvideo", "pipe:1").Output()
		if err != nil || len(data) != 8*8*3 {
			t.Fatalf("decode generated MP4: %v, %d bytes", err, len(data))
		}
		return data
	}
	if a, b := frame(white, "0"), frame(white, "10"); !bytes.Equal(a, b) {
		t.Fatal("white pattern changes with time")
	}
	for _, channel := range frame(white, "0") {
		if channel < 251 {
			t.Fatalf("white pattern has a dark sample: %d", channel)
		}
	}
	moving, err := makeScreenPattern(ctx, dir, screenPatterns[len(screenPatterns)-1])
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(frame(moving, "0"), frame(moving, "10")) {
		t.Fatal("moving pattern's frames did not move")
	}
}

func TestScreenCheckFinishedStillChecksForeground(t *testing.T) {
	receiver := screenCheckReceiver{owns: func(context.Context) (bool, error) { return false, errScreenFinished }}
	foreground := ScreenForeground{Current: func(context.Context) (string, error) { return "another-app", nil }, Restore: func(context.Context) error { return nil }}
	own, restore, err := confirmScreen(t.Context(), receiver, foreground, patternApps{ids: []string{"pattern-app"}})
	if own || restore || err != nil {
		t.Fatalf("finished media hid the changed foreground: own=%v restore=%v err=%v", own, restore, err)
	}
	foreground.Current = func(context.Context) (string, error) { return "pattern-app", nil }
	own, restore, err = confirmScreen(t.Context(), receiver, foreground, patternApps{ids: []string{"pattern-app"}})
	if own || restore || !errors.Is(err, errScreenFinished) {
		t.Fatalf("finished media should still need no stop: own=%v restore=%v err=%v", own, restore, err)
	}
}
