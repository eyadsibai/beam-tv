//go:build linux || darwin

package rimokon

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// What a command line is taken for, and what's said first when several things are wrong with it.

func orderHome(t *testing.T, toml string, scenes map[string]string) *contract.Home {
	t.Helper()
	h := contract.New(t)
	h.ConfigTOML(toml)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	for name, text := range scenes {
		h.File("config/beam/scenes/"+name, text, 0o600)
	}
	return h
}

const orderTVs = "default = 'bedroom'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.250.250.250'\n" +
	"[tv.odd]\nkind = 'toaster'\nhost = '127.250.250.250'\n[tv.stick]\nkind = 'chromecast'\nhost = '127.250.250.250'\n" +
	"[speaker.arc]\nkind = 'sonos'\nhost = '127.250.250.251'\n"

func TestOrder_HelpComesBeforeWhatIsWrong(t *testing.T) {
	t.Parallel()
	help := orderHome(t, orderTVs, nil).Beam("--help")
	if help.Code != 0 || help.Out == "" {
		t.Fatalf("--help: exit %d, %q", help.Code, help.Err)
	}
	scenes := map[string]string{"movie": "vol 5\n"}
	broken := orderHome(t, "default = 'bedroom\n", scenes)
	broken.Beam().Want(0, help.Out, "")
	for _, args := range [][]string{{"movie", "--help"}, {"cast", "x", "--help"}, {"bedroom", "tv", "vol", "--help"}} {
		if r := broken.Beam(args...); r.Code != 0 || r.Out == "" || r.Err != "" {
			t.Errorf("broken settings, %q: exit %d, stdout %q, stderr %q; want help", args, r.Code, r.Out, r.Err)
		}
	}
	h := orderHome(t, orderTVs, scenes)
	for _, args := range [][]string{{"-t", "gone", "tv", "--help"}, {"-t", "gone", "cast", "--help"}, {"-s", "gone", "tv", "--help"}} {
		if r := h.Beam(args...); r.Code != 0 || r.Out == "" || r.Err != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want help", args, r.Code, r.Out, r.Err)
		}
	}
}

func TestOrder_WhichMistakeIsSaid(t *testing.T) {
	t.Parallel()
	h := orderHome(t, orderTVs+"[tv.wall]\nkind = 'dlna'\n", map[string]string{"movie": "vol 5\n"})
	const (
		noTV      = "beam: no TV called 'gone' (known: bedroom, odd, stick, wall)\n"
		noSpeaker = "beam: no speaker called 'gone' (known: arc)\n"
		oddKind   = "beam: TV 'odd' has an unknown kind 'toaster' (lg, samsung, androidtv, roku, chromecast, dlna or cec)\n"
	)
	for _, tc := range []struct {
		name string
		args []string
		code int
		err  string
	}{
		{"the TV, then the speaker", []string{"-t", "gone", "-s", "gone", "vol"}, 2, noTV},
		{"the speaker, then the TV's kind", []string{"-t", "odd", "-s", "gone", "vol"}, 2, noSpeaker},
		{"the kind, then what it can't do", []string{"-t", "odd", "notify", "hello"}, 1, oddKind},
		{"the kind, then a scene", []string{"-t", "odd", "movie"}, 1, oddKind},
		{"the kind, then a word that's nothing", []string{"-t", "odd", "nothing_like_it"}, 1, oddKind},
		{"a private message's TV by its whole name, before whether it's there", []string{"-t", "gone", "notify", "--stdin"}, 2,
			"beam: notify --stdin needs an explicit, exact TV name (-t NAME)\n"},
		{"the words, before a TV that has no address", []string{"-t", "wall", "tv", "cast", "status"}, 1,
			"beam: set the TV's host in " + h.Path("config/beam/config.toml") + " (or run: rimokon setup)\n"},
	} {
		h.Beam(tc.args...).Want(tc.code, "", tc.err)
	}
	// The media keys, for a TV by name: there's no desktop session here, nor MPRIS on a Mac
	if r := h.Beam("bedroom", "mpris"); r.Code != 1 || strings.Contains(r.Err, "unknown command") {
		t.Errorf("bedroom mpris: exit %d, stderr %q", r.Code, r.Err)
	}
}

