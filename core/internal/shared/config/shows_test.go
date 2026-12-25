package config

import (
	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
	"os"
	"strings"
	"testing"
)

func TestShowEditsPreserveNeighboursAndRefuseUnsafeChanges(t *testing.T) {
	tomlHome(t)
	const other = "# saved by hand\napps = ['Prime Video']\n[tv.den]\nkind = 'lg' # keep\nhost = '127.0.0.1'\n"
	write(t, ConfigFile(), other)
	a := shows.Title{Service: "Netflix", ID: "series:12345678"}
	if err := AddShow("film", a); err != nil {
		t.Fatal(err)
	}
	b := shows.Title{Service: "YouTube", ID: "dQw4w9WgXcQ"}
	if err := AddShow("movie_night", b); err != nil {
		t.Fatal(err)
	}
	if err := AddShow("film", b); err == nil {
		t.Fatal("replaced an existing name")
	}
	if err := AddShow("tv.den", a); err == nil {
		t.Fatal("a name escaped its table")
	}
	if err := AddShow("bad", shows.Title{Service: "Netflix", ID: "123?token=raw"}); err == nil {
		t.Fatal("private setting accepted")
	}
	cfg, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := Show(cfg, "film"); !ok || v != a {
		t.Fatal("did not read back a valid typed ID", v)
	}
	raw, err := os.ReadFile(ConfigFile())
	if err != nil || !strings.HasPrefix(string(raw), other) || !strings.Contains(string(raw), "[show.film]") || strings.Contains(string(raw), "token") {
		t.Fatalf("wrong settings: %q", raw)
	}
	if err := RemoveShow("film"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveShow("film"); err == nil {
		t.Fatal("removed a missing title")
	}
	cfg, err = Settings()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Show(cfg, "film"); ok {
		t.Error("forgotten show returned")
	}
	if v, ok := Show(cfg, "movie_night"); !ok || v != b {
		t.Error("removed a neighbour")
	}
	raw, _ = os.ReadFile(ConfigFile())
	if !strings.HasPrefix(string(raw), other) || strings.Contains(string(raw), "[show.film]") {
		t.Errorf("stale table or lost comments: %q", raw)
	}
}
func TestInvalidShowInTOMLCannotBecomeALink(t *testing.T) {
	tomlHome(t)
	for _, body := range []string{"service='Netflix'\nid='123?key=private'", "service='Netflix'\nid='https://evil.test/'", "service='YouTube'\nid='--anything'", "service='Netflix'", "service='Netflix'\nid='23'\nuri='private'"} {
		if _, err := parseTOML("config.toml", "[show.name]\n"+body+"\n"); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unsafe table: %v", err)
		}
	}
}

func TestShowNameRoundTripsArabicAndEnglishWithoutChangingOtherNames(t *testing.T) {
	tomlHome(t)
	const key = "سهرة_العائلة"
	want := shows.Title{Service: "Netflix", ID: "movie:81411100"}
	if IsName(key) {
		t.Fatal("button rules leaked into TV or speaker selectors")
	}
	if err := AddShow(key, want); err != nil {
		t.Fatal(err)
	}
	settings, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := Show(settings, key); !ok || got != want {
		t.Fatalf("read Arabic button: %+v %v", got, ok)
	}
	for _, bad := range []string{".", "-h", "a\nb", "أ.ب", "a\u202eb", strings.Repeat("ق", 65)} {
		if err := AddShow(bad, want); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if err := RemoveShow(key); err != nil {
		t.Fatal(err)
	}
	settings, err = Settings()
	if err != nil || len(ShowNames(settings)) != 0 {
		t.Fatalf("remove did not round-trip: %v", err)
	}
}
