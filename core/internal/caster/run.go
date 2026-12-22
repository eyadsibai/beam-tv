package caster

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// Error is why a video couldn't be got ready. Its message may name the video; LogMessage is
// what the log gets instead.
type Error struct{ Message, LogMessage string }

func (e *Error) Error() string { return e.Message }

var errTimedOut = errors.New("timed out")

// ran is how a program ended, and what it said.
type ran struct {
	code     int
	out, err string
}

// Self is the file this program runs from, which is beam too: what the caster runs beam as.
// Another beam may come first on the PATH, an older one that can't read these settings, say.
// Only Beam's main sets it: in a unit test this program is the test, so there beam is the
// PATH's.
var Self string

// beamCommand is a beam command, run by this same program. BEAM_SELF is another program to
// run in its place: the contract tests' stand-in, which writes down what the caster asked for.
// An upgrade can take the file away while the service runs; then it's the PATH's beam.
func beamCommand(ctx context.Context, args ...string) *exec.Cmd {
	name := os.Getenv("BEAM_SELF")
	if name == "" && Self != "" {
		if _, err := os.Stat(Self); err == nil {
			name = Self
		}
	}
	cmd := exec.CommandContext(ctx, cmp.Or(name, "beam"), args...)
	cmd.Args[0] = "beam" // the program goes by the name it's run as
	return cmd
}

// run runs ffmpeg, ffprobe or yt-dlp to its end, with this on its stdin. Past its time, or
// once ctx is done, it's killed: that program only, the one started here.
func run(ctx context.Context, timeout time.Duration, stdin, name string, args ...string) (ran, error) {
	return runIn(ctx, nil, timeout, stdin, name, args...)
}

// runIn is run with another environment; nil is this program's.
func runIn(ctx context.Context, env []string, timeout time.Duration, stdin, name string, args ...string) (ran, error) {
	limited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(limited, name, args...)
	if name == "beam" {
		cmd = beamCommand(limited, args...)
	}
	cmd.Env = env
	cmd.WaitDelay = time.Second // a child of its own holding its output doesn't hold us
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return ran{}, context.Cause(ctx)
	}
	r := ran{code: cmd.ProcessState.ExitCode(), out: py.DecodeReplace([]byte(stdout.String())),
		err: py.DecodeReplace([]byte(stderr.String()))}
	var ee *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay): // it ended; a child of its own hadn't
		return r, nil
	case limited.Err() != nil:
		return ran{}, errTimedOut
	case errors.As(err, &ee):
		return r, nil
	case errors.Is(err, exec.ErrNotFound):
		return ran{}, errors.New("[Errno 2] No such file or directory: " + py.Repr(name))
	}
	if text, ok := py.OSError(err); ok {
		return ran{}, errors.New(text + ": " + py.Repr(name))
	}
	return ran{}, err
}

// Probe asks ffprobe what's in a file.
func Probe(ctx context.Context, path string) (Info, error) {
	r, err := run(ctx, 60*time.Second, "", "ffprobe", "-v", "error", "-show_entries",
		"format=duration,format_name:stream=index,codec_type,codec_name,pix_fmt,width,height,avg_frame_rate,r_frame_rate"+
			":stream_tags=language,title"+
			":stream_disposition=default,attached_pic", "-of", "json", path)
	if err != nil {
		return Info{}, err
	}
	why := py.Head(py.Strip(r.err), 200)
	if r.code == 0 {
		info, err := ParseInfo([]byte(r.out))
		if err == nil {
			return info, nil
		}
		why = "ffprobe's answer isn't JSON"
	}
	return Info{}, &Error{"can't read " + path[strings.LastIndexByte(path, '/')+1:] + ": " + why, "can't read the file"}
}