// A TV's name before the command isn't the command: the log has the command's name, never what
// the TV is called.
func TestOrder_TheLogHasTheCommandAfterATVsName(t *testing.T) {
	t.Parallel()
	h := orderHome(t, strings.ReplaceAll(orderTVs, "bedroom", "private_room"), nil)
	h.Beam("private_room", "vol", "nonsense")
	b, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	if log := string(b); !strings.Contains(log, " vol: exit ") || strings.Contains(log, "private_room") {
		t.Errorf("the log is %q", log)
	}
}

func TestOrder_ASceneCalledYoutubeRunsAloneOnly(t *testing.T) {
	t.Parallel()
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h := orderHome(t, strings.Replace(orderTVs, "127.250.250.250", tv.Host(), 1), map[string]string{"youtube": "vol 5\n"})
	volume := func() int {
		var s lg.State
		tv.State(&s)
		return s.Volume
	}
	tv.Set(map[string]any{"volume": 12})
	h.Beam("youtube", "notalink")
	if got := volume(); got != 12 {
		t.Errorf("with a word after it, the scene ran: the volume is %d", got)
	}
	h.Beam("youtube")
	if got := volume(); got != 5 {
		t.Errorf("alone, the scene didn't run: the volume is %d", got)
	}
}

// The programs beam runs get the settings' environment and the TV and speaker picked.
func TestOrder_ProgramsGetTheSettingsEnvironment(t *testing.T) {
	t.Parallel()
	h := orderHome(t, orderTVs+"[environment]\nORDER_TEST = 'from the settings'\n", nil)
	for _, tool := range []string{"yt-dlp", "sonos", "hyprctl", "systemctl"} {
		h.Stub(tool, `{ echo "$ORDER_TEST, $BEAM_TV, $*"; cat; } >>'`+h.Path("got")+"'")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"youtube", "search", "cats"}, "cats"},
		{[]string{"youtube", "search", "--", "--on-tv"}, "--on-tv"}, // the words to look for
		{[]string{"-s", "arc", "sonos", "queue"}, "127.250.250.251 queue"},
		{[]string{"screen", "status"}, "is-active"},
	} {
		if tc.args[0] == "screen" && runtime.GOOS != "linux" {
			continue
		}
		os.Remove(h.Path("got"))
		r := h.Beam(tc.args...)
		got, _ := os.ReadFile(h.Path("got"))
		if !strings.HasPrefix(string(got), "from the settings, bedroom, ") || !strings.Contains(string(got), tc.want) {
			t.Errorf("%q: the program got %q (exit %d, stderr %q)", tc.args, got, r.Code, r.Err)
		}
	}
}

// A word that's more than one of them is a command first, then a scene, then a TV's name.
func TestOrder_ANameThatsAlsoACommandOrAScene(t *testing.T) {
	t.Parallel()
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	at := "']\nkind = 'lg'\nhost = '" + tv.Host() + "'\n"
	h := orderHome(t, "default = 'bedroom'\n[tv.'bedroom"+at+"[tv.'movie"+at+"[tv.'mute"+at+
		"speaker = 'arc'\n[speaker.arc]\nkind = 'sonos'\n", map[string]string{"movie": "vol 5\n", "unmute": "vol 6\n"})
	for _, tc := range []struct {
		args   []string
		volume int
		muted  bool
	}{
		{[]string{"bedroom", "vol", "30"}, 30, false},
		{[]string{"movie", "vol", "30"}, 5, false},
		{[]string{"mute", "vol", "30"}, 12, true},
		{[]string{"-t", "movie", "vol", "30"}, 30, false},
		{[]string{"unmute", "vol", "30"}, 12, false},
		{[]string{"-t", "mute", "movie"}, 5, false},
		// (the speaker linked to it has no address: the volume is the TV's)
		{[]string{"-t", "mute", "vol", "30"}, 30, false},
	} {
		tv.Set(map[string]any{"volume": 12, "muted": false})
		r := h.Beam(tc.args...)
		var s lg.State
		if tv.State(&s); s.Volume != tc.volume || s.Muted != tc.muted {
			t.Errorf("%q: volume %d, muted %v; want %d, %v (exit %d, stderr %q)", tc.args, s.Volume, s.Muted, tc.volume, tc.muted, r.Code, r.Err)
		}
	}
}

