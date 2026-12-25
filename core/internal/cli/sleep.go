package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

// beam tv off --in <time> and --cancel: the sleep timer (internal/sleeptimer), for the TV it's
// set for, whichever is the current one by then.

// sleepArgs is what follows off in beam off --in ... and beam tv off --in ..., or --cancel; ok is
// false for any other command.
func sleepArgs(words []string) (args []string, ok bool) {
	if len(words) > 0 && words[0] == "tv" {
		words = words[1:]
	}
	if len(words) == 0 || words[0] != "off" || !sleepTimer(words[1:]) {
		return nil, false
	}
	return words[1:], true
}

// sleepOf sets or cancels the timer of the TV tv.
func (b *beam) sleepOf(ctx context.Context, tv *config.Dict, args []string) int {
	name := tv.Value("name")
	if name == "" {
		return b.die(errNoTV.Error())
	}
	length, given := strings.CutPrefix(args[0], "--in=")
	switch {
	case args[0] == "--cancel":
		if len(args) != 1 {
			return b.die("usage: rimokon tv off --cancel")
		}
		there, err := sleeptimer.Cancel(ctx, name)
		if err != nil {
			return b.die(err.Error())
		}
		if there {
			fmt.Fprintf(b.stdout, "cancelled %s's sleep timer\n", name)
		} else {
			fmt.Fprintf(b.stdout, "%s has no sleep timer\n", name)
		}
		return 0
	case given:
		if len(args) != 1 {
			return b.die("usage: rimokon tv off --in <time>")
		}
	default:
		if len(args) != 2 {
			return b.die("usage: rimokon tv off --in <time>   (90s, 45m, 1h30m, or a number of minutes)")
		}
		length = args[1]
	}
	switch kind := sleeptimer.TVOf(tv).Kind; {
	case !device.Has(kind):
		return b.die(fmt.Sprintf("TV '%s' has an unknown kind '%s' (%s)", name, kind, config.OneOf(config.OwnKinds)))
	case device.About(kind).Remote:
	case device.About(kind).Cast == device.ByGoogleCast:
		return b.die(name + " is a Google Cast device, which rimokon can't turn off")
	default:
		return b.die(name + " is set up for casting only, so rimokon can't turn it off")
	}
	secs, err := sleeptimer.Parse(length)
	if err != nil {
		fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
		return 2
	}
	when, err := sleeptimer.Set(ctx, name, sleeptimer.TVOf(tv), secs, b.launcher())
	if err != nil {
		return b.die(err.Error())
	}
	fmt.Fprintf(b.stdout, "%s turns off in %s, at %s (cancel: rimokon -t %s tv off --cancel)\n",
		name, sleeptimer.Human(secs), when.Format("15:04"), name)
	return 0
}

// sleepHidden is beam --sleep-timer ..., which nobody types: fire, wait and off, which a timer
// runs with its token and which do nothing with another, and status [--json] and cancel <tv>,
// for what the bash beam still does itself.
func (b *beam) sleepHidden(ctx context.Context, args []string) int {
	b.logAs = "-"
	switch {
	case len(args) == 1 && args[0] == schedule.WorkerVerb:
		return b.scheduleWorker(ctx)
	case len(args) == 3 && args[0] == "fire":
		return sleeptimer.Fire(ctx, args[1], args[2], os.Stderr)
	case len(args) == 3 && args[0] == "wait":
		return sleeptimer.Wait(ctx, args[1], args[2], os.Stderr)
	case len(args) == 3 && args[0] == "off" && args[2] != "":
		return b.sleepOff(ctx, args[1], args[2])
	case len(args) == 2 && args[0] == "off":
		return b.sleepOff(ctx, args[1], "")
	case len(args) == 2 && args[0] == "cancel":
		if _, err := sleeptimer.Cancel(ctx, args[1]); err != nil {
			return b.die(err.Error())
		}
		return 0
	case len(args) == 2 && args[0] == "status" && args[1] == "--json":
		fmt.Fprint(b.stdout, jqDump(b.sleeping(ctx)))
		return 0
	case len(args) == 1 && args[0] == "status":
		for _, t := range b.timers(ctx) {
			fmt.Fprintf(b.stdout, "%s turns off in %s\n", t.TV, sleeptimer.Human(t.In))
		}
		return 0
	}
	return 2
}

