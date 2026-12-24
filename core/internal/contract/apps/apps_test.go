//go:build linux || darwin

// Package apps is beam's contract on what the remotes ask it for besides the status: the
// favourite apps (beam apps, and which of them the TV can open), the name of the app on
// screen in beam status --json, the videos to cast (beam videos) and a YouTube search listed
// here (beam youtube search). Part A5 of Go core phase 8 (#103).
//
// Who depends on it: the Omarchy bar, the Mac app, beam web and the MCP server draw their
// app buttons from `beam apps --json` and name what's on screen from `beam status --json`;
// the caster lists `beam videos`; the remotes search YouTube with `beam youtube search`.
//
// The TV fixtures are the Samsung simulator, an LG TV that doesn't answer (with,
// or without, the cached app list), and the kinds that need no TV to answer.
//
// This file is what the tests share, and beam apps; search_test.go is the search,
// status_test.go the app on screen, videos_test.go the videos.
package apps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// Addresses on loopback where nothing listens: a TV that's off, or gone.
const (
	lgOff      = "127.0.9.40"
	boxHost    = "127.0.9.41"
	samsungOff = "127.0.9.42"
)

// others are TVs of every kind that needs no answer for beam apps.
var others = []string{"[tv.box]\nkind = 'dlna'\nhost = '" + boxHost + "'", "[tv.desk]\nkind = 'cec'\nhost = 'auto'",
	"[tv.bed]\nkind = 'androidtv'\nhost = '127.0.9.43'", "[tv.kitchen]\nkind = 'chromecast'\nhost = '127.0.9.44'"}

// row is one favourite, as beam apps --json has it.
type row struct {
	Name      string  `json:"name"`
	Label     string  `json:"label"`
	ID        string  `json:"id"`
	Available bool    `json:"available"`
	Icon      *string `json:"icon"`
	Reason    string  `json:"reason"`
}

// result is all of beam apps --json.
type result struct {
	TV      string `json:"tv"`
	Kind    string `json:"kind"`
	Checked bool   `json:"checked"`
	Apps    []row  `json:"apps"`
}

// favourites is beam apps --json with these arguments too: it succeeds, says nothing on
// stderr, and prints one line of JSON.
func favourites(t *testing.T, h *contract.Home, args ...string) result {
	t.Helper()
	r := h.Beam(append(args, "--json")...)
	if r.Code != 0 || r.Err != "" || strings.Count(r.Out, "\n") != 1 || !strings.HasSuffix(r.Out, "\n") {
		t.Fatalf("beam %s --json: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
	}
	var got result
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
		t.Fatalf("beam %s --json: %v: %q", strings.Join(args, " "), err, r.Out)
	}
	return got
}

// idOrReason is each row's ID when the TV can open it, else why not.
func idOrReason(rows []row) []string {
	var out []string
	for _, r := range rows {
		if r.Available {
			out = append(out, r.ID)
		} else {
			if r.ID != "" {
				out = append(out, "an ID, but not available: "+r.ID)
			}
			out = append(out, r.Reason)
		}
	}
	return out
}

