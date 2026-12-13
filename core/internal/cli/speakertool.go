package cli

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

const speakerToolUsage = `beam-core speaker: one command for one speaker, for the bash beam.

    beam-core speaker sonos HOST volume [N] | relative_volume N | mute [on|off] | playback | status
    beam-core speaker heos|musiccast HOST [zone=Z] [pid=P] [port=N] \
                                  volume [N] | up [N] | down [N] | mute [on|off] | playback | status
`

// Speaker is beam-core speaker <kind> <host> [fields] <command>: a speaker's commands for
// the bash beam, which has worked out the speaker (a scene, or beam status for a TV that
// isn't in Go yet). Arguments, output and exit codes are sonos.py's (sonos) and speaker.py's
// (the others). It logs no line of its own: when it fails, why goes where the bash beam
// reads it from (BEAM_ERRFILE), in Beam's own words, never the speaker's.
func Speaker(args []string) int {
	errs := &beamlog.LastLine{W: os.Stderr}
	b := &beam{argv: args, stdout: os.Stdout, stderr: errs, start: time.Now()}
	errfile := os.Getenv("BEAM_ERRFILE")
	os.Unsetenv("BEAM_ERRFILE")
	code := b.speakerTool(context.Background(), args)
	if code != 0 && errfile != "" {
		why := b.logErr
		if why == "" {
			why = errs.Last()
		}
		if why != "" {
			_ = config.WritePrivate(errfile, []byte(beamlog.Redact(why)+"\n"))
		}
	}
	return code
}

// speakerField is a field of the speaker's line, as speaker.py took it before its command.
var speakerField = regexp.MustCompile(`^(zone|pid|port)=[^\s]*$`)

func (b *beam) speakerTool(ctx context.Context, args []string) int {
	usage := func() int {
		fmt.Fprint(b.stderr, speakerToolUsage)
		b.logErr = "usage: beam-core speaker KIND HOST COMMAND"
		return 2
	}
	if len(args) < 3 || args[1] == "" { // (no host at all would be this computer)
		return usage()
	}
	cfg := device.SpeakerConfig{Kind: args[0], Host: args[1], Fields: map[string]string{}}
	rest := args[2:]
	if cfg.Kind == "sonos" {
		return b.sonosTool(ctx, cfg, rest[0], rest[1:])
	}
	for len(rest) > 0 && speakerField.MatchString(rest[0]) {
		k, v, _ := strings.Cut(rest[0], "=")
		cfg.Fields[k], rest = v, rest[1:]
	}
	if len(rest) == 0 {
		return usage()
	}
	// Its words are speaker.py's for a kind there's no driver for, too
	bad := func(msg string) int {
		fmt.Fprintf(b.stderr, "speaker: %s\n", msg)
		return 2
	}
	cmd, rest := rest[0], rest[1:]
	level := 0
	if msg := speakerArgs(cmd, rest, &level); msg != "" {
		return bad(msg)
	}
	if !device.HasSpeaker(cfg.Kind) {
		if _, err := speakerutil.Port(cfg, 0); err != nil {
			return bad(err.Error())
		}
		return bad(fmt.Sprintf("unknown speaker kind %s (heos or musiccast)", py.Repr(cfg.Kind)))
	}
	c, ok := b.openSpeaker(cfg)
	if !ok {
		return bad("beam-core can't use it as it's set up")
	}
	if c.setup != nil {
		return bad(c.setup.Error())
	}
	err := c.speakerPy(ctx, cmd, len(rest) > 0, level)
	if err != nil {
		return c.fail(err)
	}
	return 0
}

