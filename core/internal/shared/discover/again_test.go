package discover

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// lookFor asks the device at 127.77.0.3 as the multicast group, and one beside it that must hear nothing.
func lookFor(t *testing.T, ctx context.Context, reply string, is func(context.Context, string) bool) string {
	t.Helper()
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	n := loopbackNet(t)
	port := device(t, "127.77.0.3", 0, func(int, []byte) []string { return []string{reply, reply} })
	device(t, "127.77.0.6", port, func(int, []byte) []string { t.Error("asked address by address"); return nil })
	s := quick(port, "ask")
	s.group = netip.AddrPortFrom(netip.MustParseAddr("127.77.0.3"), uint16(port))
	return lookAgain(ctx, []Network{n}, s, func(answer []byte) bool { return string(answer) != "noise" }, is)
}

func TestLookAgain(t *testing.T) {
	start := time.Now()
	if got := lookFor(t, context.Background(), "me",
		func(_ context.Context, host string) bool { return host == "127.77.0.3" }); got != "127.77.0.3" {
		t.Errorf("found %q", got)
	}
	if d := time.Since(start); d >= againFor {
		t.Errorf("it went on for %v after the TV was found", d)
	}
}

// Something that isn't the one is asked once, however often it answers.
func TestLookAgainForAnother(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	ctx, stop := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer stop()
	is := func(context.Context, string) bool { mu.Lock(); defer mu.Unlock(); asked++; return false }
	if got := lookFor(t, ctx, "other", is); got != "" || asked != 1 {
		t.Errorf("found %q, asked %d times", got, asked)
	}
}

// One that answers the search and then doesn't say who it is doesn't hold the command up.
func TestLookAgainEnds(t *testing.T) {
	start := time.Now()
	hangs := func(ctx context.Context, _ string) bool { <-ctx.Done(); return false }
	if got := lookFor(t, context.Background(), "me", hangs); got != "" {
		t.Errorf("found %q", got)
	}
	if d := time.Since(start); d > againFor+3*time.Second {
		t.Errorf("it took %v", d)
	}
}

func TestSamsungAgainWhenOff(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if got := SamsungAgain(context.Background(), func(context.Context, string) bool { t.Error("asked"); return true }); got != "" {
		t.Errorf("found %q", got)
	}
}

// What isn't an answer to the question isn't asked.
func TestLookAgainLeavesNoiseAlone(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer stop()
	is := func(context.Context, string) bool { t.Error("asked"); return true }
	if got := lookFor(t, ctx, "noise", is); got != "" {
		t.Errorf("found %q", got)
	}
}

func TestAgainWhenOff(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	is := func(context.Context, string) bool { t.Error("asked"); return true }
	for name, got := range map[string]string{"androidtv": AndroidTVAgain(context.Background(), is), "cast": CastAgain(context.Background(), is),
		"speaker": SpeakerAgain(context.Background(), "ssdp:all", is)} {
		if got != "" {
			t.Errorf("%s: found %q", name, got)
		}
	}
}

// However many answer, only so many are asked whether they're the one.
func TestLookAgainAsksSoMany(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	var mu sync.Mutex
	asked := 0
	all := make([]string, 0, maxAgain+8)
	for i := range maxAgain + 8 {
		all = append(all, fmt.Sprintf("192.0.2.%d", i+1))
	}
	got := askThem(context.Background(), func(_ context.Context, answered func(netip.Addr, []byte)) {
		for _, a := range all {
			answered(netip.MustParseAddr(a), nil)
		}
	}, nil, func(context.Context, string) bool { mu.Lock(); defer mu.Unlock(); asked++; return false })
	if got != "" || asked != maxAgain {
		t.Errorf("found %q, asked %d", got, asked)
	}
}
