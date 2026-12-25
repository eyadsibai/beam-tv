package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/denonavr"  // registers the denonavr speaker driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/heos"      // registers the heos speaker driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/musiccast" // registers the musiccast speaker driver
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/sonos"     // registers the sonos speaker driver
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// The speakers: beam vol, mute and unmute through the speaker linked to the TV (or picked
// with -s), and beam sonos's own commands. Other Sonos commands use optional soco-cli.

// knownKind says whether a TV's kind is one that Rimokon drives. No kind is: an LG is looked for.
func knownKind(kind string) bool { return kind == "" || device.Has(kind) }

// speakerOf is the speaker a command goes to, as the bash beam has it: the one resolved, when
// it has an address. Its kind is sonos when the settings name none (the bash beam's
// ${BEAM_SPEAKER_KIND:-sonos}).
func speakerOf(spk *config.Dict) (device.SpeakerConfig, bool) {
	if spk == nil || spk.Value("host") == "" {
		return device.SpeakerConfig{}, false
	}
	c := device.SpeakerConfig{Name: spk.Value("name"), Kind: or(spk.Value("kind"), config.DefaultSpeakerKind), Host: spk.Value("host"),
		Fields: map[string]string{}, Given: spk.ByAddress()}
	for _, k := range spk.Keys() {
		c.Fields[k] = spk.Value(k)
	}
	return c, true
}

// speakerCommand is one command for one speaker.
type speakerCommand struct {
	nativeDB bool
	*beam
	cfg   device.SpeakerConfig
	sp    device.Speaker
	voice speakerVoice
	setup error // why the speaker can't be used as it's set up (sp is nil then)
}

// speakerSetupError reports a configured kind with no driver.
func (b *beam) speakerSetupError(c device.SpeakerConfig) int {
	return b.die(fmt.Sprintf("speaker %s has an unknown kind '%s' (%s)", or(c.Name, c.Host), c.Kind, config.OneOf(config.OwnSpeakerKinds)))
}

func voiceForSpeaker(kind string) (speakerVoice, bool) {
	if device.AboutSpeaker(kind).NativeDB {
		return speakerVoice{tool: "speaker", name: "AV receiver", badVolume: dbUsage, badCode: 2}, true
	}
	v, ok := speakerVoices[kind]
	return v, ok
}

// openSpeaker is the configured speaker with its kind's voice.
func (b *beam) openSpeaker(c device.SpeakerConfig) (*speakerCommand, bool) {
	v, ok := voiceForSpeaker(c.Kind)
	if !ok || !device.HasSpeaker(c.Kind) {
		return nil, false
	}
	sp, err := device.OpenSpeaker(c)
	return &speakerCommand{beam: b, cfg: c, sp: sp, voice: v, setup: err, nativeDB: device.AboutSpeaker(c.Kind).NativeDB}, true
}

// find has the command go to where the speaker is now, just before it's asked for anything: an error is
// another one at its address. A speaker is looked for elsewhere only with look.
func (c *speakerCommand) find(ctx context.Context, look bool) error {
	at, err := follow.Speaker(ctx, c.cfg, look)
	if err != nil || !at.Found {
		return err
	}
	c.sp, err = device.OpenSpeaker(at)
	return err
}

// fail says err in the speaker's voice: exit 1.
func (c *speakerCommand) fail(err error) int {
	fmt.Fprintf(c.stderr, "%s: %v\n", c.voice.tool, err)
	c.logErr = c.logged(err, " (its message is on stderr)")
	return 1
}

// logged is Beam's own words for what went wrong, never err's, which may quote the speaker;
// they go to the log too (DEBUG), with more after them.
func (c *speakerCommand) logged(err error, more string) string {
	what := "answered something odd"
	switch {
	case errors.Is(err, device.ErrRefused):
		what = "refused it"
	case errors.Is(err, device.ErrNoAnswer), errors.Is(err, device.ErrUnreachable):
		what = "didn't answer"
	case errors.Is(err, device.ErrCantDo):
		what = "can't be used as it's set up"
	}
	said := fmt.Sprintf("the %s %s%s", c.voice.name, what, more)
	rimokonlog.LogSafe(c.voice.tool, "DEBUG", "failed", said)
	return said
}

// usage says what a command takes, in the speaker's voice: exit code.
func (c *speakerCommand) usage(msg string, code int) int {
	fmt.Fprintf(c.stderr, "%s: %s\n", c.voice.tool, msg)
	return code
}

