package caster

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

// computerSound is what --audio takes for what this computer plays, and the kind of its place in the
// queue. A file of that name is queued by its whole path.
const (
	computerSound      = "desktop"
	computerSoundTitle = "This computer's sound"
)

// asMP3 converts only the sound of these.
func asMP3(inputs ...string) *Conversion {
	return &Conversion{Inputs: inputs, Music: true, Audio: []string{"-c:a", "libmp3lame", "-b:a", "320k", "-ar", "48000", "-ac", "2"}}
}

// ResolveSound is ResolveLink for the sound alone.
func ResolveSound(ctx context.Context, url string) (*Link, error) {
	l, err := resolveBest(ctx, url, soundFormat)
	if err != nil {
		return nil, err
	}
	if l.silent {
		return nil, &Error{"there's no sound at the link", "there's no sound at the link"}
	}
	l.qualityNotice = "" // it's of the picture
	return l, nil
}

func soundFormat(noDASH bool) string {
	filter := ""
	if noDASH {
		filter = notDASH
	}
	return "ba[acodec^=mp4a]" + filter + "/ba" + filter + "/b" + filter
}

// endless is whether a server gave no length for what it sends: a radio station's stream. A playlist's
// own length isn't its media's, so that counts as endless too.
func endless(answer http.Header, address string) bool {
	return isPlaylist(answer.Get("Content-Type"), address) || answer.Get("Content-Length") == ""
}

var errMacSound = errors.New("this computer's sound can't be cast from a Mac yet; play the music's file or link instead")

var errNoComputerSound = &Error{"can't get this computer's sound: is PipeWire or PulseAudio running?", "can't get this computer's sound"}

// soundTaker is the ffmpeg that can take in what this computer plays: the first on the PATH that was
// built for it. Nix's own, which comes first there, wasn't.
func soundTaker(ctx context.Context) (string, error) {
	if demomode.Active() != nil {
		return "", demomode.ErrOutside
	}
	if runtime.GOOS == "darwin" {
		return "", errMacSound
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		path, err := exec.LookPath(filepath.Join(dir, "ffmpeg"))
		if err != nil {
			continue
		}
		if r, err := run(ctx, 5*time.Second, "", path, "-hide_banner", "-h", "demuxer=pulse"); err == nil && strings.Contains(r.out, "Demuxer pulse") {
			return path, nil
		}
	}
	return "", errors.New("this computer's ffmpeg can't take in its sound; install one with PulseAudio input")
}

// computer is what this computer plays, from the monitor of whichever output it uses. Only ffmpeg has
// it, on its way to the TV.
func (p *preparer) computer(ctx context.Context) (*prepared, error) {
	ffmpeg, err := soundTaker(ctx)
	if err != nil {
		return nil, err
	}
	c := asMP3("@DEFAULT_MONITOR@")
	c.Program, c.From, c.Live = ffmpeg, []string{"-f", "pulse", "-name", "Rimokon"}, true
	return &prepared{convert: c}, nil
}

// gaveUp is why ffmpeg couldn't go on, once it has: got is whether the TV had any of it. This
// computer's sound that has gone away is over, as a song is.
func gaveUp(kind string, got bool, s *Server) *Error {
	switch {
	case kind != computerSound:
		return s.Refused()
	case !got:
		return errNoComputerSound
	}
	return nil
}
