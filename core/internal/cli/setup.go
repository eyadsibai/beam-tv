package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// beam setup: finds the TVs and speakers on the network, pairs them, names them and saves them;
// and beam firewall and wait-tv (firewall.go).
//
// What a device calls itself comes from the network. It's printed only as discover.Clean leaves
// it, saved only as config.Slug makes a name of it, and never in a command.

const setupHelp = `rimokon setup [ip] [--yes]  find the TVs and speakers on this network, pair them, name them, save them

rimokon setup --remote HOST --kind KIND [--name NAME]  contact only this TV, by address or DNS name.
Someone at the TV may need to approve pairing or enter a code.

Finds LG webOS, Samsung Tizen, Android/Google TVs and Roku receivers (control), Chromecasts and Nest
displays (Google Cast), any other DLNA TV (casting only), and speakers: Sonos, Denon/Marantz
(HEOS or IP Control) and Yamaha (MusicCast). An Android TV with Chromecast built-in is cast to over Google
Cast. On Linux with libcec's cec-client, it also offers the TV this computer is plugged into,
over HDMI-CEC. Set up one TV or all of them; run it again any time to add another. Nothing
found? The TV must be on and on the same network as this machine
(not a guest network); you can also give its address: rimokon setup 192.168.1.20, even when
it's on another network of your home that this machine can reach
For an LG with a saved, valid Developer Mode token, setup offers the weekly renewal timer.
--yes accepts that offer without prompting.
On Omarchy, without Rimokon's bar widget, it then offers to put it on the bar (asks first).
`

// findDevices is search; the unit tests have their own.
var findDevices = search

// setup is beam setup [ip]: its exit code.
func (b *beam) setup(ctx context.Context, args []string) int {
	if len(args) > 0 && args[0] != "--remote" && slices.Contains(args, "--kind") {
		args = append([]string{"--remote"}, args...)
	}
	if slices.Contains(args, "--remote") {
		return b.withSetupUndo(ctx, func(ctx context.Context) int {
			if e := b.remoteSetup(ctx, args); e != nil {
				var quit exitCode
				if errors.As(e, &quit) {
					return int(quit)
				}
				return b.failed(e)
			}
			return 0
		})
	}
	want := ""
	renewYes := false
	for _, arg := range args {
		if arg == "--yes" {
			renewYes = true
			continue
		}
		if want != "" {
			return b.die("usage: rimokon setup [ip] [--yes]")
		}
		var err error
		if want, err = wanted(arg); err != nil {
			return b.die(err.Error())
		}
	}
	return b.withSetupUndo(ctx, func(ctx context.Context) int {
		err := b.setUp(ctx, want, renewYes)
		var quit exitCode
		switch {
		case err == nil || ctx.Err() != nil: // a signal: stoppably says how beam ends
			return 0
		case errors.As(err, &quit): // said already
			return int(quit)
		}
		return b.failed(err)
	})
}

// exitCode is an error that's been said: how beam exits.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit %d", int(e)) }

func (b *beam) quit(format string, args ...any) error {
	return exitCode(b.die(fmt.Sprintf(format, args...)))
}

// setUp goes through setup's phases. What one has saved stays, whatever ends a later one; only a
// TV that isn't paired in the end is undone (orPutBack).
func (b *beam) setUp(ctx context.Context, want string, renewYes bool) error {
	found, quiet, err := b.lookFor(ctx, want)
	if err != nil {
		return err
	}
	s, err := config.Settings()
	if err != nil {
		return err
	}
	moved, doubtful, err := b.followSpeakers(ctx, s, found)
	if err != nil {
		return err
	}
	if moved {
		if s, err = config.Settings(); err != nil {
			return err
		}
	}
	hosts := speakerHosts(ctx, s, found)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	b.reportMissingSpeakers(s, hosts, found, want)
	switch {
	case len(found) == 0 && want != "":
		if quiet {
			b.advise(ctx, "", want, nil)
		}
		return b.quit("%s didn't answer as a TV or speaker. Is it on, and on this network?", discover.Clean(want))
	case len(found) == 0:
		if quiet {
			b.sayAdvice(device.NothingAnswered())
			return b.quit("no TV found; run rimokon setup again, or: rimokon setup <tv ip>")
		}
		return b.quit("no TV found. Turn the TV on, make sure it's on the same network (not a guest one), then try again, or: rimokon setup <tv ip>")
	}
	setUpAs := namesOf(s, hosts)
	tvs, speakers := sortOut(found, setUpAs)
	var names []string // of the TVs set up now
	if len(tvs) == 0 {
		fmt.Fprintln(b.stdout, "found speakers but no TV (a TV that's off doesn't answer)")
	} else if names, err = b.setUpTVs(ctx, tvs, s); err != nil {
		return err
	}
	b.nameGroupedRooms(found, setUpAs)
	if err := b.saveSpeakers(ctx, speakers, doubtful); err != nil {
		return err
	}
	asked, err := b.offerSpeakers(ctx, names)
	if err != nil {
		return err
	}
	if err := b.offerRenewal(ctx, names, renewYes); err != nil {
		return err
	}
	if err := b.offerFirewall(ctx, names); err != nil {
		return err
	}
	if err := b.adviseManaged(); err != nil {
		return err
	}
	if err := b.offerWidget(ctx); err != nil {
		return err
	}
	return b.summary(names, asked)
}