// vol is beam vol through the speaker: the volume, a new one (N), or up or down 5.
// Only the first argument counts, as in the bash beam.
func (c *speakerCommand) vol(ctx context.Context, args []string) int {
	if c.nativeDB {
		if c.setup != nil {
			return c.usage(c.setup.Error(), c.voice.badCode)
		}
		return c.receiverVolume(ctx, c.sp.(device.ReceiverSpeaker), args)
	}
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	level := 0
	if arg != "" && arg != "up" && arg != "down" {
		var ok bool
		if level, ok = c.voice.level(arg); !ok {
			return c.usage(c.voice.badVolume, c.voice.badCode)
		}
	}
	if c.setup != nil {
		return c.usage(c.setup.Error(), c.voice.badCode)
	}
	err := c.find(ctx, true)
	if err != nil {
		return c.fail(err)
	}
	switch arg {
	case "":
		var v device.Volume
		if v, err = c.sp.Volume(ctx); err == nil {
			fmt.Fprintln(c.stdout, v.Level)
		}
	case "up":
		err = c.sp.SetVolume(ctx, device.VolumeChange{Step: min(5*max(1, c.times), louderMost)})
	case "down":
		err = c.sp.SetVolume(ctx, device.VolumeChange{Step: -5 * max(1, c.times)})
	default:
		err = c.sp.SetVolume(ctx, device.VolumeChange{To: level})
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

// askSpeaker asks the speaker for beam status, on the side: its answer comes on said, empty
// when it has none (a failure is reported as a part missing, and only logged), or when no
// speaker is picked or linked. The second result reports native play/pause support.
func (b *command) askSpeaker(ctx context.Context) (<-chan device.SpeakerStatus, bool, device.Speaker) {
	ch := make(chan device.SpeakerStatus, 1)
	cfg, ok := speakerOf(b.spk)
	var c *speakerCommand
	if ok {
		c, ok = b.openSpeaker(cfg) // a kind there's no driver for has no answer, as in bash
	}
	if ok && c.setup != nil {
		c.logged(c.setup, "")
	}
	if !ok || c.setup != nil {
		ch <- device.SpeakerStatus{}
		return ch, false, nil
	}
	go func() {
		var st device.SpeakerStatus
		err := c.find(ctx, false)
		if err == nil {
			st, err = c.sp.Status(ctx)
		}
		if err != nil {
			c.logged(err, "")
		}
		ch <- st
	}()
	return ch, speakerCanPlayPause(cfg.Kind, c.sp), c.sp
}

// speakerCanPlayPause reports whether Beam has native transport commands for
// this speaker. A playback status alone does not imply transport controls.
func speakerCanPlayPause(kind string, sp device.Speaker) bool {
	_, ok := sp.(interface {
		TransportCommand(context.Context, string) (string, error)
	})
	return device.AboutSpeaker(kind).Transport && ok
}

// speakerLine is the speaker's line in beam status. A Sonos's always has its two parts;
// the others' playback only when they say it, as the bash beam printed them.
func speakerLine(kind string, st device.SpeakerStatus) string {
	if device.AboutSpeaker(kind).NativeDB {
		return receiverLine(kind, st)
	}
	level, muted, playback := "?", "", st.Playback
	if st.Answered.Volume {
		level = strconv.Itoa(st.Volume.Level)
	}
	if st.Volume.Muted {
		muted = ", muted"
	}
	if playback == "" && speakerVoices[kind].twoParts {
		playback = "?"
	}
	if playback != "" {
		playback = ", " + playback
	}
	return fmt.Sprintf("%-8s volume %s%s%s", kind+":", level, muted, playback)
}

func (c *speakerCommand) mute(ctx context.Context, on bool) int {
	if c.setup != nil {
		return c.usage(c.setup.Error(), c.voice.badCode)
	}
	if err := c.find(ctx, true); err != nil {
		return c.fail(err)
	}
	if err := c.sp.Mute(ctx, on); err != nil {
		return c.fail(err)
	}
	return 0
}

// sonosOwn are the beam sonos commands Beam does itself; the rest go to soco-cli.
var sonosOwn = map[string]bool{"volume": true, "relative_volume": true, "mute": true, "playback": true,
	"state": true, "play": true, "pause": true, "stop": true, "track": true}

// sonos is beam sonos: the speaker picked, linked, or the only one set up, which must be a
// Sonos; then Beam's own volume, relative_volume, mute, playback and native group
// transport commands. Anything else is
// soco-cli's.
func (b *beam) sonos(ctx context.Context, args []string, spk *config.Dict) int {
	name, host, kind, only := "", "", "", ""
	if spk != nil {
		name, host, kind = spk.Value("name"), spk.Value("host"), or(spk.Value("kind"), config.DefaultSpeakerKind)
	}
	if host == "" { // none linked or picked: the only one set up (its kind as written)
		choice, _ := planning.SonosChoice(spk, b.settings)
		if choice == nil {
			names, _ := config.Speakers(b.settings)
			if len(names) == 0 {
				return b.die("no speaker set up (rimokon setup finds them)")
			}
			return b.die(fmt.Sprintf("which speaker? rimokon -s <name> ... (%s)", strings.Join(names, ", ")))
		}
		host, kind = choice.Value("host"), choice.Value("kind")
		only = choice.Value("name")
	}
	if kind != "sonos" {
		return b.die(fmt.Sprintf("%s is a %s speaker, not a Sonos; rimokon vol and rimokon mute work on it", or(name, host), kind))
	}
	if host == "" { // a line with no address: soco-cli would look for a speaker itself
		return b.die("the Sonos has no address; set host in its [speaker.<name>] table")
	}
	if len(args) == 0 || args[0] == "" {
		return b.die("usage: rimokon sonos volume [N] | relative_volume N | mute [on|off] | playback | state | play | pause | stop | track")
	}
	if !sonosOwn[args[0]] {
		if !b.sonosDelegationAllowed(args) {
			return b.die("volume limits are configured for Sonos; can't safely delegate this command to soco-cli")
		}
		at, err := follow.Speaker(ctx, device.SpeakerConfig{Name: or(name, only), Kind: kind, Host: host, Given: spk != nil && spk.ByAddress()}, true)
		if err != nil {
			return b.die(err.Error())
		}
		return b.soco(at.Host, args)
	}
	cfg := device.SpeakerConfig{Name: or(name, only), Kind: kind, Host: host, Given: spk != nil && spk.ByAddress()}
	c, ok := b.openSpeaker(cfg)
	if !ok {
		return b.speakerSetupError(cfg)
	}
	if c.setup != nil {
		return c.usage(c.setup.Error(), c.voice.badCode)
	}
	if _, ok := c.sp.(device.SonosCommander); !ok {
		return b.die("can't use the configured Sonos")
	}
	return c.sonosCommand(ctx, args[0], args[1:])
}

// sonosUsage gives the usage of each supported Sonos command.
var sonosUsage = map[string]string{
	"volume":          "rimokon sonos volume [N]",
	"relative_volume": "rimokon sonos relative_volume N",
	"mute":            "rimokon sonos mute [on|off]",
	"playback":        "rimokon sonos playback",
}

// sonosCommand is one of beam sonos's own commands: its arguments checked before the
// speaker is asked.
func (c *speakerCommand) sonosCommand(ctx context.Context, name string, args []string) int {
	var do func(cmd device.SonosCommander) error
	switch {
	case name == "state" || name == "play" || name == "pause" || name == "stop" || name == "track":
		if len(args) != 0 {
			fmt.Fprintf(c.stderr, "Error: Action '%s' takes no parameter(s)\n", name)
			return 1
		}
		out, err := "", c.find(ctx, true)
		if err == nil {
			out, err = c.sp.(device.SonosCommander).TransportCommand(ctx, name)
		}
		if err != nil {
			fmt.Fprintln(withoutControls{c.stderr}, "Error:", err)
			c.logErr = c.logged(err, " (its message is on stderr)")
			return 1
		}
		if _, err := fmt.Fprint(withoutControls{c.stdout}, out); err != nil {
			return 1
		}
		return 0
	case name == "volume" && len(args) == 0:
		do = func(device.SonosCommander) error {
			v, err := c.sp.Volume(ctx)
			if err == nil {
				fmt.Fprintln(c.stdout, v.Level)
			}
			return err
		}
	case name == "volume" && len(args) == 1:
		level, ok := c.voice.level(args[0])
		if !ok {
			return c.usage(c.voice.badVolume, c.voice.badCode)
		}
		do = func(device.SonosCommander) error { return c.sp.SetVolume(ctx, device.VolumeChange{To: level}) }
	case name == "relative_volume" && len(args) == 1:
		step, ok := signedNumber(args[0])
		if !ok {
			return c.usage("usage: relative_volume <+/-N>", 1)
		}
		do = func(cmd device.SonosCommander) error { return cmd.RelativeVolume(ctx, step) }
	case name == "mute" && len(args) == 0:
		do = func(cmd device.SonosCommander) error {
			on, err := cmd.Muted(ctx)
			if err == nil {
				fmt.Fprintln(c.stdout, onOff(on))
			}
			return err
		}
	case name == "mute" && len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		do = func(device.SonosCommander) error { return c.sp.Mute(ctx, args[0] == "on") }
	case name == "playback" && len(args) == 0:
		do = func(cmd device.SonosCommander) error {
			state, err := cmd.Playback(ctx)
			if err == nil {
				fmt.Fprintln(c.stdout, state)
			}
			return err
		}
	default:
		return c.usage("usage: "+sonosUsage[name], 1)
	}
	err := c.find(ctx, true)
	if err == nil {
		err = do(c.sp.(device.SonosCommander))
	}
	if err != nil {
		return c.fail(err)
	}
	return 0
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// die says msg as the bash beam's die does: "beam: <msg>", exit 1.
func (b *beam) die(msg string) int {
	fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), msg)
	return 1
}

// speakerVoice is how a kind of speaker's Python tool worded things, kept byte for byte
// until one wording for every speaker comes (#99's open question 2).
type speakerVoice struct {
	tool      string // every message is "<tool>: ...": sonos.py's "sonos", speaker.py's "speaker"
	name      string // the speaker in the log's words: "the Sonos didn't answer"
	badVolume string // what a vol that isn't a level says
	badCode   int    // and its exit code
	twoParts  bool   // its line in beam status has the playback even when it didn't say it
	refuses   bool   // a vol past 100, with spaces or of more than three digits is bad too, as speaker.py had it; sonos.py held it to 100
}

// speakerPy is the voice of the kinds speaker.py drove.
func speakerPy(name string) speakerVoice {
	return speakerVoice{tool: "speaker", name: name, badVolume: "the volume is a number from 0 to 100", badCode: 2,
		refuses: true}
}

// speakerVoices are the voices of the kinds of speaker Go has.
var speakerVoices = map[string]speakerVoice{
	"sonos":     {tool: "sonos", name: "Sonos", badVolume: "usage: volume [0-100]", badCode: 1, twoParts: true},
	"heos":      speakerPy("HEOS speaker"),
	"musiccast": speakerPy("MusicCast speaker"),
}

// unsignedPattern and signedPattern are sonos.py's number(): Python's \d is any script's
// decimal digit (\p{Nd}), and whitespace around the number is allowed.
var (
	unsignedPattern = regexp.MustCompile(`^\p{Nd}+$`)
	signedPattern   = regexp.MustCompile(`^[+-]?\p{Nd}+$`)
)

// level is a volume as the kind's Python tool took it: digits only (so -5 isn't 0); held to
// 100 by sonos.py, refused past it by speaker.py.
func (v speakerVoice) level(s string) (int, bool) {
	if v.refuses {
		if !py.IsDigits(s) || utf8.RuneCountInString(s) > 3 {
			return 0, false
		}
		n, _ := saturated(s, 1000)
		return n, n <= 100
	}
	s = py.Strip(s)
	if !unsignedPattern.MatchString(s) {
		return 0, false
	}
	n, _ := saturated(s, 100)
	return n, true
}

// signedNumber is a step as sonos.py took it: digits, with + or - before them or not.
// It's sent as it is, however large, and the speaker says whether it takes it, as with
// sonos.py; only a number past ±9223372036854775807 (what an int holds), which sonos.py
// would send too, is refused here, as a usage error.
func signedNumber(s string) (int, bool) {
	s = py.Strip(s)
	if !signedPattern.MatchString(s) {
		return 0, false
	}
	neg := s[0] == '-'
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
	n, over := saturated(s, math.MaxInt)
	if over {
		return 0, false
	}
	if neg {
		n = -n
	}
	return n, true
}

// saturated is a string of decimal digits as a number, held to most (and true when it was).
func saturated(digits string, most int) (int, bool) {
	n := 0
	for _, r := range digits {
		d := py.DigitValue(r)
		if n > (most-d)/10 {
			return most, true
		}
		n = n*10 + d
	}
	return n, false
}