// Explain tells the same command lines apart as the command itself does.
func TestOrder_ExplainGoesByTheSameOrder(t *testing.T) {
	t.Parallel()
	h := orderHome(t, orderTVs+"[tv.movie]\nkind = 'lg'\nhost = '127.250.250.250'\nspeaker = 'bare'\n"+
		"[speaker.bare]\nkind = 'sonos'\n[speaker.strange]\nkind = 'toaster'\nhost = '127.250.250.251'\n",
		map[string]string{"movie": "vol 5\n"})
	for _, tc := range []struct {
		args    []string
		code    int
		command string
		targets string // role, name and kind of each
		err     string
	}{
		{[]string{"movie", "vol", "30"}, 0, "scene", "", ""},
		{[]string{"-t", "movie", "vol", "30"}, 0, "vol", "tv movie lg", ""},
		{[]string{"-t", "odd", "vol", "30"}, 1, "vol", "", "the selected TV has an unknown kind"},
		{[]string{"-t", "odd", "menu"}, 1, "menu", "", "the selected TV has an unknown kind"},
		{[]string{"-s", "=bare", "vol", "30"}, 1, "vol", "", "the selected speaker has no address"},
		{[]string{"-s", "strange", "vol", "30"}, 1, "vol", "speaker strange unknown", "the selected speaker has an unknown kind"},
		{[]string{"youtube", "search", "cats"}, 0, "youtube", "", ""},
		{[]string{"-t", "stick", "youtube", "search", "--on-tv", "cats"}, 0, "youtube", "", ""},
		{[]string{"screen"}, 0, "screen", "tv bedroom lg", ""},
		{[]string{"menu"}, 0, "menu", "", ""},
	} {
		plan := readExplain(t, h.Beam(append([]string{"explain", "--json"}, tc.args...)...), tc.code)
		var targets []string
		for _, target := range plan.Targets {
			targets = append(targets, target.Role+" "+target.Name+" "+target.Kind)
		}
		if got := strings.Join(targets, ", "); plan.Command != tc.command || got != tc.targets || plan.Error != tc.err {
			t.Errorf("%q: command %q, targets %q, error %q; want %q, %q, %q", tc.args, plan.Command, got, plan.Error, tc.command, tc.targets, tc.err)
		}
	}
	// With a speaker and no TV, vol is the speaker's; beam tv vol is still the TV's
	h = orderHome(t, "[speaker.arc]\nkind = 'sonos'\nhost = '127.250.250.251'\n", nil)
	for role, args := range map[string][]string{"speaker": {"vol", "30"}, "tv": {"tv", "vol", "30"}} {
		plan := readExplain(t, h.Beam(append([]string{"explain", "--json"}, args...)...), 0)
		if len(plan.Targets) != 1 || plan.Targets[0].Role != role {
			t.Errorf("a speaker and no TV, %q: %+v; want the %s", args, plan.Targets, role)
		}
	}
}

func TestOrder_ExplainSaysWhatOldSettingsNeed(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.File("config/beam/config", "TVS=(\"bedroom=lg 127.250.250.250\")\n", 0o600)
	plan := readExplain(t, h.Beam("explain", "--json", "vol", "30"), 78)
	if plan.Error != "settings need migration; run rimokon settings migrate" {
		t.Errorf("%+v", plan)
	}
}

