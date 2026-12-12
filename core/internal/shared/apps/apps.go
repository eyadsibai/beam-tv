// Package apps is the apps Beam knows by name, and their IDs on each kind of TV: the Go
// copy of tvapps.py's CATALOG, which apps_test.go holds equal to it. A driver resolves an
// app the user names with Find and the IDs its kind has (Samsung's known-ID fallback, say).
//
// Change an app in both places; the test says which differs.
package apps

import (
	"strings"
	"unicode"
)

// App is one app: the name people know, other names they type, and its ID on each kind
// of TV (tvapps.App).
type App struct {
	Label   string
	Aliases []string
	// LG are webOS app IDs the TV reports. LG TVs list what's installed, so these only
	// help match a listed app and name the one on screen.
	LG []string
	// Samsung are Tizen app IDs, newest first (IDs changed around 2020; try each).
	Samsung []string
	// AndroidTV is the Android package.
	AndroidTV string
	// Icon is a Nerd Font glyph for the Omarchy remote's button ("" for none).
	Icon string
}

// Names are the app's label, then its other names.
func (a *App) Names() []string { return append([]string{a.Label}, a.Aliases...) }

// IDs are the app's IDs on a kind of TV, nil when it has none: samsung's, androidtv's,
// and for any other kind LG's (as tvapps.known does).
func (a *App) IDs(kind string) []string {
	switch kind {
	case "samsung":
		return a.Samsung
	case "androidtv":
		if a.AndroidTV == "" {
			return nil
		}
		return []string{a.AndroidTV}
	}
	return a.LG
}

// Catalog is every app Beam knows, in tvapps.py's order. Samsung IDs: the community list
// samsungtvws publishes (github.com/xchwarze/samsung-tv-ws-api, APPLICATIONS.md); Android
// packages: each one's Google Play page.
var Catalog = []App{
	{Label: "Netflix", LG: []string{"netflix"}, Samsung: []string{"3201907018807", "11101200001"}, AndroidTV: "com.netflix.ninja", Icon: "\U000f0746"},
	{Label: "YouTube", LG: []string{"youtube.leanback.v4"}, Samsung: []string{"111299001912"}, AndroidTV: "com.google.android.youtube.tv", Icon: "\U000f05c3"},
	{Label: "Prime Video", Aliases: []string{"Prime", "Amazon Prime", "Amazon Prime Video"}, LG: []string{"amazon"}, Samsung: []string{"3201910019365", "3201512006785"}, AndroidTV: "com.amazon.amazonvideo.livingroom", Icon: "\uf270"},
	{Label: "Plex", LG: []string{"cdp-30", "plex"}, Samsung: []string{"3201512006963"}, AndroidTV: "com.plexapp.android", Icon: "\U000f06ba"},
	{Label: "Shahid", Aliases: []string{"MBC Shahid"}, LG: []string{"net.mbc.shahid-lgapp", "shahid"}, AndroidTV: "net.mbc.shahidTV", Icon: "\U000f057c"},
	{Label: "OSN+", Aliases: []string{"OSN", "OSN Plus"}, AndroidTV: "com.osn.go"},
	{Label: "Disney+", Aliases: []string{"Disney", "Disney Plus"}, LG: []string{"com.disney.disneyplus-prod"}, Samsung: []string{"3202204027038", "3202009021709", "3201901017640"}, AndroidTV: "com.disney.disneyplus"},
	{Label: "Max", Aliases: []string{"HBO Max"}, Samsung: []string{"3202301029760"}, AndroidTV: "com.wbd.stream"},
	{Label: "Apple TV", Aliases: []string{"Apple TV+"}, LG: []string{"com.apple.appletv"}, Samsung: []string{"3201807016597"}, AndroidTV: "com.apple.atve.androidtv.appletv"},
	{Label: "Crunchyroll", AndroidTV: "com.crunchyroll.crunchyroid"},
	{Label: "Paramount+", Aliases: []string{"Paramount", "Paramount Plus"}, Samsung: []string{"3202110025305", "3201710014981"}, AndroidTV: "com.cbs.ott"},
	{Label: "Hulu", Samsung: []string{"3201601007625"}, AndroidTV: "com.hulu.livingroomplus"},
	{Label: "Peacock", Aliases: []string{"Peacock TV"}, Samsung: []string{"3202006020991"}},
	{Label: "DAZN", Samsung: []string{"3201806016390"}, AndroidTV: "com.dazn"},
	{Label: "Pluto TV", Aliases: []string{"Pluto"}, Samsung: []string{"3201808016802"}, AndroidTV: "tv.pluto.android"},
	{Label: "MUBI", AndroidTV: "com.mubi"},
	{Label: "Twitch", Samsung: []string{"3202203026841"}, AndroidTV: "tv.twitch.android.app"},
	{Label: "Spotify", LG: []string{"spotify-beehive"}, Samsung: []string{"3201606009684"}, AndroidTV: "com.spotify.tv.android"},
	{Label: "Anghami", AndroidTV: "com.anghami"},
	{Label: "YouTube Music", AndroidTV: "com.google.android.youtube.tvmusic"},
	{Label: "Apple Music", Samsung: []string{"3201908019041"}},
	{Label: "Jellyfin", AndroidTV: "org.jellyfin.androidtv"},
	{Label: "Emby", Samsung: []string{"3201606009872"}},
	{Label: "Kodi", AndroidTV: "org.xbmc.kodi"},
	{Label: "VLC", AndroidTV: "org.videolan.vlc"},
	{Label: "Moonlight", LG: []string{"com.limelight.webos"}, AndroidTV: "com.limelight"},
	{Label: "Steam Link", Samsung: []string{"3201702011851"}},
	{Label: "Internet", Aliases: []string{"Browser", "Internet (browser)"}, Samsung: []string{"org.tizen.browser"}},
}

// Norm is what's compared when matching names (tvapps.norm): the text case-folded as
// Python's str.casefold does it (casefold.go: ß to ss, ﬁ to fi, ı kept), then only its
// letters and digits (any script), and +.
func Norm(text string) string {
	var b strings.Builder
	keep := func(r rune) {
		if r == '+' || unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	for _, r := range text {
		f, ok := casefold[r]
		if !ok {
			keep(r)
			continue
		}
		for _, r := range f {
			keep(r)
		}
	}
	return b.String()
}

// Find is the app called name (its label or another name, any case or spacing), else
// the one with name as one of its IDs; nil when Beam doesn't know it (tvapps.find).
func Find(name string) *App {
	want := Norm(name)
	if want == "" {
		return nil
	}
	for i := range Catalog {
		for _, n := range Catalog[i].Names() {
			if Norm(n) == want {
				return &Catalog[i]
			}
		}
	}
	for i := range Catalog {
		a := &Catalog[i]
		if contains(a.LG, name) || contains(a.Samsung, name) || a.AndroidTV == name {
			return a
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Known are the apps with an ID on a kind of TV (any kind but samsung and androidtv
// being LG), in the catalog's order (tvapps.known, whose dict keeps that order).
func Known(kind string) []*App {
	var out []*App
	for i := range Catalog {
		if len(Catalog[i].IDs(kind)) > 0 {
			out = append(out, &Catalog[i])
		}
	}
	return out
}