// speakerArgs checks speaker.py's arguments, which it did before it asked the speaker:
// what's wrong with them, or "". level is the number given (or 1 for mute on).
func speakerArgs(cmd string, args []string, level *int) string {
	number := func(least int) bool { // \d{1,3}, up to 100
		if len(args) != 1 || !py.IsDigits(args[0]) || utf8.RuneCountInString(args[0]) > 3 {
			return false
		}
		*level, _ = saturated(args[0], 1000)
		return *level >= least && *level <= 100
	}
	switch cmd {
	case "volume":
		if len(args) > 0 && !number(0) {
			return "the volume is a number from 0 to 100"
		}
	case "up", "down":
		if len(args) == 0 {
			*level = 5
		} else if !number(1) {
			return cmd + " takes a step from 1 to 100"
		}
	case "mute":
		if len(args) > 1 || len(args) == 1 && args[0] != "on" && args[0] != "off" {
			return "mute takes on or off"
		}
		if len(args) == 1 && args[0] == "on" {
			*level = 1
		}
	case "playback", "status":
		if len(args) > 0 {
			return cmd + " takes nothing more"
		}
	default:
		return "unknown command " + py.Repr(cmd)
	}
	return ""
}

// speakerPy is one of speaker.py's commands; set says it was given an argument (level).
func (c *speakerCommand) speakerPy(ctx context.Context, cmd string, set bool, level int) error {
	reader, _ := c.sp.(device.SpeakerReader)
	switch {
	case cmd == "volume" && set:
		return c.sp.SetVolume(ctx, device.VolumeChange{To: level})
	case cmd == "volume":
		v, err := c.sp.Volume(ctx)
		if err == nil {
			fmt.Fprintln(c.stdout, v.Level)
		}
		return err
	case cmd == "up":
		return c.sp.SetVolume(ctx, device.VolumeChange{Step: level})
	case cmd == "down":
		return c.sp.SetVolume(ctx, device.VolumeChange{Step: -level})
	case cmd == "mute" && set:
		return c.sp.Mute(ctx, level == 1)
	case cmd == "status":
		st, err := c.sp.Status(ctx)
		if err == nil {
			fmt.Fprintln(c.stdout, py.Dumps(py.NewObject().Set("volume", py.Number(strconv.Itoa(st.Volume.Level))).Set("muted", st.Volume.Muted).
				Set("playback", st.Playback), false))
		}
		return err
	case reader == nil:
		return device.Errorf(device.ErrCantDo, "it can't say")
	case cmd == "mute":
		on, err := reader.Muted(ctx)
		if err == nil {
			fmt.Fprintln(c.stdout, onOff(on))
		}
		return err
	}
	state, err := reader.Playback(ctx)
	if err == nil && state != "" {
		fmt.Fprintln(c.stdout, state)
	}
	return err
}

// sonosTool is sonos.py HOST <command>: beam sonos's own commands, and status, a line for
// each part the speaker answered.
func (b *beam) sonosTool(ctx context.Context, cfg device.SpeakerConfig, cmd string, args []string) int {
	if cmd != "status" && !sonosOwn[cmd] {
		fmt.Fprintf(b.stderr, "sonos: unknown command %s; it knows volume, relative_volume, mute, playback, status\n", py.Repr(cmd))
		return 2
	}
	sp, err := device.OpenSpeaker(cfg)
	if err != nil {
		fmt.Fprintf(b.stderr, "sonos: %v\n", err)
		return 1
	}
	c := &speakerCommand{beam: b, sp: sp, voice: speakerVoices[cfg.Kind]}
	if cmd != "status" || len(args) > 0 {
		return c.sonosCommand(ctx, sp.(device.SonosCommander), cmd, args)
	}
	st, err := sp.Status(ctx) // a part that fails is left out, all three too
	if err != nil {
		c.logged(err, "")
	}
	if st.Answered.Volume {
		fmt.Fprintf(c.stdout, "volume %d\n", st.Volume.Level)
	}
	if st.Answered.Mute {
		fmt.Fprintf(c.stdout, "mute %s\n", onOff(st.Volume.Muted))
	}
	if st.Answered.Playback {
		fmt.Fprintf(c.stdout, "playback %s\n", st.Playback)
	}
	return 0
}
