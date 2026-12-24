package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What the page does for each kind of TV: whether its keys go through a pipe that stays open,
// whether it's asked for its apps, and where a YouTube link goes.
func TestWhatEachKindGets(t *testing.T) {
	for _, c := range []struct {
		kind       string
		pipe, apps bool
		link       string
	}{
		{"lg", true, true, "tv youtube --stdin"}, {"samsung", false, true, "tv youtube --stdin"},
		{"androidtv", true, true, "tv youtube --stdin"}, {"chromecast", false, true, "tv youtube --stdin"},
		{"dlna", false, true, "cast --stdin"}, {"cec", true, false, "cast --stdin"},
		{"toaster", false, true, "tv youtube --stdin"}, // a kind that nobody knows
	} {
		t.Run(c.kind, func(t *testing.T) {
			f, b := newFake(t)
			beam := filepath.Join(t.TempDir(), "beam")
			if err := os.WriteFile(beam, []byte("#!/bin/sh\nexec cat >/dev/null\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			b.Path = func() string { return beam }
			var ran []string
			b.run1 = func(argv []string, limit time.Duration, in string) (bool, string) {
				if said := strings.Join(argv[1:], " "); !strings.HasSuffix(said, "--json") {
					ran = append(ran, said)
				}
				return f.run(argv, limit, in)
			}
			f.set("living", "", listOf("living", "netflix", true))
			f.status = strings.Replace(f.status, `"backend": "lg"`, `"backend": "`+c.kind+`"`, 1)
			if shown(t, b); f.asked > 0 != c.apps {
				t.Errorf("asked for its apps: %v, want %v", f.asked > 0, c.apps)
			}
			if got := b.sendPipe("key UP"); got != c.pipe {
				t.Errorf("a pipe: %v, want %v", got, c.pipe)
			}
			b.Close()
			if _, err := b.link(object{"url": "https://youtu.be/abcdefghijk"}); err != nil || strings.Join(ran, "; ") != c.link {
				t.Errorf("a YouTube link ran %q (%v), want %q", ran, err, c.link)
			}
		})
	}
}