// lookFor finds the TVs and speakers on the network and the TV on this computer's HDMI-CEC: only
// what's at the address want, when there's one. quiet is search's.
func (b *beam) lookFor(ctx context.Context, want string) (found []discover.Device, quiet bool, err error) {
	fmt.Fprintln(b.stdout, "searching the network for TVs and speakers...")
	found, quiet, err = findDevices(ctx, want, b.stderr)
	if err != nil {
		return nil, false, err
	}
	found = append(found, b.onHDMI(ctx)...)
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if want != "" {
		found = slices.DeleteFunc(found, func(d discover.Device) bool { return !d.AtAddress(want) })
	}
	return found, quiet, nil
}

// sortOut is the TVs found, and the speakers that aren't set up yet.
func sortOut(found []discover.Device, setUpAs func(discover.Device) string) (tvs, speakers []discover.Device) {
	for _, d := range found {
		if !isSpeaker(d) {
			tvs = append(tvs, d)
		} else if setUpAs(d) == "" {
			speakers = append(speakers, d)
		}
	}
	return tvs, speakers
}

// adviseManaged says what to add to a config that another tool writes, which setup can't.
func (b *beam) adviseManaged() error {
	if !exists(config.ConfigFile()) || config.ConfigWritable() {
		return nil
	}
	learned, err := os.ReadFile(config.LearnedFile())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Fprintf(b.stdout, "\n%s is managed by another tool, so this was saved in %s.\n", config.ConfigFile(), config.LearnedFile())
	native, err := config.EncodeSettings(config.ParseSettings(string(learned)))
	if err != nil {
		fmt.Fprintln(b.stdout, "Review the learned devices with rimokon tvs and rimokon speakers before adding their tables to your config.")
		return nil
	}
	fmt.Fprintln(b.stdout, "To keep it with your config, put root keys before the first table and merge these fields into any existing tables:")
	for _, l := range strings.Split(strings.TrimSuffix(native, "\n"), "\n") {
		fmt.Fprintln(b.stdout, "  "+l)
	}
	return nil
}

// summary lists the TVs and says what to do next. names are those set up now, asked those whose
// speaker was asked about.
func (b *beam) summary(names, asked []string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	b.current(s.Value("BEAM_TV"))
	fmt.Fprintln(b.stdout)
	if err := config.ListTVs(false, b.stdout); err != nil {
		return err
	}
	fmt.Fprintln(b.stdout)
	switch {
	case len(names) > 1:
		fmt.Fprintf(b.stdout, "done. Commands go to %s; pick another with: rimokon -t <name> ..., or: rimokon use <name>\n", names[0])
	case len(asked) == 0:
		fmt.Fprintln(b.stdout, "done. No TV is set up yet to send its volume to a speaker: turn it on, then rimokon setup again")
	default:
		fmt.Fprintln(b.stdout, "done. Try: rimokon status")
	}
	return nil
}

// onHDMI are the HDMI-CEC adapters on this computer, as found devices: a TV plugged into one
// is controlled through it, with no network. Linux only, and only with libcec's cec-client.
// One adapter is offered as "auto", which keeps working if its device name changes, unless a
// TV is already saved under its port (so setup knows that TV again).
func (b *beam) onHDMI(ctx context.Context) []discover.Device {
	if _, err := exec.LookPath("cec-client"); err != nil {
		return nil
	}
	drv, err := device.Open(device.Config{Kind: "cec"})
	if err != nil {
		return nil
	}
	if s, ok := drv.(device.Supporter); ok && s.Supported() != nil {
		return nil
	}
	var out bytes.Buffer
	if err := drv.(device.ToolCommander).ToolCommand(ctx, "find", []string{"--json"}, &out); err != nil {
		return nil
	}
	var adapters []struct {
		Port string `json:"com_port"`
		Type string `json:"type"`
	}
	if json.Unmarshal(out.Bytes(), &adapters) != nil {
		return nil
	}
	if len(adapters) == 1 {
		saved := false
		if s, err := config.Settings(); err == nil {
			_, all := config.TVs(s)
			for _, tv := range all {
				saved = saved || tv.Value("kind") == "cec" && tv.Value("host") == adapters[0].Port
			}
		}
		if !saved {
			adapters[0].Port = "auto"
		}
	}
	var found []discover.Device
	for _, a := range adapters {
		found = append(found, discover.Device{IP: a.Port, Kind: "cec", Name: "HDMI-CEC", Model: discover.Clean(a.Type), CanControl: true})
	}
	return found
}

// cantSave is err, with the lines to add by hand where a config that only a shell reads can't
// safely be changed. Nothing of it was.
func (b *beam) cantSave(err error, lines ...string) error {
	if !errors.As(err, new(config.Unsafe)) {
		return err
	}
	code := b.failed(err)
	if text, convertErr := config.EncodeSettings(config.ParseSettings(strings.Join(lines, "\n"))); convertErr == nil && text != "" {
		fmt.Fprintf(b.stderr, "Add this to %s yourself, then run rimokon setup again:\n", config.ConfigFile())
		fmt.Fprint(b.stderr, text)
	}
	return exitCode(code)
}

// current makes name the TV that what runs after it here is for.
func (b *beam) current(name string) {
	s, err := config.Settings()
	tv := config.NewDict()
	if err == nil {
		if t, err := config.ResolveTV(name, s); err == nil && t != nil {
			tv = t
		}
	}
	os.Setenv("BEAM_TV", tv.Value("name"))
	os.Setenv("BEAM_TV_KIND", tv.Value("kind"))
	os.Setenv("BEAM_TV_HOST", tv.Value("host"))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
