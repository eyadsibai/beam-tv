//go:build linux || darwin

package androidtv

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/apps"
)

// playStoreHint ends what beam says of an app the TV couldn't open by its package.
const playStoreHint = "; Android TV opens apps by package through the Play Store, so it has to be there and know the app"

// launches is cmd package query-activities as beam runs it, for the apps the launcher shows.
const launches = "cmd package query-activities --components -a android.intent.action.MAIN -c " +
	"android.intent.category.LEANBACK_LAUNCHER"

// monkey is how adb opens an app.
func monkey(pkg string) string {
	return "monkey -p " + pkg + " -c android.intent.category.LEANBACK_LAUNCHER 1"
}

// ---------- apps ----------

func TestApps_Known(t *testing.T) {
	h := newTV(t)
	h.Beam("app", "netflix").Want(0, "", "")
	h.Beam("app", "Prime Video").Want(0, "", "")
	h.Beam("tv", "launch", "plex").Want(0, "", "")
	h.wantLaunches(market+"com.netflix.ninja", market+"com.amazon.amazonvideo.livingroom", market+"com.plexapp.android")
	if app := h.state().App; app != "com.plexapp.android" {
		t.Errorf("the TV shows %s", app)
	}
}

func TestApps_APrefix(t *testing.T) {
	h := newTV(t)
	h.Beam("app", "jelly").Want(0, "", "")
	h.wantLaunches(market + "org.jellyfin.androidtv")
}

func TestApps_AnAmbiguousPrefix(t *testing.T) {
	// YouTube and YouTube Music
	h := newTV(t)
	h.Beam("app", "you").Want(1, "", errf("no app called 'you' that Rimokon knows; give its package name (e.g. "+
		"com.example.app; see: rimokon -t living tv apps), or set up network debugging (rimokon -t living tv adb setup) "+
		"so any installed app opens by name"))
	h.wantLaunches()
}

func TestApps_APackageOrALink(t *testing.T) {
	h := newTV(t)
	h.Beam("app", "com.example.app").Want(0, "", "")
	h.Beam("app", tokenLink).Want(0, "", "")
	h.wantLaunches(market+"com.example.app", tokenLink)
}

func TestApps_Usage(t *testing.T) {
	h := newTV(t)
	h.Beam("app").Want(1, "", errf("usage: rimokon tv app <name|package|url>   (see: rimokon tv apps)"))
}

func TestApps_Refused(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"refuse_link": 1})
	h.Beam("app", "netflix").Want(1, "", errf("the TV couldn't open com.netflix.ninja"+playStoreHint))
	h.Beam("app", "com.example.app").Want(1, "", errf("the TV couldn't open com.example.app"+playStoreHint))
}

func TestApps_WithADBAKnownAppStillGoesThroughTheRemote(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("app", "jellyfin").Want(0, "", "")
	h.wantLaunches(market + "org.jellyfin.androidtv")
	h.wantADB()
}

func TestApps_WithADBAnyInstalledAppByName(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"components": fixture("adb/query-activities.txt")})
	h.Beam("app", "settings").Want(0, "", "")
	h.wantLaunches()
	h.wantADB(append(h.connectCalls(), h.shell(launches), h.shell(monkey("com.android.tv.settings")))...)
}

func TestApps_WithADBAnAmbiguousName(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"components": "com.a.player/.Main\norg.b.player/.Main\n"})
	h.Beam("app", "play").Want(1, "", errf("'play' could be com.a.player, org.b.player; give the package name"))
	h.wantLaunches()
}

func TestApps_WithADBNotInstalled(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"components": fixture("adb/query-activities.txt")})
	h.Beam("app", "nothing").Want(1, "", errf("no app called 'nothing' is installed on the TV (see: rimokon -t living tv apps)"))
	h.wantLaunches()
}

func TestApps_WithADBARefusedPackageOpensOverADB(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.sim.Set(to{"refuse_link": 1})
	h.Beam("app", "com.example.app").Want(0, "", "")
	h.wantLaunches(market + "com.example.app")
	h.wantADB(append(h.connectCalls(), h.shell(monkey("com.example.app")))...)
}

func TestApps_WithADBARefusedPackageADBCantOpenEither(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"monkey": "** No activities found to run, monkey aborted."})
	h.sim.Set(to{"refuse_link": 1})
	h.Beam("app", "com.example.app").Want(1, "", errf("the TV couldn't open com.example.app"+playStoreHint))
}

func TestApps_ListWithoutADB(t *testing.T) {
	h := newTV(t)
	var table strings.Builder
	for _, a := range apps.Known("androidtv") {
		fmt.Fprintf(&table, "%-14s %s\n", a.Label, a.AndroidTV)
	}
	note := "(the apps Rimokon knows by name; with network debugging it lists what's installed: rimokon -t living tv adb setup)\n"
	h.Beam("apps", "--all").Want(0, table.String(), note)
	h.Beam("tv", "apps").Want(0, table.String(), note)
	h.Beam("apps", "--all", "--json").Want(1, "", needsADB("listing the installed apps"))
	h.Beam("tv", "apps", "--json").Want(1, "", needsADB("listing the installed apps"))
	h.Beam("tv", "apps", "--other").Want(1, "", errf("usage: rimokon tv apps [--json]"))
}

