package caster

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
)

type screenPattern struct {
	title, file, source string
	moving              bool
}

var screenPatterns = []screenPattern{
	{"White", "white.mp4", "color=c=white", false},
	{"Grey 50%", "grey50.mp4", "color=c=0x808080", false},
	{"Grey 25%", "grey25.mp4", "color=c=0x404040", false},
	{"Grey 5%", "grey5.mp4", "color=c=0x0d0d0d", false},
	{"Red", "red.mp4", "color=c=red", false},
	{"Green", "green.mp4", "color=c=lime", false},
	{"Blue", "blue.mp4", "color=c=blue", false},
	{"Black", "black.mp4", "color=c=black", false},
	{"Moving gradient (30 seconds)", "gradient.mp4", "gradients=c0=red:c1=blue:speed=0.01", true},
}

// makeScreenPattern generates only Beam's fixed local patterns. Static clips
// are paused once the TV has started showing the frame. The clip has time for
// slow receivers to start without running to its end.
func makeScreenPattern(ctx context.Context, dir string, p screenPattern) (string, error) {
	path := filepath.Join(dir, p.file)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	duration := "60"
	if p.moving {
		duration = "30"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-filter_threads", "2", "-f", "lavfi", "-i",
		p.source+":s=1920x1080:r=12:d="+duration, "-an", "-c:v", "libx264", "-preset", "ultrafast",
		"-pix_fmt", "yuv420p", "-threads", "2", "-movflags", "+faststart", path)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("couldn't generate the screen pattern with FFmpeg; check that ffmpeg and libx264 are installed")
	}
	return path, nil
}

// screenCheckReceiver is a short foreground media session. It uses the same
// DLNA and Cast clients as the queued caster, but exposes errors from stop and
// pause because this command must be able to report failed cleanup.
type screenCheckReceiver struct {
	load  func(context.Context, string, string) error
	state func(context.Context) (string, float64, bool)
	pause func(context.Context) error
	stop  func(context.Context) error
	close func()
}

func checkReceiver(ctx context.Context, host string, useCast bool, port int) (screenCheckReceiver, error) {
	if useCast {
		s, err := chromecast.Connect(ctx, host)
		if err != nil {
			return screenCheckReceiver{}, err
		}
		ask := func(ctx context.Context, req *py.Object) (*py.Object, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			wait := 45 * time.Second
			if end, ok := ctx.Deadline(); ok {
				wait = min(wait, time.Until(end))
			}
			return s.Do(wait, req)
		}
		command := func(ctx context.Context, name string) error {
			_, err := ask(ctx, py.NewObject().Set("cmd", name))
			return err
		}
		var expected string
		ours := func(ctx context.Context) (bool, error) {
			st, err := ask(ctx, py.NewObject().Set("cmd", "status"))
			if err != nil {
				return false, err
			}
			return !py.Truthy(st.Get("other_app")) && text(st.Get("content")) == expected, nil
		}
		return screenCheckReceiver{
			load: func(ctx context.Context, title, url string) error {
				expected = url
				_, err := ask(ctx, py.NewObject().Set("cmd", "load").Set("url", url).Set("mime", "video/mp4").Set("title", title))
				return err
			},
			state: func(ctx context.Context) (string, float64, bool) {
				st, err := ask(ctx, py.NewObject().Set("cmd", "status"))
				if err != nil {
					return "?", 0, false
				}
				return text(st.Get("state")), number(st.Get("position")), st.Has("position")
			},
			pause: func(ctx context.Context) error {
				ok, err := ours(ctx)
				if err != nil {
					return err
				}
				if !ok {
					return errors.New("another cast replaced the pattern")
				}
				return command(ctx, "pause")
			},
			stop: func(ctx context.Context) error {
				ok, err := ours(ctx)
				if err != nil || !ok {
					return err
				}
				if err := command(ctx, "stop"); err != nil {
					// A different sender may have taken the session between
					// the status and stop. Don't report their video's refusal
					// as a failed stop of our pattern.
					if ok, statusErr := ours(ctx); statusErr == nil && !ok {
						return nil
					}
					return err
				}
				return nil
			},
			close: s.Close,
		}, nil
	}
	p, err := dlna.FindPlayer(ctx, host, port)
	if err != nil {
		return screenCheckReceiver{}, err
	}
	return screenCheckReceiver{
		load: func(ctx context.Context, title, url string) error {
			if err := p.Load(ctx, dlna.Video{Title: title, URL: url, MIME: "video/mp4", Seekable: true}); err != nil {
				return err
			}
			// LG's Play can answer with an error while playback starts, so
			// inspect the transport state before declaring it failed.
			p.Play(ctx, 60*time.Second)
			return ctx.Err()
		},
		state: func(ctx context.Context) (string, float64, bool) {
			state := p.State(ctx)
			at, known, _ := p.Position(ctx)
			return state, float64(at), known
		},
		pause: p.Pause, stop: p.Stop, close: func() {},
	}, nil
}

