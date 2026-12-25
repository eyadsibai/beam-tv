//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// The TV's player comes up some seconds after the TV, and one of them doesn't take its first video.
func TestCastAfterOn(t *testing.T) {
	defer func(was time.Duration) { fakeWakeDelay = was }(fakeWakeDelay)
	fakeWakeDelay = 7 * time.Second
	f := setupFake(t)
	before := f.tv.State()
	f.tv.FailLoads(1, lg.PlayRefused)
	intent := f.intent
	intent.generic, intent.wake, intent.run = true, true, regexp.MustCompile("^starts_after_on$")
	var out, diag bytes.Buffer
	err := runJourneys(context.Background(), intent, f.sources, f.parent, &out, &diag, []journey{{"starts_after_on", castAfterOn(0, time.Second)}})
	if err != nil {
		t.Error(err)
	}
	for _, want := range []string{
		`cast 0 s after the TV was on: ok: preparing .*; preparing Waiting for the TV's player… from \d\.\d s; (preparing .*; )?starting .*; playing from \d+\.\d s; sent twice, after HTTP 500, UPnP error 701`,
		`cast 1 s after the TV was on: ok: preparing .*; starting .*; playing from \d+\.\d s`,
	} {
		if !regexp.MustCompile(`(?m)^e2e: ` + want + `$`).MatchString(diag.String()) {
			t.Errorf("no line %q\n%s", want, diag.String())
		}
	}
	if strings.Contains(out.String()+diag.String(), f.tv.Host()) {
		t.Error("the output gives the TV's address")
	}
	f.verify(t, before)
}

// It isn't among those that RIMOKON_E2E_RUN=timing or =cast runs: it turns the TV off and on.
func TestCastAfterOnIsAskedForByName(t *testing.T) {
	for pattern, want := range map[string]bool{"timing": false, "cast": false, "power": false, "starts_after_on": true} {
		got := false
		for _, j := range selectJourneys(genericJourneys, regexp.MustCompile(pattern)) {
			got = got || j.name == "starts_after_on"
		}
		same(t, got, want)
	}
}
