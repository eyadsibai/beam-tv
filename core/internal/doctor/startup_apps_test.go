package doctor

import (
	"slices"
	"testing"
)

// A startup volume counts only for the app's ID on that TV, so doctor names the ones that never
// will: a known app by another ID or its name, and what looks misspelt (#752).
func TestDoctorNamesStartupAppsThatDontCount(t *testing.T) {
	l := newLab(t, `default="living"
[tv.living]
kind="lg"
host="127.0.0.1"
[tv.old]
host="127.0.0.5"
[tv.bedroom]
kind="androidtv"
host="127.0.0.2"
[tv.den]
kind="samsung"
host="127.0.0.3"
[tv.stick]
kind="dlna"
host="127.0.0.4"
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
app_startup={netflix=20, netflixx=20, "com.example.mine"=20, YouTube=20, jellyfin=20, "org.jellyfin.webos"=20, "com.netflix.ninja"=20, pong=20}
[volume_limits.tv.old]
app_startup={Netflix=20}
[volume_limits.tv.bedroom]
app_startup={"com.netflix.ninja"=20, netflix=20, "com.netflix.ninjaa"=20, "com.example.mine"=20}
[volume_limits.tv.den]
app_startup={"11101200001"=20, netflix=20, "3201907018808"=20, spotfy=20}
[volume_limits.tv.stick]
app_startup={netflixx=20}
[volume_limits.tv.gone]
quiet_hours=[]
app_startup={netflixx=20}
`)
	var report Report
	l.checkConfig(&report)
	var got []string
	for _, c := range report.Checks {
		if c.Title != "volume limits" {
			continue
		}
		if c.Status != Warn {
			t.Errorf("%+v", c)
		}
		got = append(got, c.Detail+" -> "+c.Fix)
	}
	at := func(tv, app string) string {
		return "app_startup in [volume_limits.tv." + tv + "] names '" + app + "', "
	}
	want := []string{
		"[volume_limits.tv.gone] names an unknown TV; this limit is not applied -> use a name from rimokon tvs",
		at("living", "YouTube") + "but YouTube is youtube.leanback.v4 on this TV; this volume is not applied -> use youtube.leanback.v4 there",
		at("living", "com.netflix.ninja") + "but Netflix is netflix on this TV; this volume is not applied -> use netflix there",
		at("living", "netflixx") + "an app Rimokon doesn't know -> did you mean netflix? rimokon -t living apps --all lists the IDs",
		at("old", "Netflix") + "but Netflix is netflix on this TV; this volume is not applied -> use netflix there",
		at("bedroom", "com.netflix.ninjaa") + "an app Rimokon doesn't know -> did you mean com.netflix.ninja? rimokon -t bedroom apps --all lists the IDs",
		at("bedroom", "netflix") + "but Netflix is com.netflix.ninja on this TV; this volume is not applied -> use com.netflix.ninja there",
		at("den", "netflix") + "but Netflix is 3201907018807 or 11101200001 on this TV; this volume is not applied -> use 3201907018807 or 11101200001 there",
		at("den", "spotfy") + "an app Rimokon doesn't know -> did you mean 3201606009684? rimokon -t den apps --all lists the IDs",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:")
		for _, g := range got {
			t.Errorf("  %s", g)
		}
	}
}

func TestNearly(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"netflixx", "netflix", true}, {"netflx", "netflix", true}, {"nerflix", "netflix", true}, {"netfilx", "netflix", true},
		{"netfilxx", "netflix", false},                    // two, in seven letters
		{"flex", "plex", false}, {"plexx", "plex", false}, // too short to tell
		{"crunchyrol", "crunchyroll", true}, {"crunchirol", "crunchyroll", true}, {"crnchirol", "crunchyroll", false},
		{"youtube", "netflix", false}, {"", "netflix", false}, {"شاهدد", "شاهد", false}, {"الجزيرةة", "الجزيرة", true},
	} {
		if got := nearly([]rune(c.a), []rune(c.b)); got != c.want {
			t.Errorf("%s, %s: %v", c.a, c.b, got)
		}
		if got := nearly([]rune(c.b), []rune(c.a)); got != c.want {
			t.Errorf("%s, %s: %v", c.b, c.a, got)
		}
	}
}
