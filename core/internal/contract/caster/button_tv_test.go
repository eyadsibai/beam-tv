//go:build linux || darwin

package caster

import (
	"strings"
	"testing"
)

// A button for what's cast is for the TV that has it, whichever is the default: the phone page and the
// media keys run a bare `cast next`, and beam passes its default TV on. What starts something from rest
// is for the TV the command means.
func TestACastsButtonsLeaveItOnItsTV(t *testing.T) {
	f := newFixture(t, "bedroom", "living") // bedroom is the default
	bedroom, living := f.tvs["bedroom"], f.tvs["living"]
	f.Beam("-t", "living", "cast", f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil), f.video("c.mp4", nil, nil)).Did("", "")
	f.until(object{"state": "playing", "tv": "living"})
	for _, c := range []struct {
		line string
		want object
		env  []string
	}{
		{"cast next", object{"state": "playing", "index": 1}, nil},
		{"cast toggle", object{"state": "paused", "index": 1}, nil},
		{"cast next", object{"state": "playing", "index": 2}, nil}, // from a pause
		{"cast prev", object{"state": "playing", "index": 1}, nil},
		{"cast pause", object{"state": "paused", "index": 1}, nil},
		{"cast resume", object{"state": "playing", "index": 1}, nil},
		{"cast jump 3", object{"state": "playing", "index": 2}, nil},
		{"cast restart", object{"state": "playing", "index": 2}, nil},
		{"rimokon cast prev", object{"state": "playing", "index": 1}, nil},
		{"rimokon cast toggle", object{"state": "paused", "index": 1}, nil},
		{"rimokon cast resume", object{"state": "playing", "index": 1}, nil},
		{"rimokon cast next", object{"state": "playing", "index": 2}, nil},
		// The media keys and the phone page, when they were started for the default TV by name
		{"cast prev", object{"state": "playing", "index": 1}, []string{"BEAM_TV=bedroom"}},
		{"cast next", object{"state": "playing", "index": 2}, []string{"BEAM_TV=bedroom"}},
	} {
		words := strings.Fields(c.line)
		f.With(c.env...).Run(words[0], words[1:]...).Did("", "")
		c.want["tv"] = "living"
		f.until(c.want)
		if got := f.actions(bedroom); len(got) != 0 {
			t.Fatalf("%s: the default TV was told %q", c.line, got)
		}
	}
	if s := living.State().State; s != "PLAYING" {
		t.Errorf("the cast's own TV is %s", s)
	}
}

// So the default TV needn't be found for them. From rest it's the one that's meant, and it has to be.
func TestACastsButtonsDontNeedTheDefaultTV(t *testing.T) {
	f := newFixture(t, "bedroom", "living")
	living := f.tvs["living"].Host()
	f.Beam("-t", "living", "cast", f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil)).Did("", "")
	f.until(object{"state": "playing", "tv": "living"})
	f.configure(tvConfig{"bedroom", "dlna", ""}, tvConfig{"living", "dlna", living}) // bedroom has no address
	f.beamCast("next").Did("", "")
	f.until(object{"state": "playing", "index": 1, "tv": "living"})
	f.beamCast("toggle").Did("", "")
	f.until(object{"state": "paused", "index": 1, "tv": "living"})
	f.beamCast("prev").Did("", "")
	f.until(object{"state": "playing", "index": 0, "tv": "living"})

	const why = "cast: can't find the address of the TV 'bedroom'; is it on? (`rimokon tvs` lists them)\n"
	f.beamCast("add", f.video("c.mp4", nil, nil)).Want(1, "", why)
	f.ok("stop")
	f.beamCast("resume").Want(1, "", why)
}
