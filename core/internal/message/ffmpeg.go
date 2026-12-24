package message

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// FFmpeg is the ffmpeg that draws the text: the one on the PATH, or Homebrew's ffmpeg-full when that
// one has no libass. Homebrew's normal ffmpeg has none, and it keeps ffmpeg-full off the PATH.
func FFmpeg(ctx context.Context) (string, error) {
	path, err := exec.LookPath("ffmpeg")
	full := homebrewFull()
	if full == "" || err == nil && drawsText(ctx, path) {
		return path, err
	}
	return full, nil
}

// homebrewFull is Homebrew's ffmpeg-full, "" for none. Homebrew has it beside the bin that's on the PATH with
// brew itself in it: opt/ffmpeg-full in /opt/homebrew, /usr/local or /home/linuxbrew/.linuxbrew.
func homebrewFull() string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if _, err := exec.LookPath(filepath.Join(dir, "brew")); err != nil {
			continue // not Homebrew's, and what's beside it is anyone's
		}
		if full, err := exec.LookPath(filepath.Join(dir, "..", "opt", "ffmpeg-full", "bin", "ffmpeg")); err == nil {
			return full
		}
	}
	return ""
}

// drawsText says whether ffmpeg has the filter that draws subtitles with libass.
func drawsText(ctx context.Context, ffmpeg string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-filters")
	cmd.Env = withoutReport()
	out, _ := cmd.Output()
	for line := range strings.Lines(string(out)) {
		if f := strings.Fields(line); len(f) > 1 && f[1] == "ass" {
			return true
		}
	}
	return false
}

// withoutReport is the environment without FFREPORT, which has ffmpeg write a report even without
// the -report switch.
func withoutReport() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "FFREPORT=") })
}

// needsLibass is the error when ffmpeg couldn't draw the text.
func needsLibass(ffmpeg string) string {
	const why = "FFmpeg could not render the picture; FFmpeg with libass is required"
	if real, err := filepath.EvalSymlinks(ffmpeg); err == nil && strings.Contains(filepath.ToSlash(real), "/Cellar/ffmpeg/") {
		return why + ". Homebrew's normal FFmpeg doesn't have it. Run: brew install ffmpeg-full"
	}
	return why
}
