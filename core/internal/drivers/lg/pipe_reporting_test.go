package lg

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPipeIntRejectsOverflowWithoutTruncating(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want int
	}{
		{strconv.Itoa(math.MaxInt), math.MaxInt},
		{strconv.Itoa(math.MinInt), math.MinInt},
		{"\u2003+١_२३\u2003", 123}, {"-０_９", -9},
		{strings.Repeat("0", 100) + "7", 7},
	} {
		if got, ok := pyInt(tc.arg); !ok || got != tc.want {
			t.Errorf("pyInt(%q) = %d, %t; want %d, true", tc.arg, got, ok, tc.want)
		}
	}
	for _, arg := range []string{
		strconv.FormatUint(uint64(math.MaxInt)+1, 10),
		"-" + strconv.FormatUint(uint64(math.MaxInt)+2, 10),
		strings.Repeat("9", 100), "0000+1", "1__2", "+_2", "2_", "²",
	} {
		if got, ok := pyInt(arg); ok {
			t.Errorf("pyInt(%q) accepted %d", arg, got)
		}
	}
}

func TestPipeRejectsOversizedNativeDeletion(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	// The representable but unsafe count, an overflowing count, signs and
	// decimal digits of different scripts all pass through the real pipe.
	fmt.Fprintln(p.input, "del 1025\ndel 99999999999999999999999999\ndel -1025\ndel +٣_२\ndel -٢\ndel 0\ndel\ndel 1024\ntext after deletes")
	waitUntil(t, "the input following the deletion counts", func() bool { return p.sawSSAP("insertText") })
	var counts []int
	for _, raw := range p.ssapServer.Messages() {
		var req struct {
			URI     string
			Payload struct{ Count int }
		}
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(req.URI, "/deleteCharacters") {
			counts = append(counts, req.Payload.Count)
		}
	}
	if want := []int{32, 0, 1, 1024}; !slices.Equal(counts, want) {
		t.Errorf("IME deletions %v, want %v", counts, want)
	}
	finishPipeInput(t, p)
}

func TestPipeRejectsOversizedGridDeletion(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		accepted    bool
	}{
		{"initial count", "del 1025", false},
		{"overflowing count", "del 99999999999999999999999999", false},
		{"negative count", "del -2", false},
		{"gathered count", "text x\ndel 1025", false},
		{"gathered negative count", "text x\ndel -2", false},
		{"aggregate count", "del 700\ndel 400", false},
		{"aggregate across text", "del 700\ntext x\ndel 400", false},
		{"aggregate after text", "text x\ndel 600\ndel 600", false},
		{"at aggregate ceiling", "del 600\ndel 424", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noPeriodicPointerPing(t, time.Hour)
			pointer, _ := pointerPeer(t)
			p := pipeWithPointer(t, pointer)
			p.ssap.Text(`{"type":"response","id":"fg","payload":{"appId":"cdp-30"}}`)
			select {
			case got := <-p.lines:
				if got != `{"app": "cdp-30", "grid": "Plex"}` {
					t.Fatalf("foreground app line %q", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("pipe didn't report Plex")
			}
			fmt.Fprintln(p.input, tc.input+"\nkey RIGHT")
			waitUntil(t, "the next pointer key or an unintended grid request", func() bool {
				return p.sawSSAP("executeOneShot") || len(pointer.Messages()) != 0
			})
			if p.sawSSAP("executeOneShot") {
				// The fixture intentionally withholds screenshots. Release the
				// request without making a large number of simulated presses.
				p.cancel()
				p.tv.ws.Abort()
				if !tc.accepted {
					t.Fatal("unsafe grid deletion reached the TV")
				}
				return
			}
			if tc.accepted {
				t.Fatal("a deletion batch at the ceiling was dropped")
			}
			if got := pointer.Messages(); !slices.Equal(got, []string{"type:button\nname:RIGHT\n\n"}) {
				t.Fatalf("pointer after dropped grid batch: %q", got)
			}
			finishPipeInput(t, p)
		})
	}
}

func TestPipeYouTubeRateResetsOnNewVideo(t *testing.T) {
	var output bytes.Buffer
	p := &pipeState{out: bufio.NewWriter(&output), lookupTitle: func(string) (string, string) {
		return "new title", "new channel"
	}}
	link := &youtubeLink{}
	p.yt.link, p.yt.id, p.yt.st, p.yt.rate = link, "old-video", "playing", 2
	p.yt.title, p.yt.channel, p.yt.position, p.yt.duration = "old title", "old channel", 50, 500
	p.yt.at, p.yt.reported = time.Now(), true
	p.ytEvent(link, "nowPlaying", obj("videoId", "old-video", "state", "1", "currentTime", "51", "duration", "500"))
	if p.yt.rate != 2 {
		t.Fatalf("same video forgot its learned rate: %v", p.yt.rate)
	}
	// A position report for the next video must start with its own clock,
	// even if the previous video was playing at twice the usual speed.
	p.yt.at = time.Now().Add(-time.Minute)
	p.ytEvent(link, "nowPlaying", obj("videoId", "new-video", "state", "1", "currentTime", "5", "duration", "40"))
	waitUntil(t, "the fake title lookup", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.yt.title == "new title"
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.yt.rate != 1 || !p.yt.reported || p.yt.position != 5 || p.yt.duration != 40 || p.yt.id != "new-video" {
		t.Errorf("new video: id=%q rate=%g reported=%t position=%g duration=%g", p.yt.id, p.yt.rate, p.yt.reported, p.yt.position, p.yt.duration)
	}
	// Move the clock back without sleeping. Its projected position must use
	// the new video's normal rate; allow only the measured elapsed interval.
	p.yt.at = time.Now().Add(-5 * time.Second)
	before := p.yt.position + time.Since(p.yt.at).Seconds()
	got := p.ytPosition()
	after := p.yt.position + time.Since(p.yt.at).Seconds()
	if got < before || got > after {
		t.Errorf("new video projected position %g outside normal-rate range [%g, %g]", got, before, after)
	}
}
