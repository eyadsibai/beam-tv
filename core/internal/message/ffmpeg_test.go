package message

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// brewed is a Homebrew folder with its own ffmpeg, which draws text only when libass is "yes", and its
// bin alone on the PATH.
func brewed(t *testing.T, name, libass string) (prefix, ffmpeg string) {
	t.Helper()
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(prefix, "bin"))
	ffmpeg = keg(t, prefix, name, libass, filepath.Join(prefix, "bin", "ffmpeg"))
	if err := os.WriteFile(filepath.Join(prefix, "bin", "brew"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return prefix, ffmpeg
}

// keg installs a formula as Homebrew does: the program in its Cellar, with the links to it.
func keg(t *testing.T, prefix, name, libass string, links ...string) string {
	t.Helper()
	real := filepath.Join(prefix, "Cellar", name, "9.1", "bin", "ffmpeg")
	script := "#!/bin/sh\n[ -z \"$FFREPORT\" ] || exit 3\n[ \"$*\" = '-hide_banner -filters' ] || exit 2\necho ' .. drawbox V->V Draw a box'\n"
	if libass == "yes" {
		script += "echo ' .. ass  V->V  Render ASS subtitles onto input video using the libass library.'\n"
	}
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, link := range links {
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(prefix, "bin", "ffmpeg")
}

func TestHomebrewsFullFFmpegIsFound(t *testing.T) {
	t.Setenv("FFREPORT", "file=report.log")
	full := filepath.Join("opt", "ffmpeg-full", "bin", "ffmpeg")
	for _, tc := range []struct {
		name, normal, full string
		wantFull           bool
	}{
		{"only the normal one", "no", "", false},
		{"both", "no", "yes", true},
		{"the normal one draws text", "yes", "yes", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix, want := brewed(t, "ffmpeg", tc.normal)
			if tc.full != "" {
				keg(t, prefix, "ffmpeg-full", tc.full, filepath.Join(prefix, full))
			}
			if tc.wantFull {
				want = filepath.Join(prefix, full)
			}
			if got, err := FFmpeg(context.Background()); err != nil || got != want {
				t.Errorf("%q, %v; want %q", got, err, want)
			}
		})
	}
	t.Run("the full one alone", func(t *testing.T) {
		prefix, normal := brewed(t, "ffmpeg", "no")
		keg(t, prefix, "ffmpeg-full", "yes", filepath.Join(prefix, full))
		if err := os.Remove(normal); err != nil {
			t.Fatal(err)
		}
		if got, err := FFmpeg(context.Background()); err != nil || got != filepath.Join(prefix, full) {
			t.Errorf("%q, %v", got, err)
		}
	})
	t.Run("a folder without brew isn't Homebrew's", func(t *testing.T) {
		prefix, normal := brewed(t, "ffmpeg", "no")
		keg(t, prefix, "ffmpeg-full", "yes", filepath.Join(prefix, full))
		if err := os.Remove(filepath.Join(prefix, "bin", "brew")); err != nil {
			t.Fatal(err)
		}
		if got, err := FFmpeg(context.Background()); err != nil || got != normal {
			t.Errorf("%q, %v", got, err)
		}
	})
	t.Run("a relative PATH isn't followed", func(t *testing.T) {
		prefix, _ := brewed(t, "ffmpeg", "no")
		keg(t, prefix, "ffmpeg-full", "yes", filepath.Join(prefix, full))
		t.Chdir(prefix)
		t.Setenv("PATH", "bin")
		if got, err := FFmpeg(context.Background()); err == nil {
			t.Errorf("found %q", got)
		}
	})
}

// Homebrew's normal FFmpeg has no libass: say what to install there, and nowhere else.
func TestWhatToInstallWithHomebrew(t *testing.T) {
	for name, want := range map[string]bool{"ffmpeg": true, "ffmpeg-full": false} {
		brewed(t, name, "no")
		_, err := Render(context.Background(), Options{Text: "hello"})
		if err == nil || !strings.Contains(err.Error(), "FFmpeg with libass is required") || strings.Contains(err.Error(), "brew install ffmpeg-full") != want {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	own := filepath.Join(os.Getenv("PATH"), "ffmpeg")
	if err := os.WriteFile(own, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(context.Background(), Options{Text: "hello"}); err == nil || strings.Contains(err.Error(), "brew") {
		t.Errorf("not Homebrew's: %v", err)
	}
}
