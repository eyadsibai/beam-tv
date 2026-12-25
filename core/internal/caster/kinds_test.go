package caster

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

// How each kind of TV takes a cast, with and without a cast field in its settings; where its
// address comes from; and what's done when it doesn't answer. toaster is a kind that nobody knows.
func TestHowEachKindTakesACast(t *testing.T) {
	const once, wakes = "asked once", "woken, asked twice"
	for _, c := range []struct {
		kind       string
		via, field string // field: with cast = 'yes'
		ignored    bool   // the cast field, with a word about it
		inSettings bool   // its address is only in the settings: `beam tv host` isn't asked
		broadcast  string // why it's left out of a broadcast
		silent     string // over the way in via
	}{
		{kind: "lg", via: "dlna", field: "dlna", ignored: true, silent: "woken, asked until it's there"},
		{kind: "samsung", via: "dlna", field: "dlna", ignored: true, silent: wakes},
		{kind: "androidtv", via: "dlna", field: "chromecast", inSettings: true, silent: wakes},
		{kind: "chromecast", via: "chromecast", field: "chromecast", inSettings: true, silent: once},
		{kind: "dlna", via: "dlna", field: "dlna", ignored: true, silent: wakes},
		{kind: "cec", via: "dlna", field: "dlna", ignored: true, broadcast: "it's controlled over HDMI-CEC, which can't take a video", silent: wakes},
		{kind: "toaster", via: "dlna", field: "dlna", ignored: true, silent: wakes},
	} {
		t.Run(c.kind, func(t *testing.T) {
			h := newHome(t)
			for name, value := range map[string]string{"HOME": h.dir, "XDG_CONFIG_HOME": h.path("config"), "XDG_STATE_HOME": h.path("state"),
				"BEAM_NO_DISCOVERY": "1", "BEAM_TV": "", config.CastAddressVariable: "", config.AddressVariable("androidtv"): ""} {
				t.Setenv(name, value)
			}
			for _, field := range []string{"", "yes"} {
				h.write("config/beam/config.toml", fmt.Sprintf("[tv.living]\nkind = '%s'\nhost = '192.0.2.7'\ncast = '%s'\n", c.kind, field), 0o600)
				var said strings.Builder
				cmd := &command{stderr: &said}
				want := c.via
				if field != "" {
					want = c.field
				}
				if got := cmd.via("living"); got != want {
					t.Errorf("cast = %q: over %s, want %s", field, got, want)
				}
				if got := said.String() != ""; got != (c.ignored && field != "") {
					t.Errorf("cast = %q: said %q", field, said.String())
				}
			}
			over, cancel := context.WithCancel(t.Context())
			cancel() // so beam can't be asked
			if host, err := tvHost(over, "living"); (err == nil && host == "192.0.2.7") != c.inSettings {
				t.Errorf("address %q, %v; in the settings only: want %v", host, err, c.inSettings)
			}
			if variable := config.AddressVariable(c.kind); variable != "" && variable != config.CastAddressVariable {
				t.Setenv(variable, "192.0.2.99") // casting goes by an Android TV's only
				if host, err := tvHost(over, "living"); (err == nil && host == "192.0.2.99") != (c.kind == "androidtv") {
					t.Errorf("address %q, %v, with %s set", host, err, variable)
				}
			}
			if got := groupRefusal(c.kind, "192.0.2.7", false); got != c.broadcast {
				t.Errorf("left out of a broadcast: %q, want %q", got, c.broadcast)
			}
			if none := groupRefusal(c.kind, "", false); none == "" || (none == c.broadcast) != (c.broadcast != "") {
				t.Errorf("with no address: %q", none)
			}
			for model, want := range map[string]int{"Some box": 0, castHDModels[0]: 1080} {
				if c.kind == "androidtv" {
					want = 0
				}
				if got := CastTarget(model, c.kind); got.MaxHeight != want {
					t.Errorf("%s: at most %d lines, want %d", model, got.MaxHeight, want)
				}
			}
			for _, via := range []string{"dlna", "chromecast"} {
				lg := c.kind == "lg" && via == "dlna"
				if m := (&member{via: via, kind: c.kind}); m.lg() != lg {
					t.Errorf("over %s in a broadcast, an LG's own player: %v", via, m.lg())
				}
				want := c.silent
				if c.kind == "chromecast" && via == "dlna" || c.kind == "lg" && via == "chromecast" {
					want = wakes
				}
				if got := whenSilent(t, c.kind, via); got != want {
					t.Errorf("silent over %s: %s, want %s", via, got, want)
				}
			}
		})
	}
}

// whenSilent is what's done for a TV that answers at the third try.
func whenSilent(t *testing.T, kind, via string) string {
	t.Helper()
	k := newTable(t)
	const host = "192.0.2.1"
	asked, woken := 0, false
	open := func() (screen, error) {
		if asked++; asked < 3 {
			return nil, dlna.ErrDiscoveryTimeout
		}
		return k.tvs[host], nil
	}
	k.finder.kind = func(string) string { return kind }
	k.finder.dlna = func(context.Context, string, int) (screen, error) { return open() }
	k.finder.cast = func(context.Context, string) (screen, string, error) { s, err := open(); return s, "", err }
	k.finder.beam = func(_ context.Context, _, _ string, _ time.Duration, args ...string) bool {
		woken = woken || args[0] == "tv"
		return true
	}
	k.finder.settle = 0
	got, err := k.finder.find(t.Context(), tv{name: "living", host: host, via: via}, func(string) {})
	switch {
	case !woken && asked == 1 && err != nil:
		return "asked once"
	case woken && asked == 2 && err != nil:
		return "woken, asked twice"
	case woken && asked == 3 && err == nil && got.lg:
		return "woken, asked until it's there"
	}
	return fmt.Sprintf("woken %v, asked %d times, %v", woken, asked, err)
}