func TestApps_ListWithADB(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"components": fixture("adb/query-activities.txt")})
	h.Beam("apps", "--all").Want(0, "Jellyfin                 org.jellyfin.androidtv\n"+
		"Netflix                  com.netflix.ninja\n"+
		"Plex                     com.plexapp.android\n"+
		"Settings                 com.android.tv.settings\n"+
		"YouTube                  com.google.android.youtube.tv\n", "")
	listed := []obj{{{"id", "com.google.android.youtube.tv"}, {"name", "YouTube"}},
		{{"id", "com.netflix.ninja"}, {"name", "Netflix"}}, {{"id", "com.plexapp.android"}, {"name", "Plex"}},
		{{"id", "com.android.tv.settings"}, {"name", "Settings"}},
		{{"id", "org.jellyfin.androidtv"}, {"name", "Jellyfin"}}}
	h.Beam("tv", "apps", "--json").Want(0, compact(listed)+"\n", "")
	var titled []obj
	for _, a := range listed {
		titled = append(titled, obj{a[0], {"title", a[1].v}})
	}
	h.Beam("apps", "--all", "--json").Want(0, jq(titled), "")
}

func TestApps_ListWithADBBeforeAndroid9(t *testing.T) {
	// No --components: the apps installed beside the system's
	h := newTV(t)
	h.withADB(map[string]string{"packages": "package:com.example.one\npackage:org.example.two\n"})
	h.Beam("tv", "apps").Want(0, "One                      com.example.one\nTwo                      org.example.two\n", "")
}

// ---------- what the TV's remote service lacks ----------

// What androidtvremote2 said of a TV whose remote service lacks a feature, word for word.
const (
	storage = " Try clearing the storage of the Android TV Remote Service system app. On the Android TV device, go to " +
		"Settings > Apps > See all apps > Show system apps. Then, select Android TV Remote Service > Storage > " +
		"Clear data/storage."
	noKeysSaid  = "the TV reported an error: Device doesn't support sending keys." + storage
	noLinksSaid = "the TV reported an error: Device doesn't support sending app links." + storage
)

func TestUnsupported_NoKeys(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"features": features &^ 0x2})
	h.Beam("key", "up").Want(0, "", errf("%s", noKeysSaid))
	h.Beam("vol").Want(0, "25\n", errf("%s", noKeysSaid))
	h.Beam("on").Want(0, "on\n", errf("%s", noKeysSaid))
}

func TestUnsupported_NoAppLinks(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"features": features &^ 0x200})
	h.Beam("key", "up").Want(0, "", errf("%s", noLinksSaid))
	// A launch starts afresh: what the TV said before it isn't about it
	h.Beam("app", "netflix").Want(0, "", "")
	h.Beam("youtube", "dQw4w9WgXcQ").Want(0, "", "")
}

func TestUnsupported_Neither(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"features": features &^ 0x202})
	h.Beam("status").Want(0, status, errf("%s", noKeysSaid)+errf("%s", noLinksSaid))
}

// ---------- links and YouTube ----------

func TestLinks_Open(t *testing.T) {
	h := newTV(t)
	h.Beam("open", tokenLink).Want(0, "", "")
	h.wantLaunches(tokenLink)
}

func TestLinks_OpenStdin(t *testing.T) {
	h := newTV(t)
	h.input(tokenLink+"\n").Beam("open", "--stdin").Want(0, "", "")
	h.wantLaunches(tokenLink)
}

func TestLinks_OpenUsage(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "open").Want(1, "", errf("usage: rimokon tv open <url> | --stdin"))
}

func TestLinks_ARefusedLinkIsNeverQuoted(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"refuse_link": 1})
	h.Beam("open", tokenLink).Want(1, "", errf("the TV couldn't open the link"))
}

func TestLinks_YouTube(t *testing.T) {
	h := newTV(t)
	h.Beam("youtube", "dQw4w9WgXcQ").Want(0, "", "")
	h.Beam("youtube", "https://youtu.be/dQw4w9WgXcQ?t=42").Want(0, "", "")
	h.input("https://www.youtube.com/watch?v=dQw4w9WgXcQ\n").Beam("youtube", "--stdin").Want(0, "", "")
	h.wantLaunches("https://www.youtube.com/watch?v=dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ")
}

func TestLinks_YouTubeBadLink(t *testing.T) {
	h := newTV(t)
	h.Beam("youtube", "notalink!!").Want(1, "", errf("can't find a YouTube video id in the link"))
	h.wantLaunches()
}

func TestLinks_YouTubeRefused(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"refuse_link": 1})
	h.Beam("youtube", "dQw4w9WgXcQ").Want(1, "", errf("the TV couldn't open the YouTube link"))
}

// ---------- typing ----------

