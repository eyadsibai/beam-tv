//go:build linux || darwin

package caster

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

// An LG may hold Play while its player opens, then answer 500 and play anyway: the cast goes on, with
// one load and one Play. With CAST_DEBUG=1 the caster's log has the answer and how long it took, with
// no address (#770).
func TestTheAnswerToPlayIsLogged(t *testing.T) {
	for _, debug := range []bool{true, false} {
		t.Run(map[bool]string{true: "CAST_DEBUG=1", false: "without it"}[debug], func(t *testing.T) {
			f := bareFixture(t)
			sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true, LoadTransition: lg.Load{Held: 3 * time.Second}})
			must(t, err)
			t.Cleanup(func() { must(t, sim.Close()) })
			if debug {
				f.Home = f.With("CAST_DEBUG=1")
			}
			f.configure(tvConfig{"living", "lg", sim.Host()})
			t.Cleanup(f.end)
			f.ok("play", f.video("a.mp4", nil, nil))
			f.untilFor(10*time.Second, object{"state": "playing", "position": func(v any) bool { return num(v) >= 5 }})
			log := f.daemonLog()
			said := regexp.MustCompile(`(?m) Play: .*$`).FindAllString(log, -1)
			if !debug {
				if len(said) != 0 {
					t.Errorf("logged without CAST_DEBUG: %q", said)
				}
			} else if len(said) != 1 || !regexp.MustCompile(`^ Play: HTTP 500, UPnP error 501 after 3\.\ds$`).MatchString(said[0]) {
				t.Errorf("the log says %q:\n%s", said, log)
			}
			sent := slices.DeleteFunc(sim.State().DLNA.Actions, func(a string) bool { return a != "SetAVTransportURI" && a != "Play" })
			if got := strings.Join(sent, " "); got != "SetAVTransportURI Play" {
				t.Errorf("the TV was sent %s", got)
			}
		})
	}
}
