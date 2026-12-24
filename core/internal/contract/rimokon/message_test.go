//go:build linux || darwin

package rimokon

import (
	"context"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

func TestMessageSaveIsLocalAndKeepsTextOutOfFFmpegArguments(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("[broken\n")
	h.ForbidTools("cast", "ffprobe", "adb", "cec-client", "avahi-resolve", "curl", "wget")
	h.Stub("ffmpeg", `printf '%s\n' "$@" > "$HOME/ffmpeg-args"
cat message.ass > "$HOME/subtitle"
printf '%s' "$FFREPORT" > "$HOME/report-setting"
exit 99`)
	secret := `Private message {\an8} "50%" \N`
	r := h.With("FFREPORT=file=private-message-report.log", "BEAM_DEBUG=1").Input(secret).Beam("message", "--save", h.Path("preview.png"), "--stdin")
	if r.Code != 1 || !strings.Contains(r.Err, "FFmpeg") || strings.Contains(r.Err, secret) {
		t.Fatalf("message preview should reach only FFmpeg, got exit %d, stderr %q", r.Code, r.Err)
	}
	report, err := os.ReadFile(h.Path("report-setting"))
	must(t, err)
	if len(report) != 0 {
		t.Fatal("inherited FFREPORT could create a private-message log")
	}
	if log, err := os.ReadFile(h.Path("state/beam/beam.log")); err == nil && strings.Contains(string(log), "Private message") {
		t.Fatal("message text reached the Rimokon log")
	}
	args, err := os.ReadFile(h.Path("ffmpeg-args"))
	must(t, err)
	if strings.Contains(string(args), "Private message") || strings.Contains(string(args), h.Path("preview.png")) || !strings.Contains(string(args), "ass=filename=message.ass:fontsdir=fonts:shaping=complex") {
		t.Fatal("private values reached FFmpeg arguments or filter")
	}
	ass, err := os.ReadFile(h.Path("subtitle"))
	must(t, err)
	if !strings.Contains(string(ass), "Private message") || strings.Contains(string(ass), `{\an8}`) {
		t.Fatal("message was not written as escaped subtitle text")
	}
	if _, err := os.Stat(h.Path("preview.png")); !os.IsNotExist(err) {
		t.Fatal("failed FFmpeg left a picture")
	}
}

func TestMessageSaveRefusesTVOptionsBeforeReadingSettings(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("[invalid")
	h.ForbidTools("ffmpeg", "cast", "ffprobe", "adb", "cec-client", "curl", "wget")
	for _, args := range [][]string{
		{"message", "--save", h.Path("preview.png")},
		{"message", "--save", h.Path("preview.png"), "--for", "20s", "hello"},
		{"message", "--save", h.Path("preview.png"), "--clear"},
		{"message", "--save", h.Path("preview.png"), "--over", "hello"},
		{"message", "--save", h.Path("preview.png"), "--stdin", "hello"},
	} {
		r := h.Beam(args...)
		if r.Code != 2 || r.Out != "" || strings.Contains(r.Err, "TOML") {
			t.Fatalf("preview arguments: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
	}
}

func TestMessageSavesActualPictureWithoutSettings(t *testing.T) {
	ffmpeg, err := message.FFmpeg(context.Background())
	contract.Need(t, err == nil, "message previews need FFmpeg")
	out, err := exec.Command(ffmpeg, "-hide_banner", "-filters").CombinedOutput()
	contract.Need(t, err == nil && strings.Contains(string(out), " Render ASS subtitles "), "message previews need FFmpeg with libass")
	h := contract.New(t)
	h.ConfigTOML("[broken\n")
	h.ForbidTools("cast", "ffprobe", "adb", "cec-client", "curl", "wget")
	h.Stub("ffmpeg", "exec "+py.ShellQuote(ffmpeg)+` "$@"`)
	name := h.Path("picture.png")
	h.Input("العشاء جاهز — Dinner is ready").Beam("message", "--save", name, "--stdin").Want(0, "Picture saved.\n", "")
	f, err := os.Open(name)
	must(t, err)
	defer f.Close()
	img, err := png.Decode(f)
	must(t, err)
	if img.Bounds().Dx() != 1920 || img.Bounds().Dy() != 1080 {
		t.Fatal("wrong dimensions", img.Bounds())
	}
}

// Homebrew's normal FFmpeg has no libass, and it keeps ffmpeg-full, which has it, off the PATH.
func TestMessageFindsHomebrewsFullFFmpeg(t *testing.T) {
	ffmpeg, err := message.FFmpeg(context.Background())
	contract.Need(t, err == nil, "message previews need FFmpeg")
	out, err := exec.Command(ffmpeg, "-hide_banner", "-filters").CombinedOutput()
	contract.Need(t, err == nil && strings.Contains(string(out), " Render ASS subtitles "), "message previews need FFmpeg with libass")
	h := contract.New(t)
	program := func(name, script string) string {
		t.Helper()
		must(t, os.MkdirAll(filepath.Dir(h.Path(name)), 0o755))
		must(t, os.WriteFile(h.Path(name), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
		return h.Path(name)
	}
	program("bin/brew", "exit 9")
	must(t, os.Symlink(program("Cellar/ffmpeg/9.1/bin/ffmpeg", "exit 8"), h.Path("bin/ffmpeg")))
	r := h.Beam("message", "--save", h.Path("picture.png"), "Dinner is ready")
	if r.Code != 1 || !strings.Contains(r.Err, "brew install ffmpeg-full") {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}

	program("opt/ffmpeg-full/bin/ffmpeg", "exec "+py.ShellQuote(ffmpeg)+` "$@"`)
	h.Beam("message", "--save", h.Path("picture.png"), "Dinner is ready").Want(0, "Picture saved.\n", "")
}
