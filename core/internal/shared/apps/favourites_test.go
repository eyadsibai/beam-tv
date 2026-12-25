package apps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

var lgApps = []Listed{{"netflix", "Netflix"}, {"youtube.leanback.v4", "YouTube"}, {"net.mbc.shahid-lgapp", "Shahid"},
	{"spotify-beehive", "Spotify - Music and Podcasts"}, {"com.webos.app.livetv", "Live TV"}}

func TestParseFavourites(t *testing.T) {
	for _, text := range []string{"", "  ", " , ,"} {
		if got := ParseFavourites(text); !reflect.DeepEqual(got, DefaultFavourites) {
			t.Errorf("%q: %q", text, got)
		}
	}
	got := ParseFavourites(" netflix ,YouTube,,  Prime   Video , NETFLIX, shahid,ΣΊΣΥΦΟΣ,σίσυφος")
	if want := []string{"netflix", "YouTube", "Prime Video", "shahid", "ΣΊΣΥΦΟΣ"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestMatch(t *testing.T) {
	id := func(name string, listed []Listed, ids ...string) string {
		if hit, ok := Match(name, listed, ids); ok {
			return hit.ID
		}
		return "-"
	}
	for _, c := range []struct{ got, want string }{
		{id("netflix", lgApps, "netflix"), "netflix"},
		{id("Shahid", lgApps, Find("shahid").LG...), "net.mbc.shahid-lgapp"},
		{id("spotify", lgApps), "spotify-beehive"}, // a title with it in
		{id("com.webos.app.livetv", lgApps), "com.webos.app.livetv"},
		{id("COM.WEBOS.APP.LIVETV", lgApps), "com.webos.app.livetv"},
		{id("Prime Video", lgApps, "amazon"), "-"},
		// a known app isn't swapped for another one, but a name Beam doesn't know finds it
		{id("YouTube", []Listed{{"com.google.ytm", "YouTube Music"}}, "youtube.leanback.v4"), "-"},
		{id("music", []Listed{{"com.google.ytm", "YouTube Music"}}), "com.google.ytm"},
		// names in other scripts stay apart
		{id("شاهد", []Listed{{"a", "العربية"}, {"b", "شاهد"}}), "b"},
		{id("!!", []Listed{{"a", "العربية"}, {"b", "شاهد"}}), "-"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	// Of two with the same ID, the first
	if hit, _ := Match("x", []Listed{{"1", "x one"}, {"1", "x two"}}, []string{"1"}); hit.Name != "x one" {
		t.Errorf("of two with the same ID: %+v", hit)
	}
}

// rows are Check's rows by name: the ID it can open, or why not.
func rows(names []string, tv *TV, listed []Listed, checked bool) map[string]string {
	out := map[string]string{}
	for _, r := range Check(names, tv, listed, checked).Get("apps").([]any) {
		o := py.AsObject(r)
		if o.Get("available") == true {
			out[o.Get("name").(string)] = o.Get("id").(string)
		} else {
			out[o.Get("name").(string)] = "-" + o.Get("reason").(string)
		}
	}
	return out
}

func TestCheck(t *testing.T) {
	lg := &TV{Name: "living", Kind: "lg"}
	sam := &TV{Name: "sam", Kind: "samsung"}
	notKnown := "-not an app Rimokon knows on Android TV; add its package name to apps in config.toml"
	for _, c := range []struct {
		what string
		got  map[string]string
		want map[string]string
	}{
		{"an LG TV's list", rows([]string{"Netflix", "Shahid", "Prime Video", "Foo"}, lg, lgApps, true),
			map[string]string{"Netflix": "netflix", "Shahid": "net.mbc.shahid-lgapp", "Prime Video": "-not installed on the TV",
				"Foo": "-not installed on the TV"}},
		{"an LG TV never heard from", rows([]string{"Netflix", "Max", "Foo"}, lg, nil, false),
			map[string]string{"Netflix": "netflix", "Max": "Max", "Foo": "-the TV didn't answer, so its apps couldn't be checked"}},
		{"a Samsung TV's list", rows([]string{"Netflix", "Shahid", "Plex"}, sam,
			[]Listed{{"3201907018807", "Netflix"}, {"1234", "Shahid"}}, true),
			map[string]string{"Netflix": "3201907018807", "Shahid": "1234", "Plex": "-not installed on the TV"}},
		{"a Samsung TV that won't list", rows([]string{"Netflix", "Shahid", "3201234567890", "org.example.app"}, sam, nil, false),
			map[string]string{"Netflix": "Netflix", "Shahid": "-the TV didn't list its apps, and Rimokon doesn't know this one's ID",
				"3201234567890": "3201234567890", "org.example.app": "org.example.app"}},
		{"an ID given by itself", rows([]string{"11101200001"}, sam,
			[]Listed{{"3201907018807", "Netflix"}, {"11101200001", "Netflix"}}, true),
			map[string]string{"11101200001": "11101200001"}},
		{"an ID given by itself, unlisted", rows([]string{"11101200001", "Netflix"}, sam, nil, false),
			map[string]string{"11101200001": "11101200001", "Netflix": "-the same app as 11101200001"}},
		{"an Android TV", rows([]string{"Shahid", "com.example.app", "Foo", "Peacock", "3201234567890", "a.é"},
			&TV{Name: "bed", Kind: "androidtv"}, nil, true),
			map[string]string{"Shahid": "net.mbc.shahidTV", "com.example.app": "com.example.app", "a.é": "a.é",
				"Foo": notKnown, "Peacock": notKnown, "3201234567890": notKnown}},
		{"casting only", rows([]string{"Netflix"}, &TV{Name: "box", Kind: "dlna"}, nil, true),
			map[string]string{"Netflix": "-this TV is for casting only"}},
		{"HDMI-CEC", rows([]string{"Netflix", "com.example.app"}, &TV{Name: "desk", Kind: "cec"}, nil, true),
			map[string]string{"Netflix": "-HDMI-CEC can't open apps", "com.example.app": "-HDMI-CEC can't open apps"}},
		{"Google Cast", rows([]string{"Netflix"}, &TV{Name: "kitchen", Kind: "chromecast"}, nil, true),
			map[string]string{"Netflix": "-a Google Cast device can't open apps"}},
		{"no TV", rows([]string{"Netflix"}, nil, nil, true), map[string]string{"Netflix": "-no TV set up (rimokon setup)"}},
		{"a Roku's installed channels", rows([]string{"Netflix", "YouTube", "Other"}, &TV{Name: "den", Kind: "roku", MissingList: "the Roku didn't list its installed channels"}, []Listed{{"837", "YouTube"}}, true), map[string]string{"Netflix": "-not installed on the TV", "YouTube": "837", "Other": "-not installed on the TV"}},
		{"a Roku that won't list", rows([]string{"Netflix"}, &TV{Name: "den", Kind: "roku", MissingList: "the Roku didn't list its installed channels"}, nil, false), map[string]string{"Netflix": "-the Roku didn't list its installed channels"}},
		{"a kind Rimokon doesn't know", rows([]string{"Netflix"}, &TV{Name: "x", Kind: "toaster"}, nil, true),
			map[string]string{"Netflix": "-unknown kind of TV 'toaster'"}},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.what, c.got, c.want)
		}
	}
	// The JSON, to the key: the icon after available, the TV's title for an app Beam doesn't
	// know, and a second button for the same app taken back
	got := py.Dumps(Check([]string{"Netflix", "example", "com.example.tv"}, lg, []Listed{{"netflix", "Netflix"},
		{"com.example.tv", "Example Player"}}, false), false)
	want := `{"tv": "living", "kind": "lg", "checked": false, "apps": [{"name": "Netflix", "label": "Netflix", ` +
		`"id": "netflix", "available": true, "icon": "` + "\U000f0746" + `"}, {"name": "example", "label": "Example Player", ` +
		`"id": "com.example.tv", "available": true}, {"name": "com.example.tv", "label": "Example Player", "id": "", ` +
		`"available": false, "reason": "the same app as example"}]}`
	if got != want {
		t.Errorf("JSON:\n got %s\nwant %s", got, want)
	}
}

func TestScreenName(t *testing.T) {
	for id, want := range map[string][2]string{
		"youtube.leanback.v4": {"YouTube", ""}, "com.netflix.ninja": {"Netflix", ""}, "cdp-30": {"Plex", ""},
		"3201907018807": {"Netflix", ""}, "com.webos.app.livetv": {"Live TV", "liveTv"}, "com.webos.app.hdmi2": {"HDMI 2", ""},
		"HDMI_1": {"HDMI 1", ""}, "x.hdmiy.hdmi٣": {"HDMI ٣", ""}, "net.mbc.shahid-lgapp": {"Shahid", ""},
		"com.example.cool_player-webos": {"Cool player", ""}, "a.b-TV": {"B", ""}, "a.ßtrom": {"SStrom", ""},
		"HDMİ1": {"HDMI 1", ""}, "x.hdmı٣": {"HDMI ٣", ""},
		"example-androİd": {"Example", ""}, "example-androıd": {"Example", ""}, "ᾀros": {"ἈΙros", ""},
		" netflix ": {"Netflix", ""}, "com.": {"", ""}, "?": {"", ""}, "": {"", ""},
	} {
		if name, builtin := ScreenName(id); name != want[0] || builtin != want[1] {
			t.Errorf("ScreenName(%q) = %q, %q; want %q", id, name, builtin, want)
		}
	}
}

// The remotes: the Omarchy bar has a translation for every webOS screen that isn't an app,
// and neither it nor the Mac app keeps names of apps of its own (beam status says them). They
// ask beam apps again only once a TV that didn't list its apps answers, and a refresh asked
// for while one runs runs after it.
func TestTheRemotes(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	plugin := filepath.Join(root, ".config", "omarchy", "plugins", "eyad.rimokon")
	app := filepath.Join(root, "apps", "linux")
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			t.Skip("the remotes aren't beside this source (core/ alone)")
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, directory := range []string{plugin, app} {
		for _, lang := range []string{"en", "ar"} {
			var strs map[string]any
			if err := json.Unmarshal([]byte(read(filepath.Join(directory, "i18n", lang+".json"))), &strs); err != nil {
				t.Fatal(err)
			}
			for _, b := range BuiltIn {
				if _, ok := strs["service.app."+b[0]]; !ok {
					t.Errorf("%s %s: no service.app.%s", directory, lang, b[0])
				}
			}
		}
	}
	qml := read(filepath.Join(app, "Service.qml"))
	swift := read(filepath.Join(root, "macos", "Sources", "Beam", "Store.swift"))
	for _, text := range []string{qml, read(filepath.Join(plugin, "Service.qml")), swift} {
		if strings.Contains(text, "youtube.leanback.v4") || strings.Contains(text, "com.netflix.ninja") {
			t.Error("a remote has names of apps of its own")
		}
	}
	body := func(text, start, end string) string {
		i := strings.Index(text, start)
		if i < 0 {
			t.Fatalf("no %q", start)
		}
		j := strings.Index(text[i:], end)
		if j < 0 {
			t.Fatalf("no %q after %q", end, start)
		}
		return text[i : i+j]
	}
	qmlRefresh, swiftRefresh := body(qml, "function refreshApps", "\n  }"), body(swift, "func refreshApps", "\n    }\n")
	for _, c := range []struct{ text, in string }{
		{qmlRefresh, "!_appsChecked && tvReachable && !_appsMadeReachable"},
		{qmlRefresh, "appsProcess.madeReachable = tvReachable"},
		{qml, "root._appsMadeReachable = madeReachable"},
		{swiftRefresh, "!appsChecked && reachable && !appsMadeReachable"},
		{swiftRefresh, "appsMadeReachable = madeReachable"},
		{qmlRefresh, "if (appsProcess.running) { if (force) _appsForcePending = true; return }"},
		{body(qml, "id: appsProcess", "\n  }"), "if (again) Qt.callLater(function() { root.refreshApps(true) })"},
		{swiftRefresh, "guard !loadingApps else { if force { forcePending = true }; return }"},
		{swiftRefresh, "defer { if again { refreshApps(force: true) } }"},
	} {
		if !strings.Contains(c.text, c.in) {
			t.Errorf("a remote's refreshApps lacks %q", c.in)
		}
	}
}
