package caster

import (
	"context"
	"io"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

// heldRelay is a server relaying one link's media to an ffmpeg that has made a little of the
// conversion and then waits to be stopped, as one does for a link that's slow to come.
func heldRelay(t *testing.T) (s *Server, at []string, door string) {
	t.Helper()
	onWeb(t, map[string]func(*http.Request) *http.Response{"https://m.example/v.mp4": answer(200, "video")})
	bin := t.TempDir()
	script(t, bin, "ffmpeg", "printf made\nexec sleep 30")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	s = &Server{}
	t.Cleanup(s.ForgetRelays)
	at, err := s.Relay([]Media{{URL: "https://m.example/v.mp4"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, at, "127.0.0.1:" + strconv.Itoa(s.port())
}

// relayed is what the relay gives at its address, "" when it isn't there.
func relayed(t *testing.T, address string) string {
	t.Helper()
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := c.Get(address)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return strconv.Itoa(resp.StatusCode) + " " + string(b)
}

// untilShut waits for the door to close.
func untilShut(t *testing.T, door string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); listens(door); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the relay's door is still open after its ffmpeg ended")
		}
	}
}

// A queue that stops asks ffmpeg to end and forgets its relays: they stay until that ffmpeg has
// ended, for it reads them until then (#625).
func TestARelayStaysUntilItsFFmpegHasEnded(t *testing.T) {
	s, at, door := heldRelay(t)
	v := &Sent{Convert: &Conversion{Inputs: at, Video: []string{"-c:v", "copy"}, Audio: []string{"-c:a", "copy"}}}
	s.Send(v)
	defer v.Back()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+door+v.StreamPath(0, 1), nil)
	resp, err := (&http.Transport{Proxy: nil}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	made := make([]byte, 4)
	if _, err := io.ReadFull(resp.Body, made); err != nil || string(made) != "made" {
		t.Fatalf("ffmpeg's start: %q, %v", made, err)
	}
	s.ForgetRelays()
	if got := relayed(t, at[0]); got != "200 video" {
		t.Errorf("forgotten while its ffmpeg runs: %q, want the media", got)
	}
	v.Back()
	io.Copy(io.Discard, resp.Body)
	untilShut(t, door)
	if got := relayed(t, at[0]); got != "" {
		t.Errorf("once its ffmpeg has ended: %q", got)
	}
}

// The same for a broadcast's one ffmpeg, which every TV shares.
func TestARelayStaysUntilTheSharedFFmpegHasEnded(t *testing.T) {
	s, at, door := heldRelay(t)
	sh := share(&Conversion{Inputs: at, Video: []string{"-c:v", "copy"}, Audio: []string{"-c:a", "copy"}}, s, 0,
		[][]string{{"192.0.2.1"}}, func(string, string) {})
	t.Cleanup(sh.kill)
	done := taking(sh, "192.0.2.1")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		sh.mu.Lock()
		started := len(sh.buf) > 0
		sh.mu.Unlock()
		if started {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the shared ffmpeg made nothing")
		}
	}
	s.ForgetRelays()
	if got := relayed(t, at[0]); got != "200 video" {
		t.Errorf("forgotten while the shared ffmpeg runs: %q, want the media", got)
	}
	sh.kill()
	<-done
	untilShut(t, door)
	if got := relayed(t, at[0]); got != "" {
		t.Errorf("once the shared ffmpeg has ended: %q", got)
	}
}
