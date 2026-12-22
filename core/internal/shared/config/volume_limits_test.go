package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

const volumeLimitsExample = `
[volume_limits]
timezone = "America/New_York"

[volume_limits.tv.den]
quiet_hours = [
    {from = "23:00", to = "07:00", max = 25},
    {from = "01:00", to = "03:30", max = 15},
]
app_startup = {"app.id" = 20}

[volume_limits.speaker.arc]
quiet_hours = [{from = "23:00", to = "07:00", max = 10}]
`

func TestVolumeLimitsSurviveSettingsSnapshot(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), volumeLimitsExample)
	snapshot, err := ReadDispatchSettings()
	if err != nil {
		t.Fatal(err)
	}
	limits := snapshot.Values.Copy().VolumeLimits()
	at := func(instant string, max int, active bool) {
		t.Helper()
		when, err := time.Parse(time.RFC3339, instant)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := limits.Cap("tv", "den", when)
		if got != max || ok != active {
			t.Errorf("cap at %s = %d, %t, want %d, %t", instant, got, ok, max, active)
		}
	}
	// Half-open overnight periods with the lower cap taking priority.
	at("2026-01-01T22:59:00-05:00", 0, false)
	at("2026-01-01T23:00:00-05:00", 25, true)
	at("2026-01-02T01:00:00-05:00", 15, true)
	at("2026-01-02T03:30:00-05:00", 25, true)
	at("2026-01-02T07:00:00-05:00", 0, false)
	// On the spring-forward day, 03:00 exists even though 02:00 doesn't.
	at("2026-03-08T07:00:00Z", 15, true)
	// Both occurrences of 01:00 on the fall-back day share the same cap.
	at("2026-11-01T05:00:00Z", 15, true)
	at("2026-11-01T06:00:00Z", 15, true)
	when := time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC)
	if got, ok := limits.Cap("speaker", "arc", when); !ok || got != 10 {
		t.Errorf("speaker cap = %d, %t", got, ok)
	}
	if got, ok := limits.Startup("den", "app.id"); !ok || got != 20 {
		t.Errorf("startup level = %d, %t", got, ok)
	}
	if _, ok := limits.Startup("den", "other"); ok {
		t.Fatal("unnamed app has a startup level")
	}
	if _, ok := limits.Cap("tv", "other", when); ok {
		t.Fatal("unnamed TV has a cap")
	}
	for _, key := range snapshot.Environment.Keys() {
		if strings.Contains(strings.ToLower(key), "volume_limits") {
			t.Fatal("typed policy projected into process environment")
		}
	}
}

func TestVolumeLimitsInvalidSettings(t *testing.T) {
	for _, test := range []struct{ name, text, field string }{
		{"missing zone", "[volume_limits.tv.den]\nquiet_hours=[]", "volume_limits.timezone"},
		{"invalid zone", "[volume_limits]\ntimezone='invalid/zone'", "volume_limits.timezone"},
		{"local zone", "[volume_limits]\ntimezone='Local'", "volume_limits.timezone"},
		{"unknown key", "[volume_limits]\ntimezone='UTC'\nextra=1", "volume_limits.extra"},
		{"wrong target type", "[volume_limits]\ntimezone='UTC'\ntv='den'", "volume_limits.tv"},
		{"unknown output", "[volume_limits]\ntimezone='UTC'\n[volume_limits.room.den]\nquiet_hours=[]", "volume_limits.room"},
		{"bad name", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.DEN]\nquiet_hours=[]", "volume_limits.tv.DEN"},
		{"wrong window type", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=true", "volume_limits.tv.den.quiet_hours"},
		{"unknown window field", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='01:00',to='02:00',max=25,cap=20}]", "volume_limits.tv.den.quiet_hours"},
		{"missing window field", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='01:00',max=25}]", "volume_limits.tv.den.quiet_hours"},
		{"bad time", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='24:00',to='01:00',max=25}]", "volume_limits.tv.den.quiet_hours"},
		{"non-padded time", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='1:00',to='02:00',max=25}]", "volume_limits.tv.den.quiet_hours"},
		{"equal endpoints", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='01:00',to='01:00',max=25}]", "volume_limits.tv.den.quiet_hours"},
		{"too high", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='01:00',to='02:00',max=101}]", "volume_limits.tv.den.quiet_hours"},
		{"below zero", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='01:00',to='02:00',max=-1}]", "volume_limits.tv.den.quiet_hours"},
		{"float", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\nquiet_hours=[{from='01:00',to='02:00',max=25.0}]", "volume_limits.tv.den.quiet_hours"},
		{"bad startup", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\napp_startup={'app'=101}", "volume_limits.tv.den.app_startup"},
		{"empty app", "[volume_limits]\ntimezone='UTC'\n[volume_limits.tv.den]\napp_startup={''=25}", "volume_limits.tv.den.app_startup"},
		{"speaker startup", "[volume_limits]\ntimezone='UTC'\n[volume_limits.speaker.arc]\napp_startup={'app'=25}", "volume_limits.speaker.arc.app_startup"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseTOML("config.toml", test.text)
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("got %v; want invalid setting %s", err, test.field)
			}
		})
	}
}

func TestVolumeLimitsOptional(t *testing.T) {
	settings, err := parseTOML("config.toml", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := settings.VolumeLimits().Cap("tv", "den", time.Now()); ok {
		t.Fatal("no rules should mean no cap")
	}
	if _, ok := settings.VolumeLimits().Startup("den", "app"); ok {
		t.Fatal("no rules should mean no startup level")
	}
}

func TestVolumeLimitsFreshEncodingPreservesPolicy(t *testing.T) {
	settings, err := parseTOML("config.toml", volumeLimitsExample)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodeSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	copy, err := parseTOML("config.toml", encoded)
	if err != nil {
		t.Fatal(err)
	}
	p := copy.VolumeLimits()
	when := time.Date(2026, 1, 1, 6, 0, 0, 0, time.UTC)
	if got, ok := p.Cap("tv", "den", when); !ok || got != 15 {
		t.Fatalf("encoded cap=%d,%t", got, ok)
	}
	if got, ok := p.Startup("den", "app.id"); !ok || got != 20 {
		t.Fatalf("encoded startup=%d,%t", got, ok)
	}
}

func TestVolumeLimitsSettingsEditsPreserveRules(t *testing.T) {
	tomlHome(t)
	before := "default='den' # room\n[tv.den]\nkind='lg'\nhost='127.0.0.1'\n[tv.other]\nkind='lg'\nhost='127.0.0.2'\n# personal volume rules\n" + volumeLimitsExample
	write(t, ConfigFile(), before)
	if _, err := UseTV("other"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(before, "default='den'", "default='other'", 1)
	if string(got) != want {
		t.Fatal("changing the selected room changed volume limit text")
	}
}
