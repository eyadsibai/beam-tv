//go:build linux

package linuxapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Remote's "Browse…": what's picked is cast, nothing is when the choice is closed, and it says so
// when there's no zenity to pick with.
func TestThePickedFileIsCast(t *testing.T) {
	words := appWords(t, "en")
	const asked = "#!/bin/sh\nprintf '%s\\n' \"zenity $*\" >> \"$HOME/calls.log\"\n"
	for _, c := range []struct{ name, zenity string }{
		{"a video", asked + "echo '/videos/A film.mkv'\n"},
		{"closed", asked + "exit 1\n"},
		{"no zenity", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newControls(t)
			// From here on beam keeps what it's given to cast. The one that runs the pipe stays as it is
			const takes = "\"tv youtube --stdin\"|\"cast play --stdin\")\n    cat >/dev/null\n"
			if strings.Count(fakeBeam, takes) != 1 {
				t.Fatal("the fixture's cast is another")
			}
			s.write("new", strings.Replace(fakeBeam, takes, strings.Replace(takes, "cat >/dev/null", `printf 'given %s\n' "$(cat)" >> "$HOME/calls.log"`, 1), 1), 0755)
			if err := os.Rename(filepath.Join(s.home, "new"), filepath.Join(s.home, "bin/beam")); err != nil {
				t.Fatal(err)
			}
			if c.zenity != "" {
				s.write("bin/zenity", c.zenity, 0755)
			}
			s.one("testPress", "remote", words["remote.tab.cast"].(string))
			s.one("testPress", "remote", words["remote.cast.browse"].(string))
			switch c.name {
			case "a video":
				s.until("the file cast", func() bool { return strings.Contains(s.calls(), "given /videos/A film.mkv\n") })
			case "closed":
				s.until("the choice", func() bool { return strings.Contains(s.calls(), "zenity --file-selection") })
				s.until("its end in beam's log", func() bool { return strings.Contains(s.calls(), "beam log") })
			default:
				s.sees("remote", "that it's missing", func(l looked) bool { return l.text(words["service.needZenity"].(string)) })
			}
			if c.name != "a video" && strings.Contains(s.calls(), "cast play") {
				t.Errorf("something was cast\n%s", s.calls())
			}
		})
	}
}