// After --, --on-tv is a word to look for: the results are listed here, and no TV is asked.
func TestOrder_ExplainReadsTheWordsAfterTheDelimiter(t *testing.T) {
	t.Parallel()
	h := orderHome(t, orderTVs, nil)
	for _, tc := range []struct {
		args    []string
		targets int
	}{
		{[]string{"youtube", "search", "--", "--on-tv"}, 0},
		{[]string{"youtube", "search", "cats", "--", "--on-tv"}, 0},
		{[]string{"youtube", "search", "--on-tv", "--", "cats"}, 1},
		{[]string{"youtube", "search", "--on-tv", "--", "--on-tv"}, 1},
	} {
		plan := readExplain(t, h.Beam(append([]string{"explain", "--json"}, tc.args...)...), 0)
		if len(plan.Targets) != tc.targets {
			t.Errorf("%q: explain names %+v; the command asks %d TVs", tc.args, plan.Targets, tc.targets)
		}
	}
}

// A cast can be stopped with only the old settings there; the caster's other commands wait for
// them to be moved over.
func TestOrder_OldSettingsLetACastBeStopped(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.File("config/beam/config", "TVS=(\"bedroom=lg 127.250.250.250\")\n", 0o600)
	h.Stub("cast", `echo "cast $*"`)
	h.Beam("cast", "quit").Want(0, "cast quit\n", "")
	for _, args := range [][]string{{"cast", "pause"}, {"cast", "quit", "now"}} {
		if r := h.Beam(args...); r.Code != 78 || r.Out != "" {
			t.Errorf("%q: exit %d, stdout %q; want the settings moved over first", args, r.Code, r.Out)
		}
	}
}

// beam tv cast is the caster's too: its options decide which TVs it plays on.
func TestOrder_ExplainLeavesTVCastToTheCaster(t *testing.T) {
	t.Parallel()
	h := orderHome(t, orderTVs, nil)
	for _, tv := range []string{"bedroom", "stick"} {
		for _, args := range [][]string{{"cast", "movie.mp4"}, {"tv", "cast", "movie.mp4"}} {
			plan := readExplain(t, h.Beam(append([]string{"explain", "--json", "-t", tv}, args...)...), 0)
			if len(plan.Targets) != 0 || plan.Complete {
				t.Errorf("%s, %q: %+v; want no TV named, and incomplete", tv, args, plan)
			}
		}
	}
}

// CAST_HOST stands in for the address a DLNA TV hasn't been given.
func TestOrder_CastHostIsADLNATVsAddress(t *testing.T) {
	t.Parallel()
	h := orderHome(t, "default = 'wall'\n[tv.wall]\nkind = 'dlna'\n", nil)
	h.Stub("cast", `echo "cast $* at $CAST_HOST"`)
	if r := h.Beam("tv", "cast", "status"); r.Code != 1 || r.Out != "" {
		t.Errorf("with no address: exit %d, stdout %q", r.Code, r.Out)
	}
	h.With("CAST_HOST=127.250.250.250").Beam("tv", "cast", "status").Want(0, "cast status at 127.250.250.250\n", "")
}

// With no TV set up, --on-tv is for the LG TV at LGTV_HOST; without it, the search is here.
func TestOrder_SearchOnTheTVWithNoneSetUp(t *testing.T) {
	t.Parallel()
	h := orderHome(t, "", nil).With("LGTV_HOST=127.250.250.250")
	h.Stub("yt-dlp", "echo >'"+h.Path("searched")+"'")
	for _, tc := range []struct {
		args []string
		here bool
	}{{[]string{"--on-tv", "cats"}, false}, {[]string{"cats"}, true}} {
		r := h.Beam(append([]string{"youtube", "search"}, tc.args...)...)
		if _, err := os.Stat(h.Path("searched")); (err == nil) != tc.here || !tc.here && !strings.Contains(r.Err, "lgtv: ") {
			t.Errorf("%q: searched here %v; exit %d, stderr %q", tc.args, err == nil, r.Code, r.Err)
		}
	}
}