// edit is text the TV got, where its cursor was put, and insert.
type edit struct {
	text              string
	start, end, insrt int
}

func (h *home) edits() []edit {
	got := []edit{}
	for _, e := range h.state().Edits {
		got = append(got, edit{e.Text, e.Start, e.End, e.Insert})
	}
	return got
}

func (h *home) wantEdits(want ...edit) {
	h.t.Helper()
	if want == nil {
		want = []edit{}
	}
	if got := h.edits(); fmt.Sprint(got) != fmt.Sprint(want) {
		h.t.Errorf("the TV got the text %+v, want %+v", got, want)
	}
}

func TestTyping(t *testing.T) {
	h := newTV(t)
	h.Beam("type", "hello", "wörld").Want(0, "", "")
	h.wantEdits(edit{"hello wörld", 11, 11, 1})
	h.wantKeys()
}

func TestTyping_Enter(t *testing.T) {
	h := newTV(t)
	h.Beam("type", "--enter", "hi").Want(0, "", "")
	h.wantEdits(edit{"hi", 2, 2, 1})
	h.wantKeys("DPAD_CENTER")
}

func TestTyping_Stdin(t *testing.T) {
	// As it came, spaces and all, without its line ending
	h := newTV(t)
	h.input("  two  spaces \n").Beam("type", "--stdin").Want(0, "", "")
	h.wantEdits(edit{"  two  spaces ", 14, 14, 1})
}

func TestTyping_LiteralHelpFlag(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "type", "--", "--help", "--enter").Want(0, "", "")
	h.wantEdits(edit{"--help --enter", 14, 14, 1})
	h.wantKeys()
}

func TestTyping_Usage(t *testing.T) {
	h := newTV(t)
	h.Beam("type").Want(1, "", errf("usage: rimokon tv type [--enter] [--adb] <text> | --stdin"))
}

func TestTyping_TheCountersFollowTheTV(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"ime_field": true})
	h.Beam("type", "x").Want(0, "", "")
	st := h.state()
	if len(st.Edits) != 1 || st.Edits[0].FieldCounter != 1 || st.Edits[0].ImeCounter != st.IMECounter {
		t.Errorf("the TV got %+v, want one edit with field counter 1 and the IME counter the TV said (%d)",
			st.Edits, st.IMECounter)
	}
}

func TestTyping_ADBWithoutADB(t *testing.T) {
	h := newTV(t)
	h.Beam("type", "--adb", "hello").Want(1, "", needsADB("typing with --adb"))
	h.wantEdits()
}

func TestTyping_ADBTakesASCIIOnly(t *testing.T) {
	h := newTV(t)
	h.Beam("type", "--adb", "héllo").Want(1, "", errf("typing over adb takes plain ASCII letters, digits and "+
		"punctuation only"))
}

func TestTyping_ADB(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("type", "--adb", "hello there").Want(0, "", "")
	h.wantEdits()
	h.wantADB(append(h.connectCalls(), h.shell("input text hello%sthere"))...)
}

func TestTyping_WithADBAndNoFieldTheTVAnnounced(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("type", "50%s off").Want(0, "", "")
	h.wantADB(append(h.connectCalls(), h.shell("input text 50%"), h.shell("input text s%soff"))...)
}

func TestTyping_WithADBAndAFieldTheTVAnnounced(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.sim.Set(to{"ime_field": true})
	h.Beam("type", "hello").Want(0, "", "")
	h.wantEdits(edit{"hello", 5, 5, 1})
	h.wantADB()
}

func TestTyping_WithADBTextADBCantType(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("type", "héllo").Want(0, "", "")
	h.wantEdits(edit{"héllo", 5, 5, 1})
	h.wantADB()
}

func TestApps_ExplicitPackageIsNotAKnownName(t *testing.T) {
	h := newTV(t)
	// The dotted name is a valid package, even though removing punctuation
	// would make it the title of an app in Beam's catalogue.
	h.Beam("tv", "app", "Prime.Video").Want(0, "", "")
	h.wantLaunches(market + "Prime.Video")
	if s := h.state(); s.App != "Prime.Video" {
		t.Errorf("opened %q instead of the explicit package", s.App)
	}
	h.Beam("app", "Prime Video").Want(0, "", "")
	h.Beam("app", "Prime V").Want(0, "", "")
	h.Beam("app", "Tube Music").Want(0, "", "")
	h.Beam("app", "spotify:").Want(0, "", "")
	h.wantLaunches(market+"Prime.Video", market+"com.amazon.amazonvideo.livingroom", market+"com.amazon.amazonvideo.livingroom", market+"com.google.android.youtube.tvmusic", "spotify:")
}

func TestApps_CloseExplicitPackageIsNotAKnownName(t *testing.T) {
	h := newTV(t)
	h.withADB(nil)
	h.Beam("tv", "close", "Prime.Video").Want(0, "closed Prime.Video\n", "")
	h.wantADB(append(h.connectCalls(), h.shell("am force-stop Prime.Video"))...)
}