func wantList(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

// pairs has the TV paired, as a person does: apps --json doesn't.
func pairs(t *testing.T, h *contract.Home) {
	t.Helper()
	if r := h.Beam("pair"); r.Code != 0 {
		t.Fatalf("pair: exit %d %q", r.Code, r.Err)
	}
}

// samsungTV is the Samsung simulator, for this test alone.
func samsungTV(t *testing.T) *contract.Sim {
	t.Helper()
	return contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
}

// asks is how many times the Samsung simulator has been asked for its list of apps.
func asks(t *testing.T, sim *contract.Sim) int {
	t.Helper()
	var st struct {
		AppListAsks int `json:"app_list_asks"`
	}
	sim.State(&st)
	return st.AppListAsks
}

// saved is the list of a TV's apps as Beam keeps it for ten minutes:
// ~/.local/state/beam/apps/<tv>.json. A Beam from before the Go one wrote it the same way, so
// an update keeps it.
type saved struct {
	Kind string  `json:"kind"`
	Host string  `json:"host"`
	At   float64 `json:"at"`
	Apps []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"apps"`
}

func cacheFile(h *contract.Home, tv string) string {
	return h.Path("state", "beam", "apps", tv+".json")
}

// save writes the list of a TV's apps as Beam saved it, ago seconds ago.
func save(t *testing.T, h *contract.Home, tv, kind, host string, ago float64, apps ...[2]string) {
	t.Helper()
	list := []map[string]string{}
	for _, a := range apps {
		list = append(list, map[string]string{"id": a[0], "name": a[1]})
	}
	b, err := json.Marshal(map[string]any{"kind": kind, "host": host,
		"at": float64(time.Now().UnixMicro())/1e6 - ago, "apps": list})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cacheFile(h, tv)), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File(filepath.Join("state", "beam", "apps", tv+".json"), string(b), 0o600)
}

func readSaved(t *testing.T, h *contract.Home, tv string) (saved, bool) {
	t.Helper()
	b, err := os.ReadFile(cacheFile(h, tv))
	if os.IsNotExist(err) {
		return saved{}, false
	}
	var s saved
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		t.Fatalf("%s: %v", cacheFile(h, tv), err)
	}
	return s, true
}

// lgApps are what an LG TV lists (lgtv_sim.py's, and a real one's ids).
var lgApps = [][2]string{{"netflix", "Netflix"}, {"youtube.leanback.v4", "YouTube"},
	{"net.mbc.shahid-lgapp", "Shahid"}, {"spotify-beehive", "Spotify - Music and Podcasts"},
	{"com.webos.app.livetv", "Live TV"}}

// ---------- with no TV that answers ----------

// The whole of what it prints, to the byte: the JSON on one line, as Python's json.dumps
// wrote it (", " and ": ", the icons as they are), and the table.
func TestApps_NoTVSetUp(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	row := func(name, icon string) string {
		return `{"name": "` + name + `", "label": "` + name + `", "id": "", "available": false, "icon": "` + icon +
			`", "reason": "no TV set up (rimokon setup)"}`
	}
	h.Beam("apps", "--json").Want(0, `{"tv": "", "kind": "", "checked": true, "apps": [`+
		row("Netflix", "\U000f0746")+", "+row("YouTube", "\U000f05c3")+", "+row("Prime Video", "\uf270")+", "+
		row("Plex", "\U000f06ba")+"]}\n", "")
	h.Beam("apps").Want(0, "favourites (apps) on no TV\n"+
		"  --  Netflix          no TV set up (rimokon setup)\n"+
		"  --  YouTube          no TV set up (rimokon setup)\n"+
		"  --  Prime Video      no TV set up (rimokon setup)\n"+
		"  --  Plex             no TV set up (rimokon setup)\n", "")
}

func TestApps_KindsThatCantOpenApps(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML(strings.Join(append([]string{"apps = ['Netflix', 'nosuchapp']"}, others...), "\n") + "\n")
	for tv, reason := range map[string]string{"box": "this TV is for casting only", "desk": "HDMI-CEC can't open apps"} {
		got := favourites(t, h, "-t", tv, "apps")
		if got.TV != tv || !got.Checked {
			t.Errorf("%s: tv %q, checked %v", tv, got.TV, got.Checked)
		}
		wantList(t, tv, idOrReason(got.Apps), []string{reason, reason})
	}
	// An app Beam doesn't know is called what it was given, with no icon
	got := favourites(t, h, "-t", "box", "apps").Apps[1]
	if got != (row{Name: "nosuchapp", Label: "nosuchapp", Reason: "this TV is for casting only"}) {
		t.Errorf("an unknown app: %+v", got)
	}
	h.Beam("-t", "desk", "apps").Want(0, "favourites (apps) on desk (cec)\n"+
		"  --  Netflix          HDMI-CEC can't open apps\n"+
		"  --  nosuchapp        HDMI-CEC can't open apps\n", "")
}

// An Android TV is never asked: an app Beam knows has its package, and a package written
// out is taken as it is.
func TestApps_AndroidTV(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Stub("adb", `echo "adb $*" >>"$HOME/adb-runs"; exit 1`)
	h.ConfigTOML(strings.Join(append([]string{"default = 'bed'", "apps = ['Netflix', 'com.example.player', 'nosuchapp', 'Prime', 'Peacock']"}, others...), "\n") + "\n")
	got := favourites(t, h, "apps")
	if got.TV != "bed" || got.Kind != "androidtv" || !got.Checked {
		t.Errorf("tv %q, kind %q, checked %v", got.TV, got.Kind, got.Checked)
	}
	notKnown := "not an app Rimokon knows on Android TV; add its package name to apps in config.toml"
	wantList(t, "rows", idOrReason(got.Apps), []string{"com.netflix.ninja", "com.example.player", notKnown,
		"com.amazon.amazonvideo.livingroom", notKnown})
	if got.Apps[3].Label != "Prime Video" || got.Apps[1].Label != "com.example.player" {
		t.Errorf("labels: %q, %q", got.Apps[3].Label, got.Apps[1].Label)
	}
	h.Beam("apps").Want(0, "favourites (apps) on bed (androidtv)\n"+
		"  ok  Netflix          com.netflix.ninja\n"+
		"  ok  com.example.player com.example.player\n"+
		"  --  nosuchapp        "+notKnown+"\n"+
		"  ok  Prime Video      com.amazon.amazonvideo.livingroom\n"+
		"  --  Peacock          "+notKnown+"\n", "")
	if _, err := os.Stat(h.Path("adb-runs")); err == nil {
		t.Error("beam apps ran adb")
	}
}

// One button an app: the same app named twice, or under another of its names, is offered once.
func TestApps_TheSameAppTwice(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'bed'", "apps = ['Prime', 'Prime Video', 'com.netflix.ninja', 'Netflix']"}, others...), "\n") + "\n")
	wantList(t, "rows", idOrReason(favourites(t, h, "apps").Apps), []string{"com.amazon.amazonvideo.livingroom",
		"the same app as Prime", "com.netflix.ninja", "the same app as com.netflix.ninja"})
}

// The TOML array keeps the order, with each app once regardless of case. A missing array
// selects the defaults; an explicitly empty array selects none. The saved array takes priority
// over the process environment.
func TestApps_BEAM_APPS(t *testing.T) {
	t.Parallel()
	names := func(h *contract.Home) []string {
		var out []string
		for _, r := range favourites(t, h, "apps").Apps {
			out = append(out, r.Name)
		}
		return out
	}
	defaults := []string{"Netflix", "YouTube", "Prime Video", "Plex"}
	h := contract.New(t)
	wantList(t, "unset", names(h), defaults)
	wantList(t, "empty environment", names(h.With("BEAM_APPS=")), defaults)
	wantList(t, "only commas in environment", names(h.With("BEAM_APPS=, ,")), defaults)
	h.ConfigTOML("apps = []\n")
	wantList(t, "explicit empty", names(h), nil)
	h.ConfigTOML("apps = ['  netflix ', 'NETFLIX', '', '  Prime    Video  ', 'YouTube', 'Netflix']\n")
	wantList(t, "tidied", names(h), []string{"netflix", "Prime Video", "YouTube"})
	wantList(t, "the config over the environment", names(h.With("BEAM_APPS=Plex")), []string{"netflix", "Prime Video", "YouTube"})
	h.ConfigTOML("[tv.box]\nkind = 'dlna'\nhost = '" + (boxHost) + "'\n")
	wantList(t, "the environment's", names(h.With("BEAM_APPS=Plex, Kodi")), []string{"Plex", "Kodi"})
}

// The TV it's for: -t, a TV's name before the command, the current one; one that isn't
// there is said so, as for any command.
func TestApps_WhichTV(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'desk'"}, others...), "\n") + "\n")
	for _, c := range []struct {
		args []string
		tv   string
	}{{[]string{"apps"}, "desk"}, {[]string{"-t", "box", "apps"}, "box"}, {[]string{"box", "apps"}, "box"},
		{[]string{"--tv=bed", "apps"}, "bed"}} {
		if got := favourites(t, h, c.args...); got.TV != c.tv {
			t.Errorf("beam %s: tv %q, want %q", strings.Join(c.args, " "), got.TV, c.tv)
		}
	}
	h.Beam("-t", "nosuch", "apps", "--json").Want(2, "", "beam: no TV called 'nosuch' (known: box, desk, bed, kitchen)\n")
	h.ConfigTOML(strings.Join(append([]string{"default = 'gone'"}, others...), "\n") + "\n")
	h.Beam("apps").Want(2, "", "beam: no TV called 'gone' (known: box, desk, bed, kitchen)\n")
}

const appsHelp = `rimokon apps [--json] [--refresh]

Your favourite apps (apps in ~/.config/rimokon/config.toml, default
"Netflix, YouTube, Prime Video, Plex") and which of them the current TV can open.
The remotes show a button for each one it can. --refresh asks the TV again
instead of using the list it gave in the last 10 minutes.

rimokon apps --all [--json] lists the apps on the TV instead (Android TV: with network debugging).
`

func TestApps_HelpAndWhatsRefused(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	for _, help := range []string{"--help", "-h", "help"} {
		h.Beam("apps", help).Want(0, appsHelp, "")
	}
	h.Beam("apps", "--refresh", "--help").Want(0, appsHelp, "")
	// What it says differs (the Python named itself): a usage, exit 2
	for _, args := range [][]string{{"--yaml"}, {"--json", "x"}} {
		r := h.Beam(append([]string{"apps"}, args...)...)
		if r.Code != 2 || r.Out != "" || r.Err == "" {
			t.Errorf("beam apps %s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
		}
	}
	// Any order, any number of times
	for _, args := range [][]string{{"--refresh", "--json"}, {"--json", "--json"}} {
		r := h.Beam(append([]string{"apps"}, args...)...)
		if r.Code != 0 || !strings.HasPrefix(r.Out, `{"tv": "", "kind": "", "checked": true, "apps": [`) {
			t.Errorf("beam apps %s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
		}
	}
}

// ---------- an LG TV: what it lists, or Beam's names for its apps ----------

// The list an LG TV gave within ten minutes is used, and the TV isn't asked (here it's off):
// Beam's IDs for an app first, then the same title or ID, then a title or ID with the name in
// it, but never another app Beam knows (YouTube Music for YouTube).
func TestApps_LGFromItsList(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML(strings.Join(append([]string{"default = 'living'",
		"apps = ['Netflix', 'shahid', 'Prime Video', 'spotify', 'com.webos.app.livetv', 'YouTube', 'ytm', 'شاهد', '!!', 'Foo']",
		"[tv.living]\nkind = 'lg'\nhost = '" + lgOff + "'"}, others...), "\n") + "\n")
	save(t, h, "living", "lg", lgOff, 30, append(lgApps, [2]string{"com.google.ytm", "YouTube Music"},
		[2]string{"a", "العربية"}, [2]string{"b", "شاهد"})...)
	got := favourites(t, h, "apps")
	if got.TV != "living" || got.Kind != "lg" || !got.Checked {
		t.Errorf("tv %q, kind %q, checked %v", got.TV, got.Kind, got.Checked)
	}
	none := "not installed on the TV"
	wantList(t, "rows", idOrReason(got.Apps), []string{"netflix", "net.mbc.shahid-lgapp", none, "spotify-beehive",
		"com.webos.app.livetv", "youtube.leanback.v4", "com.google.ytm", "b", none, none})
	var labels []string
	for _, r := range got.Apps {
		labels = append(labels, r.Label)
	}
	// An app Beam doesn't know takes the TV's title for it
	wantList(t, "labels", labels, []string{"Netflix", "Shahid", "Prime Video", "Spotify", "Live TV", "YouTube",
		"YouTube Music", "شاهد", "!!", "Foo"})
	// YouTube Music isn't YouTube
	save(t, h, "living", "lg", lgOff, 30, [2]string{"com.google.ytm", "YouTube Music"})
	h.ConfigTOML("apps = ['YouTube', 'YouTube Music']\n[tv.living]\nkind = 'lg'\nhost = '" + (lgOff) + "'\n")
	wantList(t, "YouTube", idOrReason(favourites(t, h, "apps").Apps), []string{none, "com.google.ytm"})
}

// A list older than ten minutes, or saved for another kind of TV or another address under the
// same name, or not one of Beam's, isn't used: the TV is asked, and here it doesn't answer, so
// it's Beam's own names for the apps, unchecked. An old list of this TV's is better than that.
func TestApps_LGThatDoesntAnswer(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("apps = ['Netflix', 'Prime', 'Max', 'nosuchapp']\n[tv.living]\nkind = 'lg'\nhost = '" + (lgOff) + "'\n")
	guessed := []string{"netflix", "amazon", "Max", "the TV didn't answer, so its apps couldn't be checked"}
	wantList(t, "never heard from", idOrReason(favourites(t, h, "apps").Apps), guessed)
	for _, c := range []struct {
		what string
		save func()
	}{
		{"another address", func() { save(t, h, "living", "lg", "127.0.9.50", 30, lgApps...) }},
		{"another kind", func() { save(t, h, "living", "samsung", lgOff, 30, lgApps...) }},
		{"not JSON", func() { h.File("state/beam/apps/living.json", "not json", 0o600) }},
		{"no time", func() {
			h.File("state/beam/apps/living.json", `{"kind": "lg", "host": "`+lgOff+`", "apps": [{"id": "netflix"}]}`, 0o600)
		}},
	} {
		c.save()
		got := favourites(t, h, "apps")
		if got.Checked {
			t.Errorf("%s: checked", c.what)
		}
		wantList(t, c.what, idOrReason(got.Apps), guessed)
	}
	save(t, h, "living", "lg", lgOff, 3600, lgApps...)
	got := favourites(t, h, "apps")
	if got.Checked {
		t.Error("an old list: checked")
	}
	wantList(t, "an old list", idOrReason(got.Apps), []string{"netflix", "not installed on the TV", "not installed on the TV",
		"not installed on the TV"})
	h.Beam("apps", "--refresh").Want(0, "favourites (apps) on living (lg), not checked with the TV\n"+
		"  ok  Netflix          netflix\n"+
		"  --  Prime Video      not installed on the TV\n"+
		"  --  Max              not installed on the TV\n"+
		"  --  nosuchapp        not installed on the TV\n", "")
	if s, ok := readSaved(t, h, "living"); !ok || time.Since(time.Unix(int64(s.At), 0)) < 50*time.Minute {
		t.Error("a TV that didn't answer had its old list saved again, as new")
	}
}

// ---------- a Samsung TV: its list, or the IDs Beam knows ----------

func TestApps_SamsungFromItsList(t *testing.T) {
	t.Parallel()
	sim := samsungTV(t)
	h := contract.New(t)
	h.ConfigTOML("default = 'sam'\napps = ['Netflix', '3201910019365', 'Plex', 'Disney+', 'cool', 'YouTube', '3201907018807']\n[tv.sam]\nkind = 'samsung'\nhost = '" + (sim.Host()) + "'\n")
	sim.Set(map[string]any{"apps": []any{
		[]any{"3201907018807", "Netflix", 2}, []any{"3201910019365", "Prime Video", 2}, []any{"3201512006963", "Plex", 2},
		[]any{"999", "Cool Player", 4}, []any{"777", "YouTube Music", 2}}})
	pairs(t, h)
	got := favourites(t, h, "apps")
	if got.TV != "sam" || got.Kind != "samsung" || !got.Checked {
		t.Errorf("tv %q, kind %q, checked %v", got.TV, got.Kind, got.Checked)
	}
	wantList(t, "rows", idOrReason(got.Apps), []string{"3201907018807", "3201910019365", "3201512006963",
		"not installed on the TV", "999", "not installed on the TV", "the same app as Netflix"})
	wantList(t, "labels", []string{got.Apps[1].Label, got.Apps[4].Label}, []string{"Prime Video", "Cool Player"})
	// Saved, for ten minutes: the TV is asked once, but for --refresh
	if n := asks(t, sim); n != 1 {
		t.Errorf("asked %d times", n)
	}
	s, ok := readSaved(t, h, "sam")
	if !ok || s.Kind != "samsung" || s.Host != sim.Host() || time.Since(time.UnixMicro(int64(s.At*1e6))).Abs() > time.Minute ||
		len(s.Apps) != 5 || !slices.ContainsFunc(s.Apps, func(a struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}) bool {
		return a.ID == "999" && a.Name == "Cool Player"
	}) {
		t.Errorf("saved %+v", s)
	}
	if fi, err := os.Stat(cacheFile(h, "sam")); err == nil && fi.Mode().Perm()&0o022 != 0 {
		t.Errorf("saved with mode %v", fi.Mode())
	}
	h.Beam("apps").Want(0, "favourites (apps) on sam (samsung)\n"+
		"  ok  Netflix          3201907018807\n"+
		"  ok  Prime Video      3201910019365\n"+
		"  ok  Plex             3201512006963\n"+
		"  --  Disney+          not installed on the TV\n"+
		"  ok  Cool Player      999\n"+
		"  --  YouTube          not installed on the TV\n"+
		"  --  Netflix          the same app as Netflix\n", "")
	favourites(t, h, "apps")
	if n := asks(t, sim); n != 1 {
		t.Errorf("asked %d times within ten minutes", n)
	}
	favourites(t, h, "apps", "--refresh")
	if n := asks(t, sim); n != 2 {
		t.Errorf("--refresh: asked %d times in all", n)
	}
	// Ten minutes on, it's asked again
	save(t, h, "sam", "samsung", sim.Host(), 601, [2]string{"3201907018807", "Netflix"})
	favourites(t, h, "apps")
	if n := asks(t, sim); n != 3 {
		t.Errorf("after ten minutes: asked %d times in all", n)
	}
}

// A Samsung TV that won't list its apps (many from 2020 on): the IDs Beam knows stand in,
// unchecked, and nothing is saved, so it's asked again next time.
func TestApps_SamsungThatWontListThem(t *testing.T) {
	t.Parallel()
	sim := samsungTV(t)
	h := contract.New(t)
	h.ConfigTOML("default = 'sam'\napps = ['Netflix', '3201910019365', '32019999999', 'org.example.app', 'Jellyfin', 'nosuchapp', '11101200001']\n[tv.sam]\nkind = 'samsung'\nhost = '" + (sim.Host()) + "'\n")
	sim.Set(map[string]any{"list_apps": false})
	pairs(t, h)
	got := favourites(t, h, "apps")
	if got.Checked {
		t.Error("checked")
	}
	unknown := "the TV didn't list its apps, and Rimokon doesn't know this one's ID"
	// An app Beam knows is offered by its name, and beam app tries each of its IDs; another of
	// its IDs, by itself, is the same app: one button an app
	wantList(t, "rows", idOrReason(got.Apps), []string{"Netflix", "3201910019365", "32019999999", "org.example.app",
		unknown, unknown, "the same app as Netflix"})
	if _, ok := readSaved(t, h, "sam"); ok {
		t.Error("saved a list it didn't get")
	}
	favourites(t, h, "apps")
	if n := asks(t, sim); n != 2 {
		t.Errorf("asked %d times, want 2", n)
	}
}

// SAMSUNGTV_HOST: the TV there is asked, and its list is saved under its address, so it's
// never given to the TV set up, nor that one's to it.
func TestApps_AnotherAddressForTheSameTV(t *testing.T) {
	t.Parallel()
	sim := samsungTV(t)
	h := contract.New(t)
	h.ConfigTOML("default = 'sam'\napps = ['Netflix', 'Plex']\n[tv.sam]\nkind = 'samsung'\nhost = '" + (samsungOff) + "'\n")
	pairs(t, h.With("SAMSUNGTV_HOST="+sim.Host()))
	got := favourites(t, h.With("SAMSUNGTV_HOST="+sim.Host()), "apps")
	if !got.Checked {
		t.Error("the TV there wasn't asked")
	}
	wantList(t, "there", idOrReason(got.Apps), []string{"3201907018807", "3201512006963"})
	if s, _ := readSaved(t, h, "sam"); s.Host != sim.Host() {
		t.Errorf("saved for %q", s.Host)
	}
	got = favourites(t, h, "apps")
	if got.Checked {
		t.Error("the TV set up was given the list of the one at SAMSUNGTV_HOST")
	}
	wantList(t, "set up", idOrReason(got.Apps), []string{"Netflix", "Plex"})
}

// The apps helper must use the same one-address lease as the other device
// contracts, including the Linux rehearsal of the macOS runner.
func TestSamsungSimulatorUsesContractLoopback(t *testing.T) {
	t.Setenv("RIMOKON_TEST_ONE_LOOPBACK", "1")
	sim := samsungTV(t)
	if got := sim.Host(); got != "127.0.0.1" {
		t.Fatalf("Samsung apps simulator bypassed the single loopback lease: %s", got)
	}
}
