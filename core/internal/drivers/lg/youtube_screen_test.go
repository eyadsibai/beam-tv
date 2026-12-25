package lg

import (
	"net"
	"reflect"
	"strconv"
	"testing"
	"time"
)

// What youtubeScreen does with a TV that answers otherwise than hoped (dial_test.go has the
// usual ways).
func TestYoutubeScreenWithAnAwkwardTV(t *testing.T) {
	const noScreen = "the TV's YouTube app didn't give a screen id"
	const missing = "can't reach the TV's YouTube app over DIAL (HTTP Error 404: Not Found); is the TV on?"
	const cantReach = "can't reach the TV's YouTube app over DIAL (HTTP Error 503: Service Unavailable); is the TV on?"
	for name, c := range map[string]struct {
		tv     *fakeDIAL
		ago    time.Duration // when this process last launched it, 0 for never
		wait   time.Duration
		screen string
		err    string
		got    []string
	}{
		"app exited just before DELETE": {tv: &fakeDIAL{running: true, goneOn: "DELETE"}, wait: 20 * time.Second,
			screen: "screen3", got: []string{"POST", "DELETE", "POST"}},
		"missing run, relaunched app never gives a screen": {tv: &fakeDIAL{running: true, goneOn: "DELETE", noScreen: true}, wait: 3 * testDialTick,
			err: noScreen, got: []string{"POST", "DELETE", "POST"}},
		"missing GET endpoint":  {tv: &fakeDIAL{goneOn: "GET"}, wait: 20 * time.Second, err: missing, got: []string{}},
		"missing POST endpoint": {tv: &fakeDIAL{goneOn: "POST"}, wait: 20 * time.Second, err: missing, got: []string{"POST"}},
		"launched here long ago, it may be stopped": {tv: &fakeDIAL{running: true}, ago: 2 * dialWait, wait: 20 * time.Second,
			screen: "screen3", got: []string{"POST", "DELETE", "POST"}},
		"one that wasn't running isn't stopped": {tv: &fakeDIAL{noScreen: true}, wait: 3 * testDialTick,
			err: noScreen, got: []string{"POST"}},
		"the screen it had before it stopped isn't one": {tv: &fakeDIAL{running: true, screen: "new", stale: 2}, wait: 20 * time.Second,
			screen: "new", got: []string{"POST"}},
		"stopped, but it runs on: not launched again": {tv: &fakeDIAL{running: true, noScreen: true, stays: true}, wait: 3 * testDialTick,
			err: noScreen, got: []string{"POST", "DELETE"}},
		"it won't launch":                {tv: &fakeDIAL{noPOST: true}, wait: 20 * time.Second, err: cantReach, got: []string{"POST"}},
		"no answer after the launch":     {tv: &fakeDIAL{after: 1}, wait: 20 * time.Second, err: cantReach, got: []string{"POST"}},
		"it won't answer the first look": {tv: &fakeDIAL{errors: 1}, wait: 20 * time.Second, err: cantReach, got: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			fastYoutube(t)
			reattach = 1
			serveDIAL(t, c.tv)
			if c.ago > 0 {
				launched["127.0.0.1"] = time.Now().Add(-c.ago)
			}
			start := time.Now()
			screen, err := youtubeScreen("127.0.0.1", c.wait)
			said := ""
			if err != nil {
				said = err.Error()
			}
			if screen != c.screen || said != c.err {
				t.Errorf("%q, %v", screen, err)
			}
			if got := c.tv.requests(); !reflect.DeepEqual(got, c.got) {
				t.Errorf("DIAL got %q", got)
			}
			if took := time.Since(start); took > c.wait+2*testDialTick {
				t.Errorf("took %v", took)
			}
			if _, ok := launched["127.0.0.1"]; c.tv.noPOST && ok {
				t.Error("a launch that failed counts as one")
			}
		})
	}
}

// Only an app that was just launched is given time to settle.
func TestYoutubeScreenLetsAFreshAppSettle(t *testing.T) {
	for name, tv := range map[string]*fakeDIAL{"launched": {}, "running": {running: true, screen: "abc"}} {
		fastYoutube(t)
		ytSettle = 2 * time.Second
		serveDIAL(t, tv)
		start := time.Now()
		if _, err := youtubeScreen("127.0.0.1", 20*time.Second); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); (took >= ytSettle) != (name == "launched") {
			t.Errorf("%s: took %v", name, took)
		}
	}
}

// A TV that takes the connection and never answers has 5 s for each request, not all the time.
func TestYoutubeScreenGivesARequestFiveSeconds(t *testing.T) {
	fastYoutube(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	old := dialPort
	dialPort, _ = strconv.Atoi(port)
	defer func() { dialPort = old }()
	start := time.Now()
	if _, err := youtubeScreen("127.0.0.1", 20*time.Second); err == nil {
		t.Error("no error")
	}
	if took := time.Since(start); took < 4*time.Second || took > 9*time.Second {
		t.Errorf("took %v", took)
	}
}
