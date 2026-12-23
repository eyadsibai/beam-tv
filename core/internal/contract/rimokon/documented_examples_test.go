//go:build linux || darwin

package rimokon

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestDocumentedExplainCommands(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("default='living'\n[tv.living]\nkind='lg'\nhost='127.0.0.9'\n[tv.bedroom]\nkind='lg'\nhost='127.0.0.8'\nspeaker='arc'\n[speaker.arc]\nkind='sonos'\nhost='127.0.0.7'\n")
	h.ForbidTools("cast", "ffmpeg", "ffprobe", "adb", "cec-client", "ssh", "curl", "wget", "avahi-resolve")
	before := explainFiles(t, h)
	for _, tc := range []struct {
		args []string
		role string
	}{
		{[]string{"explain", "bedroom", "vol", "20"}, "speaker arc (sonos)"},
		{[]string{"explain", "bedroom", "tv", "vol", "20"}, "tv bedroom (lg)"},
	} {
		r := h.Beam(tc.args...)
		if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, tc.role) ||
			strings.Contains(r.Out, "127.0.0.") || strings.Contains(r.Out, "20") {
			t.Fatal("the documented explanation did not show the private device route")
		}
	}
	for _, args := range [][]string{
		{"explain", "--json", "-t", "bedroom", "vol", "20"},
		{"explain", "--json", "bedroom", "vol", "20"},
	} {
		plan := readExplain(t, h.Beam(args...), 0)
		if len(plan.Targets) != 1 || plan.Targets[0].Role != "speaker" || plan.Targets[0].Name != "arc" {
			t.Fatal("the JSON explanation did not select the linked speaker")
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("documented explanations wrote state")
	}
	// A TV sharing its name with a scene must be selected before explain.
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/bedroom", "use living\n", 0o600)
	before = explainFiles(t, h)
	plan := readExplain(t, h.Beam("-t", "bedroom", "explain", "--json", "tv", "vol", "20"), 0)
	if len(plan.Targets) != 1 || plan.Targets[0].Role != "tv" || plan.Targets[0].Name != "bedroom" ||
		!reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("explicit TV selection did not safely resolve the scene collision")
	}
}

func TestDocumentedCastPlanCommands(t *testing.T) {
	h := newCastPlan(t)
	h.ConfigTOML("default='living'\n[tv.living]\nkind='lg'\nhost='127.0.0.9'\n[tv.bedroom]\nkind='chromecast'\nhost='127.0.0.8'\n[tv.den]\nkind='lg'\nhost='127.0.0.7'\n[tv.box]\nkind='chromecast'\nhost='127.0.0.6'\n")
	h.Stub("ffprobe", `printf '%s\n' '{"format":{"format_name":"mov,mp4"},"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"},{"codec_type":"audio","codec_name":"aac"}]}'`)
	before := explainFiles(t, h)
	for _, tc := range []struct {
		args  []string
		names []string
	}{
		{[]string{"cast", "--plan", "movie.mp4"}, []string{"living"}},
		{[]string{"cast", "--plan", "movie.mp4", "--to", "living,bedroom"}, []string{"living", "bedroom"}},
		{[]string{"cast", "--plan", "movie.mp4", "--to", "den,box"}, []string{"den", "box"}},
		{[]string{"cast", "--plan", "movie.mp4", "--all"}, []string{"living", "bedroom", "den", "box"}},
	} {
		r := h.Beam(tc.args...)
		if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "direct:") ||
			strings.Contains(r.Out, "movie.mp4") || strings.Contains(r.Out, "127.0.0.") {
			t.Fatal("the documented media plan did not describe direct playback privately")
		}
		for _, name := range tc.names {
			if !strings.Contains(r.Out, "  tv "+name+" (") {
				t.Errorf("media plan omitted target %q", name)
			}
		}
	}
	p := readCastPlan(t, h.Beam("cast", "--plan", "--json", "movie.mp4", "--to", "living,bedroom"), 0)
	if len(p.Targets) != 2 || p.Targets[0].Name != "living" || p.Targets[1].Name != "bedroom" ||
		p.Targets[0].Mode != "direct" || p.Targets[1].Mode != "direct" {
		t.Fatal("the skill's JSON media plan did not describe both targets")
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("documented media plans wrote state")
	}
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/bedroom", "use living\n", 0o600)
	before = explainFiles(t, h)
	p = readCastPlan(t, h.Beam("-t", "bedroom", "cast", "--plan", "--json", "movie.mp4"), 0)
	if len(p.Targets) != 1 || p.Targets[0].Name != "bedroom" || !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("explicit cast target did not safely resolve the scene collision")
	}
}