// timers are the sleep timers that are running, but not one set for another TV than has its name
// now: that one will turn nothing off.
func (b *beam) timers(ctx context.Context) []sleeptimer.Left {
	var list []sleeptimer.Left
	for _, t := range sleeptimer.List(ctx, b.launcher(), named) {
		if is := named(t.TV); is != nil && (t.Is == nil || t.Is.Same(*is)) {
			list = append(list, t)
		}
	}
	return list
}

// sleeping is the timers as beam status --json has them: {tv: {"sleep_at", "sleep_in"}}.
func (b *beam) sleeping(ctx context.Context) *py.Object {
	all := py.NewObject()
	for _, t := range b.timers(ctx) {
		all.Set(t.TV, py.NewObject().Set("sleep_at", t.At).Set("sleep_in", py.Number(fmt.Sprint(t.In))))
	}
	return all
}

// launcher is the stable executable a sleep timer runs when its time comes.
func (b *beam) launcher() string {
	for _, path := range []string{b.startedAs, b.beamPath()} {
		if st, err := os.Stat(path); err == nil && !st.IsDir() && filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}

// named is the TV that has exactly this name now, as a sleep timer knows it; nil when none has.
func named(name string) *sleeptimer.TV {
	s, err := config.Settings()
	if err != nil {
		return nil
	}
	if _, all := config.TVs(s); all[name] != nil {
		is := sleeptimer.TVOf(all[name])
		return &is
	}
	return nil
}

// sleepOff turns off the TV that the timer with this token was set for, when the one called name
// is still that TV; otherwise no TV gets anything (exit 2). It goes by the settings as it reads
// them now, once. With no token the timer is the Python sleep.py's (Beam 0.8.0 and older), which
// only knew the name.
func (b *beam) sleepOff(ctx context.Context, name, token string) int {
	b.words, b.logAs = []string{"tv", "off"}, ""
	// The worker's stderr goes to the service manager's journal, where setting values
	// don't belong. Restore the previous environment for a caller that continues.
	if previous, set := os.LookupEnv(config.RedactSettingValuesEnv); set {
		defer os.Setenv(config.RedactSettingValuesEnv, previous)
	} else {
		defer os.Unsetenv(config.RedactSettingValuesEnv)
	}
	os.Setenv(config.RedactSettingValuesEnv, "1")
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		// Until the settings can be read, we cannot tell whether the TV was replaced.
		// Retain ordinary retries for a repairable error, but migration requires the user.
		if status := b.failed(err); status == config.LegacyConfigExit {
			return status
		}
		return 1
	}
	s := snapshot.Values
	_, all := config.TVs(s)
	tv := all[name]
	why := ""
	if tv == nil {
		why = "its TV isn't set up any more"
	} else if token != "" {
		was, ok := sleeptimer.Current(name, token)
		if !ok { // cancelled just now
			b.logAs = "-"
			return 0
		}
		if !was.Same(sleeptimer.TVOf(tv)) {
			why = "its TV's name is another TV's now"
		}
	}
	if why != "" {
		fmt.Fprintf(b.stderr, "%s: the sleep timer turned nothing off: %s\n", naming.Command(), why)
		b.logAs = "-"
		rimokonlog.LogSafe("sleep", "WARN", "the sleep timer turned nothing off: "+why, "")
		return 2
	}
	is := sleeptimer.TVOf(tv)
	b.exportSnapshot(snapshot.Environment, tv)
	// This TV, not the settings' current one: what the driver learns is saved for it
	os.Setenv("BEAM_TV", name)
	os.Setenv("BEAM_TV_KIND", is.Kind)
	os.Setenv("BEAM_TV_HOST", tv.Value("host"))
	cfg := device.Config{Name: name, Kind: is.Kind, Host: tv.Value("host"), Fields: map[string]string{}}
	for _, k := range tv.Keys() {
		cfg.Fields[k] = tv.Value(k)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return b.die(err.Error())
	}
	b.settings, b.byItself = s, true
	c := &command{beam: b, drv: drv, tv: name, kind: cfg.Kind, timer: true}
	return c.dispatch(pair.ByItself(ctx), opOff, nil, tv, "off", true)
}