func waitPattern(ctx context.Context, r screenCheckReceiver, lg bool) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	watch := clockWatch{}
	start := time.Now()
	for {
		state, at, known := r.state(ctx)
		now := time.Now()
		if watch.news(looked{state: state}, at, known, lg, now, now.Sub(start).Seconds()) {
			return nil
		}
		watch.observe(at, now)
		if !pause(ctx, 250*time.Millisecond) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			return errors.New("the TV didn't start showing the screen pattern")
		}
	}
}

// LockScreenCheck reserves the caster's session lock without starting or
// replacing a caster. It is also held while opening the TV's settings.
func LockScreenCheck() (string, func(), error) {
	dir, err := runtime.Dir("cast")
	if err != nil {
		return "", nil, err
	}
	unlock, err := (&Service{dir: dir}).claim(0)
	if errors.Is(err, errAnother) || errors.Is(err, errSilent) {
		return "", nil, errors.New("a caster session is running; finish playback and run beam cast quit before the screen check")
	}
	return dir, unlock, err
}

// ScreenCheck serves a temporary set of local patterns to a single receiver.
// It takes the caster's service lock for its entire foreground session: it
// never replaces a queue, kills a daemon, or starts a background caster.
// remember is called before the first load and may return a restoration
// function for the previous app or input.
func ScreenCheck(ctx context.Context, host string, useCast, lg bool, in io.Reader, out io.Writer,
	remember func(context.Context) func(context.Context) error) (err error) {
	dir, unlock, err := LockScreenCheck()
	if err != nil {
		return err
	}
	defer unlock()
	port, err := port()
	if err != nil {
		return err
	}
	facing, err := dlna.Facing(ctx, host)
	if err != nil {
		return err
	}
	server := &Server{Port: port}
	base, release, err := server.Open(facing, dlna.Addresses(ctx, host))
	if err != nil {
		return err
	}
	defer release()
	receiver, err := checkReceiver(ctx, host, useCast, server.port())
	if err != nil {
		return err
	}
	defer receiver.close()
	scratch, err := os.MkdirTemp(dir, "screencheck-")
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.RemoveAll(scratch); removeErr != nil {
			err = errors.Join(err, errors.New("couldn't remove the generated screen patterns"))
		}
	}()
	var sent *Sent
	var touched bool
	restore := remember(ctx)
	defer func() {
		if touched {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if stopErr := receiver.stop(cleanup); stopErr != nil {
				err = errors.Join(err, errors.New("couldn't stop the screen pattern on the TV"))
			}
			if restore != nil {
				if restoreErr := restore(cleanup); restoreErr != nil {
					err = errors.Join(err, errors.New("couldn't restore the previous app or input"))
				}
			}
		}
		if sent != nil {
			sent.Back()
		}
	}()

	fmt.Fprintln(out, "This helps you look for burn-in, image retention and dead or stuck pixels. It doesn't diagnose or repair them.")
	fmt.Fprintln(out, "Type next (n), prev (p), or stop (q), then Enter. Ctrl-C also stops the check.")
	if restore == nil {
		fmt.Fprintln(out, "This TV's previous app or input isn't known; select it again on the TV when finished.")
	}
	inputCtx, endInput := context.WithCancel(ctx)
	defer endInput()
	input := screenCheckInput(inputCtx, in)
	index := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p := screenPatterns[index]
		file, err := makeScreenPattern(ctx, scratch, p)
		if err != nil {
			return err
		}
		if sent != nil {
			sent.Back()
		}
		sent = &Sent{File: file, Cast: useCast}
		server.Send(sent)
		touched = true
		if err := receiver.load(ctx, p.title, base+sent.FilePath()); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("the TV refused the screen pattern")
		}
		if err := waitPattern(ctx, receiver, lg); err != nil {
			return err
		}
		if !p.moving {
			if err := receiver.pause(ctx); err != nil {
				return errors.New("the TV couldn't hold the solid pattern")
			}
		}
		fmt.Fprintf(out, "%d/%d: %s\n", index+1, len(screenPatterns), p.title)
		for {
			var line screenInput
			var ok bool
			select {
			case <-ctx.Done():
				return ctx.Err()
			case line, ok = <-input:
				if !ok {
					return nil
				}
				if line.err != nil {
					return line.err
				}
			}
			switch strings.ToLower(strings.TrimSpace(line.text)) {
			case "stop", "q":
				return nil
			case "next", "n":
				index = (index + 1) % len(screenPatterns)
			case "prev", "p":
				index = (index + len(screenPatterns) - 1) % len(screenPatterns)
			default:
				fmt.Fprintln(out, "Type next, prev, or stop.")
				continue
			}
			break
		}
	}
}

type screenInput struct {
	text string
	err  error
}

// The CLI owns stdin for its lifetime. Read in a goroutine so cancellation
// also works when the terminal is blocked in a read waiting for Enter.
func screenCheckInput(ctx context.Context, in io.Reader) <-chan screenInput {
	lines := make(chan screenInput)
	go func() {
		defer close(lines)
		scan := bufio.NewScanner(in)
		for scan.Scan() {
			select {
			case lines <- screenInput{text: scan.Text()}:
			case <-ctx.Done():
				return
			}
		}
		if err := scan.Err(); err != nil {
			select {
			case lines <- screenInput{err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return lines
}
