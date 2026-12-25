package caster

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/places"
)

func TestHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "positions.json")
	say := func(args ...string) string {
		t.Helper()
		var out strings.Builder
		if err := history(dir, args, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := say(); got != "Nothing has been cast yet.\n" {
		t.Error(got)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Error("looking left", left)
	}

	film := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	at := time.Date(2026, 12, 25, 3, 0, 0, 0, time.Local)
	put := func(src string, p places.Place) {
		t.Helper()
		at = at.Add(time.Minute)
		if err := (&places.Store{Path: path, Now: func() time.Time { return at }}).Save(src, p); err != nil {
			t.Fatal(err)
		}
	}
	here, other := film("a \x1b[31mfilm.mkv"), film("replaced.mkv")
	put(here, places.Place{Pos: 2470, Length: 5525, Media: places.FileMedia(here)})
	put(other, places.Place{Pos: 100, Length: 600, Media: places.Media{Size: 9, Time: 9}})
	put(filepath.Join(dir, "gone.mkv"), places.Place{Pos: 90})
	put("https://user:hunter2@example.com/v?token=s3cret", places.Place{Length: 600, Watched: true, Title: "A talk"})
	put("https://example.com/watch?token=s3cret", places.Place{Pos: 60, Length: 600, Title: "s3cret at https://example.com"})
	put("library:films:12", places.Place{Pos: 300, Length: 600, Title: "Arrival (2016)", Media: places.Media{Server: "id1"}})
	put("library:films:13", places.Place{Pos: 300, Length: 600})
	put(film("song.flac"), places.Place{Length: 200, Watched: true})
	got := say()
	want := []string{
		"2026-12-25 03:08  played  song.flac",
		"2026-12-25 03:07  5:00 of 10:00  Library video",
		"2026-12-25 03:06  5:00 of 10:00  Arrival (2016)",
		"2026-12-25 03:05  1:00 of 10:00  Online video",
		"2026-12-25 03:04  watched  A talk",
		"2026-12-25 03:03  1:30 (the file is gone)  gone.mkv",
		"2026-12-25 03:02  1:40 of 10:00 (another file is there now)  replaced.mkv",
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 8 || strings.Join(lines[:7], "\n") != strings.Join(want, "\n") ||
		!strings.HasPrefix(lines[7], "2026-12-25 03:01  41:10 of 1:32:05  a ") || !strings.HasSuffix(lines[7], "film.mkv") {
		t.Errorf("it says\n%s", got)
	}
	for _, private := range []string{dir, "s3cret", "hunter2", "example.com", "library:", "\x1b"} {
		if strings.Contains(got, private) {
			t.Errorf("it tells %q", private)
		}
	}

	if got := say("--clear"); !strings.Contains(got, "empty") || !strings.Contains(got, "saved again") {
		t.Error(got)
	}
	if got := say(); got != "Nothing has been cast yet.\n" {
		t.Error(got)
	}
	if err := history(dir, []string{"--clear", "x"}, os.Stdout); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
		t.Error(err)
	}
	// What can't be read isn't an empty history
	os.WriteFile(path, []byte("s3cret, not JSON"), 0o600)
	if err := history(dir, nil, os.Stdout); err == nil || err.Error() != "couldn't read the history; to start a new one: rimokon cast history --clear" {
		t.Error(err)
	}
	say("--clear")
	if got := say(); got != "Nothing has been cast yet.\n" {
		t.Error(got)
	}
}
