// Package dlna is the dlna command (Main): it plays a file on a DLNA TV, which fetches it
// from here, and does a TV's volume, mute, seek and player state. What it asks the TV goes
// through shared/dlna. Its output, exit codes and what it sends the TV are kept for scripts
// that use it, held by core/internal/contract/dlna.
package dlna

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

const usage = `dlna — talk to any DLNA/UPnP TV (LG, Samsung, ...).

  dlna cast <host> <file> [subs.srt]
                               serve a local video file and play it on the TV; Ctrl-C stops.
                               A subtitle file next to the video (same name, .srt) is found
                               on its own. Prints "position <secs> <total>" while it plays
                               and exits when the TV stops playing it.
  dlna seek <host> <secs|H:MM:SS>  jump to a point in what the TV is playing
  dlna state <host>            the TV's player state (PLAYING, STOPPED, ...); fails if it doesn't answer
  dlna volume <host> [N]       show or set the volume (RenderingControl)
  dlna mute <host> on|off

The TV fetches the file from this machine on TCP port $DLNA_PORT (default 8765) and
answers discovery on UDP to the same port, so a firewall must allow both:
  sudo ufw allow from <tv-ip> to any port 8765      (or just: rimokon firewall)
`

var stdout io.Writer = os.Stdout

// Main runs dlna with its arguments (without the program name) and returns the exit code.
// A failure is said as "dlna: <msg>", exit 1.
func Main(args []string) int {
	if err := run(context.Background(), args); err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprint(stdout, usage)
			if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
				return 0
			}
			return 2
		}
		fmt.Fprintf(os.Stderr, "dlna: %s\n", err)
		var legacy config.LegacyConfig
		if errors.As(err, &legacy) {
			return config.LegacyConfigExit
		}
		return 1
	}
	return 0
}

// errUsage is run's answer to arguments it doesn't take: Main prints the usage.
var errUsage = errors.New("usage")

func run(ctx context.Context, a []string) error {
	if len(a) > 0 && (a[0] == "-h" || a[0] == "--help") {
		return errUsage
	}
	// a DLNA_PORT that isn't one is said first, whatever the command
	port, err := dlna.Port()
	if err != nil {
		return err
	}
	switch {
	case (len(a) == 3 || len(a) == 4) && a[0] == "cast":
		subs := ""
		if len(a) == 4 {
			subs = a[3]
		}
		return cast(ctx, a[1], a[2], subs, port)
	case len(a) == 2 && a[0] == "state":
		state, err := dlna.State(ctx, a[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, state)
	case len(a) == 3 && a[0] == "seek":
		t, ok := dlna.ParseTime(a[2])
		if !ok {
			return fmt.Errorf("can't read %s as a time; use seconds or H:MM:SS", py.Repr(a[2]))
		}
		p, err := dlna.FindPlayer(ctx, a[1], port)
		if err != nil {
			return err
		}
		return p.Seek(ctx, t)
	case len(a) >= 1 && a[0] == "volume" && (len(a) == 2 || len(a) == 3 && py.IsDigits(a[2])):
		if len(a) == 3 {
			target := toolAudioTarget(a[1])
			level, _ := strconv.Atoi(py.ASCIIDigits(a[2])) // (one too long is read as the most an int holds)
			change := device.VolumeChange{To: min(level, 100)}
			return target.ChangeVolume(ctx, change, 1, policyVolumeOf(a[1]), func(ch device.VolumeChange, _ int, _ bool) error {
				return dlna.SetVolume(ctx, a[1], ch.To)
			})
		}
		v, err := dlna.VolumeText(ctx, a[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, v)
	case len(a) == 3 && a[0] == "mute" && (a[2] == "on" || a[2] == "off"):
		target := toolAudioTarget(a[1])
		on := a[2] == "on"
		return target.MuteVolume(ctx, on, policyVolumeOf(a[1]), func(_ int, _ bool) error {
			return dlna.SetMute(ctx, a[1], on)
		})
	default:
		return errUsage
	}
	return nil
}

// Compatibility tool commands have their own direct entry point; guard
// those mutations too. Library operations remain under their driver's guard.
func toolAudioTarget(host string) device.AudioTarget {
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "dlna", Host: host}}
}

func policyVolumeOf(host string) func(context.Context) (device.Volume, error) {
	return func(ctx context.Context) (device.Volume, error) { return dlna.VolumeForPolicy(ctx, host) }
}
