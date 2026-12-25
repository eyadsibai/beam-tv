package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

const scheduleUsage = "usage: rimokon schedule add daily|weekdays|weekends HH:MM [--zone ZONE] [-t =TV|-s =SPEAKER] ACTION\n       rimokon schedule list [--json]\n       rimokon schedule disable|remove ID"

func (b *beam) scheduleCommand(ctx context.Context, args []string) int {
	// Arguments and device replies from a scheduled operation are never logged.
	b.logAs = "-"
	store := schedule.UserStore()
	timer := schedule.UserTimer(store.Dir, b.launcher(), false)
	bad := func(err error) int { fmt.Fprintln(b.stderr, naming.Command()+": "+err.Error()); return 2 }
	if len(args) == 0 {
		return bad(errors.New(scheduleUsage))
	}
	switch args[0] {
	case "add":
		if len(args) < 4 {
			return bad(errors.New(scheduleUsage))
		}
		zone := schedule.LocalZone()
		words := args[3:]
		if words[0] == "--zone" {
			if len(words) < 3 {
				return bad(errors.New(scheduleUsage))
			}
			zone, words = words[1], words[2:]
		} else if value, ok := strings.CutPrefix(words[0], "--zone="); ok {
			zone, words = value, words[1:]
		}
		rule, err := schedule.ParseRule(args[1], args[2], zone)
		if err != nil {
			return bad(err)
		}
		s, err := config.Settings()
		if err != nil {
			return b.failed(err)
		}
		plan, err := compileSchedule(s, schedule.Selection{}, words)
		if err != nil {
			return bad(err)
		}
		record, err := store.Add(ctx, rule, plan, time.Now(), func() error { return timer.Install(ctx) })
		if err != nil {
			return b.die(err.Error())
		}
		fmt.Fprintf(b.stdout, "added schedule %s, next %s (%s)\n", record.ID, rule.Next(record.Created, "").Format(time.RFC3339), rule.Zone)
		return 0
	case "list":
		if len(args) > 2 || len(args) == 2 && args[1] != "--json" {
			return bad(errors.New(scheduleUsage))
		}
		rows, err := store.List(ctx)
		if err != nil {
			return b.die(err.Error())
		}
		return b.showSchedules(rows, len(args) == 2)
	case "disable", "remove":
		if len(args) != 2 {
			return bad(errors.New(scheduleUsage))
		}
		if err := store.Change(ctx, args[1], args[0] == "remove", func(removeUnits bool) error {
			if removeUnits {
				return timer.Remove(ctx)
			}
			return timer.Stop(ctx)
		}); err != nil {
			return b.die(err.Error())
		}
		fmt.Fprintf(b.stdout, "%sd schedule %s\n", args[0], args[1])
		return 0
	}
	return bad(errors.New(scheduleUsage))
}

// scheduleWorker runs only through the private timer protocol so a rollback
// to an older Beam cannot dispatch a scene with the worker's name.
func (b *beam) scheduleWorker(ctx context.Context) int {
	b.logAs = "-"
	store := schedule.UserStore()
	timer := schedule.UserTimer(store.Dir, b.launcher(), true)
	if goruntime.GOOS != "linux" && goruntime.GOOS != "darwin" {
		return b.die("recurring schedules need Linux with a systemd user manager, or a Mac")
	}
	ctx, cancel := signal.NotifyContext(pair.ByItself(ctx), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if goruntime.GOOS == "darwin" { // systemd ends one that hangs by itself (TimeoutStartSec), launchd doesn't
		var ended context.CancelFunc
		ctx, ended = context.WithTimeout(ctx, 5*time.Minute)
		defer ended()
	}
	now := b.scheduleClock
	if now == nil {
		now = time.Now
	}
	worker := schedule.Worker{
		Store: store, Now: now, Run: runSchedulePlan,
		Review: func(plan schedule.Plan) (schedule.Plan, error) {
			settings, err := config.Settings()
			if err != nil {
				return plan, err
			}
			return refreshSchedule(settings, plan)
		},
		Stop: func() error { return timer.Stop(ctx) },
	}
	if err := worker.Tick(ctx); err != nil {
		return b.die("couldn't run Rimokon schedules")
	}
	return 0
}

type scheduleActionView struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Level   *int   `json:"level,omitempty"`
	App     string `json:"app,omitempty"`
}
type scheduleView struct {
	ID         string               `json:"id"`
	Days       string               `json:"days"`
	Time       string               `json:"time"`
	Zone       string               `json:"zone"`
	State      string               `json:"state"`
	Next       string               `json:"next,omitempty"`
	Scene      string               `json:"scene,omitempty"`
	Targets    []schedule.Selection `json:"targets"`
	Actions    []scheduleActionView `json:"actions"`
	LastClaim  string               `json:"last_claim,omitempty"`
	LastResult string               `json:"last_result,omitempty"`
}

func (b *beam) showSchedules(rows []schedule.Record, asJSON bool) int {
	views := make([]scheduleView, 0, len(rows))
	now := time.Now()
	settings, err := config.Settings()
	if err != nil {
		settings = nil
	}
	for _, r := range rows {
		state, next := scheduleState(settings, r, now)
		v := scheduleView{ID: r.ID, Days: r.Rule.Days, Time: r.Rule.Clock, Zone: r.Rule.Zone, State: state, Scene: r.Plan.Scene, LastClaim: r.LastClaim, LastResult: r.LastResult}
		if !next.IsZero() {
			v.Next = next.Format(time.RFC3339)
		}
		for _, a := range r.Plan.Actions {
			target := schedule.Selection{Type: a.Target.Type, Name: a.Target.Name}
			if !slices.Contains(v.Targets, target) {
				v.Targets = append(v.Targets, target)
			}
			view := scheduleActionView{Type: target.Type, Name: target.Name, Command: a.Command, App: a.App}
			if a.Command == "vol" || a.Command == "wait-tv" {
				level := a.Level
				view.Level = &level
			}
			v.Actions = append(v.Actions, view)
		}
		views = append(views, v)
	}
	if asJSON {
		if err := json.NewEncoder(b.stdout).Encode(views); err != nil {
			return 1
		}
		return 0
	}
	for _, v := range views {
		fmt.Fprintf(b.stdout, "%s  %s %s (%s)  %s", v.ID, v.Days, v.Time, v.Zone, v.State)
		if v.Scene != "" {
			fmt.Fprintf(b.stdout, "  scene %s", v.Scene)
		}
		for _, a := range v.Actions {
			fmt.Fprintf(b.stdout, "  %s %s %s", a.Type, a.Name, a.Command)
			if a.Level != nil {
				fmt.Fprintf(b.stdout, " %d", *a.Level)
			}
			if a.App != "" {
				fmt.Fprintf(b.stdout, " %s", a.App)
			}
		}
		if v.Next != "" {
			fmt.Fprintf(b.stdout, "  next %s", v.Next)
		}
		if v.LastResult != "" {
			fmt.Fprintf(b.stdout, "  last: %s", v.LastResult)
		}
		fmt.Fprintln(b.stdout)
	}
	return 0
}

// selector only accepts the name of a saved device; neither prefixes, defaults,
// address overrides nor a TV's linked speaker are implicit in a schedule.
func scheduleSelector(root schedule.Selection, words []string) (schedule.Selection, []string, error) {
	if len(words) == 0 {
		return root, words, nil
	}
	opt, name, inline := strings.Cut(words[0], "=")
	kind := ""
	switch opt {
	case "-t", "--tv":
		kind = "tv"
	case "-s", "--speaker":
		kind = "speaker"
	}
	if kind == "" {
		return root, words, nil
	}
	if inline {
		words = words[1:]
	} else {
		if len(words) < 2 {
			return root, nil, errors.New("a schedule needs an exact saved device name")
		}
		name, words = words[1], words[2:]
	}
	name = strings.TrimPrefix(name, "=")
	if !config.IsName(name) {
		return root, nil, errors.New("a schedule needs an exact saved device name")
	}
	return schedule.Selection{Type: kind, Name: name}, words, nil
}

func scheduleDevice(s *config.Dict, sel schedule.Selection) *config.Dict {
	switch sel.Type {
	case "tv":
		_, all := config.TVs(s)
		return all[sel.Name]
	case "speaker":
		_, all := config.Speakers(s)
		return all[sel.Name]
	}
	return nil
}
func targetOf(d *config.Dict, sel schedule.Selection) schedule.Target {
	identity := sleeptimer.TVOf(d)
	// The digest includes the receiver kind. For speakers that share one
	// address, the configured endpoint and room/zone distinguish receivers.
	digest := func(parts ...string) string {
		data, _ := json.Marshal(parts)
		hash := sha256.Sum256(data)
		return hex.EncodeToString(hash[:])
	}
	target := schedule.Target{Type: sel.Type, Name: sel.Name}
	if sel.Type == "speaker" {
		rest := []string{d.Value("port"), d.Value("pid"), d.Value("zone")}
		target.Revision = digest(append([]string{identity.Kind, identity.Host}, rest...)...)
		if mac := follow.MACOf(speakerKind(d), sel.Name, identity.Host); mac != "" {
			target.MACRevision = digest(append([]string{identity.Kind, mac}, rest...)...)
		}
	} else {
		target.Revision = digest(identity.Kind, identity.Host)
		mac := identity.MAC
		if mac == "" {
			mac = follow.MACOf(identity.Kind, sel.Name, identity.Host)
		}
		if !device.About(identity.Kind).NoNetwork && mac != "" {
			target.MACRevision = digest(identity.Kind, mac)
		}
	}
	return target
}

func sameScheduleAction(was, now schedule.Action) bool {
	return was.Target.Same(now.Target) && was.Command == now.Command && was.Level == now.Level && was.App == now.App && was.Text == now.Text
}

func bindScheduleAction(s *config.Dict, sel schedule.Selection, words []string) (schedule.Action, error) {
	d := scheduleDevice(s, sel)
	if d == nil || d.Value("name") != sel.Name {
		return schedule.Action{}, errors.New("choose an exact saved TV or speaker with -t =NAME or -s =NAME")
	}
	kind, host := d.Value("kind"), d.Value("host")
	if host == "" || strings.ContainsFunc(host, unicode.IsControl) || device.About(kind).NoNetwork && host == "auto" {
		return schedule.Action{}, errors.New("the scheduled device needs a saved address or explicit CEC adapter")
	}
	if sel.Type == "tv" && !device.Has(kind) || sel.Type == "speaker" && !device.HasSpeaker(kind) {
		return schedule.Action{}, errors.New("the scheduled device has an unsupported kind")
	}
	if sel.Type == "tv" && len(words) > 0 && words[0] == "tv" {
		words = words[1:]
	}
	if len(words) == 0 {
		return schedule.Action{}, errors.New("a schedule needs an action")
	}
	a := schedule.Action{Target: targetOf(d, sel), Command: words[0]}
	arg := words[1:]
	invalid := errors.New("unsupported scheduled action; see rimokon help schedule")
	switch a.Command {
	case "on", "off":
		if sel.Type != "tv" || !device.About(kind).Remote || len(arg) != 0 {
			return schedule.Action{}, invalid
		}
	case "mute", "unmute":
		if len(arg) != 0 {
			return schedule.Action{}, invalid
		}
	case "play", "pause", "stop":
		if sel.Type != "tv" || !device.About(kind).MediaKeys || len(arg) != 0 {
			return schedule.Action{}, invalid
		}
	case "vol", "volume":
		if len(arg) != 1 {
			return schedule.Action{}, invalid
		}
		level, err := strconv.Atoi(arg[0])
		if err != nil || level < 0 || level > 100 || strconv.Itoa(level) != arg[0] {
			return schedule.Action{}, invalid
		}
		a.Command, a.Level = "vol", level
	case "wait-tv":
		if sel.Type != "tv" || len(arg) > 1 {
			return schedule.Action{}, invalid
		}
		a.Level = 40
		if len(arg) == 1 {
			secs, err := strconv.Atoi(arg[0])
			if err != nil || secs < 1 || secs > 60 {
				return schedule.Action{}, invalid
			}
			a.Level = secs
		}
	case "app":
		if sel.Type != "tv" || len(arg) == 0 || !device.About(kind).OpensApps {
			return schedule.Action{}, invalid
		}
		app := apps.Find(strings.Join(arg, " "))
		if app == nil || len(app.IDs(kind)) == 0 {
			return schedule.Action{}, invalid
		}
		a.App = app.Label
	case "message":
		if sel.Type != "tv" || !device.About(kind).Casts() || len(arg) == 0 {
			return schedule.Action{}, invalid
		}
		if arg[0] == "--" {
			arg = arg[1:]
		} else if strings.HasPrefix(arg[0], "-") {
			return schedule.Action{}, errors.New("a scheduled message has only its text: no --over, and always the default look and length (put -- before text that starts with a dash)")
		}
		a.Text = strings.Join(arg, " ")
		if err := message.Check(message.Options{Text: a.Text}); err != nil {
			return schedule.Action{}, err
		}
	default:
		return schedule.Action{}, invalid
	}
	return a, nil
}

func readScheduledScene(name string) ([]byte, error) {
	if !schedule.SceneName(name) || isCommand(name) {
		return nil, errors.New("choose a named scene without a command name")
	}
	f, err := os.OpenFile(filepath.Join(scenesDir(), name), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("can't read the scheduled scene: %w", schedule.ErrUnavailable)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, schedule.ErrUnavailable
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("the scheduled scene must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return nil, schedule.ErrUnavailable
	}
	if len(data) > 65536 {
		return nil, errors.New("the scheduled scene is too large")
	}
	return data, nil
}

func sceneChoice(words []string) string {
	if len(words) == 2 && words[0] == "scene" {
		return words[1]
	}
	if len(words) == 1 && !isCommand(words[0]) && schedule.SceneName(words[0]) && isScene(words[0]) {
		return words[0]
	}
	return ""
}

func compileSchedule(s *config.Dict, root schedule.Selection, words []string) (schedule.Plan, error) {
	root, words, err := scheduleSelector(root, words)
	if err != nil {
		return schedule.Plan{}, err
	}
	plan := schedule.Plan{Root: root, Scene: sceneChoice(words)}
	if plan.Scene == "" {
		a, err := bindScheduleAction(s, root, words)
		if err != nil {
			return schedule.Plan{}, err
		}
		plan.Actions = []schedule.Action{a}
		return plan, nil
	}
	plan.Revisions = map[string]string{}
	var expand func(string, schedule.Selection, []string) error
	visits := 0
	expand = func(name string, sel schedule.Selection, stack []string) error {
		visits++
		if visits > 64 {
			return errors.New("too many scheduled scene expansions")
		}
		if len(stack) >= maxSceneDepth || slices.Contains(stack, name) {
			return errors.New("scheduled scene recursion is too deep or cyclic")
		}
		data, err := readScheduledScene(name)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		rev := hex.EncodeToString(digest[:])
		if previous, ok := plan.Revisions[name]; ok && previous != rev {
			return schedule.ErrChanged
		}
		plan.Revisions[name] = rev
		stack = append(slices.Clone(stack), name)
		for i, line := range strings.Split(string(data), "\n") {
			_, words, ok, err := sceneWords(line)
			if !ok {
				continue
			}
			if err == nil {
				var target schedule.Selection
				target, words, err = scheduleSelector(sel, words)
				if err == nil {
					if inner := sceneChoice(words); inner != "" {
						err = expand(inner, target, stack)
					} else {
						var a schedule.Action
						a, err = bindScheduleAction(s, target, words)
						if err == nil {
							plan.Actions = append(plan.Actions, a)
							if len(plan.Actions) > 64 {
								err = errors.New("too many scheduled actions")
							}
						}
					}
				}
			}
			if err != nil {
				return fmt.Errorf("scheduled scene line %d: %w", i+1, err)
			}
		}
		return nil
	}
	if err := expand(plan.Scene, root, nil); err != nil {
		return schedule.Plan{}, err
	}
	if len(plan.Actions) == 0 {
		return schedule.Plan{}, errors.New("the scheduled scene has no actions")
	}
	waits := 0
	for _, action := range plan.Actions {
		if action.Command == "wait-tv" {
			waits += action.Level
		}
	}
	if waits > 120 {
		return schedule.Plan{}, errors.New("the scheduled scene waits longer than the two-minute limit")
	}
	return plan, nil
}

func actionWords(a schedule.Action) []string {
	switch a.Command {
	case "vol", "wait-tv":
		return []string{a.Command, strconv.Itoa(a.Level)}
	case "app":
		return []string{a.Command, a.App}
	case "message":
		return []string{a.Command, "--", a.Text}
	default:
		return []string{a.Command}
	}
}
func validateSchedule(s *config.Dict, plan schedule.Plan) error {
	_, err := currentSchedule(s, plan)
	return err
}

// Refresh only a previously unknown identity observed at the exact saved
// address. Never replace a known digest or mutate any other plan field.
func refreshSchedule(s *config.Dict, plan schedule.Plan) (schedule.Plan, error) {
	fresh, err := currentSchedule(s, plan)
	if err != nil {
		return plan, err
	}
	plan.Actions = slices.Clone(plan.Actions)
	for i := range plan.Actions {
		old, current := &plan.Actions[i].Target, fresh.Actions[i].Target
		if old.MACRevision == "" && old.Revision == current.Revision {
			old.MACRevision = current.MACRevision
		}
	}
	return plan, nil
}

func currentSchedule(s *config.Dict, plan schedule.Plan) (schedule.Plan, error) {
	// Settings can still return learned devices while the user file is
	// absent. Never act on that partial snapshot or disarm the schedule.
	if _, err := os.Stat(config.ConfigFile()); err != nil {
		return plan, schedule.ErrUnavailable
	}
	if plan.Scene != "" {
		// Check every saved source, including implicit nested scenes which
		// would otherwise be mistaken for unknown commands while absent.
		missing := false
		for name, revision := range plan.Revisions {
			data, err := readScheduledScene(name)
			if errors.Is(err, schedule.ErrUnavailable) {
				missing = true
				continue
			}
			if err != nil {
				return plan, schedule.ErrChanged
			}
			digest := sha256.Sum256(data)
			if hex.EncodeToString(digest[:]) != revision {
				return plan, schedule.ErrChanged
			}
		}
		if missing {
			return plan, schedule.ErrUnavailable
		}
		fresh, err := compileSchedule(s, plan.Root, []string{"scene", plan.Scene})
		if errors.Is(err, schedule.ErrUnavailable) {
			return plan, schedule.ErrUnavailable
		}
		if err != nil || !maps.Equal(plan.Revisions, fresh.Revisions) || !slices.EqualFunc(plan.Actions, fresh.Actions, sameScheduleAction) {
			return plan, schedule.ErrChanged
		}
		return fresh, nil
	}
	if len(plan.Actions) != 1 {
		return plan, schedule.ErrChanged
	}
	a := plan.Actions[0]
	fresh, err := bindScheduleAction(s, schedule.Selection{Type: a.Target.Type, Name: a.Target.Name}, actionWords(a))
	if err != nil || !sameScheduleAction(a, fresh) {
		return plan, schedule.ErrChanged
	}
	return schedule.Plan{Actions: []schedule.Action{fresh}}, nil
}

// onlyScheduledEnv pins the host override to the saved address, so a driver
// never discovers or follows a process/global address override. Keep secrets
// in their usual pairing files. This runs only in a dedicated worker process.
func onlyScheduledEnv(d *config.Dict, typ string) (func(), error) {
	values := map[string]string{"BEAM_NO_DISCOVERY": "1", "BEAM_TV": "", "BEAM_TV_KIND": "", "BEAM_TV_HOST": "", "BEAM_SPEAKER": "", "BEAM_SONOS": "", "LGTV_HOST": "", "SAMSUNGTV_HOST": "", "ANDROIDTV_HOST": "", "CAST_HOST": "", "CECTV_ADAPTER": "", "BEAM_SONOS_PORT": "", "LGTV_DEBUG": "0", "BEAM_DEBUG": "0", "BEAM_LOG_DEBUG": "0"}
	kind, host := d.Value("kind"), d.Value("host")
	if typ == "tv" {
		values["BEAM_TV"], values["BEAM_TV_KIND"], values["BEAM_TV_HOST"] = d.Value("name"), kind, host
		if key := config.AddressVariable(kind); key != "" {
			values[key] = host
		}
	} else {
		values["BEAM_SPEAKER"] = d.Value("name")
	}
	old := map[string]*string{}
	for k := range values {
		if previous, ok := os.LookupEnv(k); ok {
			old[k] = &previous
		} else {
			old[k] = nil
		}
	}
	restore := func() {
		for k, v := range old {
			if v == nil {
				os.Unsetenv(k)
			} else {
				os.Setenv(k, *v)
			}
		}
	}
	for k, v := range values {
		if err := os.Setenv(k, v); err != nil {
			restore()
			return nil, err
		}
	}
	return restore, nil
}

func runSchedulePlan(ctx context.Context, plan schedule.Plan) error {
	return runSchedulePlanWithClock(ctx, plan, time.Now, runScheduleAction)
}

func runSchedulePlanWithClock(ctx context.Context, plan schedule.Plan, now func() time.Time, run func(context.Context, *config.Dict, schedule.Action) error) error {
	// Drop the monotonic component: the wall clock includes time asleep.
	deadline := now().Round(0).Add(2 * time.Minute)
	s, err := config.Settings()
	if err != nil {
		return schedule.ErrUnavailable
	}
	// Validate every leaf and scene revision before the first device operation.
	// Use this same snapshot for each action, with no default re-resolution.
	if err := validateSchedule(s, plan); err != nil {
		return err
	}
	for _, a := range plan.Actions {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !now().Round(0).Before(deadline) {
			return errors.New("scheduled scene exceeded its wall-clock limit")
		}
		d := scheduleDevice(s, schedule.Selection{Type: a.Target.Type, Name: a.Target.Name})
		// Capture the matching timer before sending off. A timer set or
		// replaced while the device answers is a separate user action.
		off := a.Target.Type == "tv" && a.Command == "off"
		var cancellation sleeptimer.Cancellation
		var captureErr error
		if off {
			cancellation, captureErr = sleeptimer.CaptureCancellation(a.Target.Name, sleeptimer.TVOf(d))
		}
		if err := run(ctx, d, a); errors.Is(err, schedule.ErrTVOff) {
			return schedule.ErrTVOff
		} else if err != nil {
			return errors.New("scheduled action failed")
		}
		if off && (captureErr != nil || cancellation.Cancel(ctx) != nil) {
			return schedule.ErrSleepCleanup
		}
	}
	return nil
}

func runScheduleAction(ctx context.Context, d *config.Dict, a schedule.Action) error {
	restore, err := onlyScheduledEnv(d, a.Target.Type)
	if err != nil {
		return err
	}
	defer restore()
	return runBoundAction(ctx, d, a)
}

// runBoundAction leaves the environment as it is, for a program that does other things
// meanwhile. Nothing is looked for: discovery has to be off, and the TV stays at its address.
func runBoundAction(ctx context.Context, d *config.Dict, a schedule.Action) error {
	if a.Target.Type == "speaker" {
		cfg, _ := speakerOf(d)
		cfg, err := follow.Speaker(ctx, cfg, true)
		if err != nil {
			return err
		}
		sp, err := device.OpenSpeaker(cfg)
		if err != nil {
			return err
		}
		switch a.Command {
		case "vol":
			return sp.SetVolume(ctx, device.VolumeChange{To: a.Level})
		case "mute", "unmute":
			return sp.Mute(ctx, a.Command == "mute")
		default:
			return errors.New("unsupported scheduled speaker action")
		}
	}
	cfg := device.Config{Name: d.Value("name"), Kind: d.Value("kind"), Host: d.Value("host"), Fields: map[string]string{}, Pinned: true}
	for _, k := range d.Keys() {
		cfg.Fields[k] = d.Value(k)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return err
	}
	if p, ok := drv.(device.Prompter); ok {
		p.PromptTo(io.Discard)
	}
	if a.Command == "on" {
		if w, ok := drv.(device.Waker); ok {
			_, err := w.Wake(ctx)
			return err
		}
	}
	if a.Command == "off" {
		if p, ok := drv.(device.PairedPowerOff); ok {
			_, err := p.TurnOffPaired(ctx)
			return err
		}
		if device.About(cfg.Kind).NoNetwork { // nothing to pair with first
			if p, ok := drv.(device.PowerOff); ok {
				_, err := p.TurnOff(ctx)
				return err
			}
		}
	}
	if a.Command == "wait-tv" {
		return waitScheduledTV(ctx, drv, time.Duration(a.Level)*time.Second)
	}
	if a.Command == "message" {
		c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard, logAs: "-"}, drv: drv, tv: cfg.Name, kind: cfg.Kind}
		to, err := c.messageTo(ctx, cfg, screenUsesCast(cfg.Kind, d))
		if err == nil {
			err = c.sendMessage(ctx, to, false, messageLasts, message.Options{Text: a.Text})
		}
		if k := device.KindOf(err); k == device.ErrOff || k == device.ErrUnreachable {
			return schedule.ErrTVOff
		}
		return err
	}
	session, err := drv.Connect(ctx, device.PairNever)
	if err != nil {
		return err
	}
	defer session.Close()
	switch a.Command {
	case "on", "off":
		return session.Power(ctx, a.Command == "on")
	case "vol":
		return session.SetVolume(ctx, device.VolumeChange{To: a.Level})
	case "mute", "unmute":
		return session.Mute(ctx, a.Command == "mute")
	case "play", "pause", "stop":
		if media, ok := session.(device.MediaKeys); ok {
			return media.Media(ctx, a.Command)
		}
	case "app":
		return scheduledApp(ctx, session, cfg.Kind, a.App)
	}
	return errors.New("unsupported scheduled action")
}
func waitScheduledTV(ctx context.Context, drv device.Driver, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s, err := drv.Connect(ctx, device.PairNever)
		if err == nil {
			// HDMI-CEC's and DLNA's sessions are made without contacting the TV: they have no port to
			// connect to. Other drivers already require a receiver's reply when connecting.
			if len(device.About(drv.Info().Kind).Ports) == 0 {
				_, err = s.Status(ctx)
			}
			s.Close()
			if err == nil {
				return ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
func scheduledApp(ctx context.Context, session device.Session, kind, name string) error {
	app := apps.Find(name)
	if app == nil {
		return errors.New("unknown scheduled app")
	}
	if resolver, ok := session.(device.AppResolver); ok {
		a, err := resolver.Resolve(ctx, []string{app.Label})
		if err != nil {
			return err
		}
		return session.Launch(ctx, a, nil)
	}
	about, ids := device.About(kind), app.IDs(kind)
	if about.OpensApps && !about.ListsApps && len(ids) > 0 {
		return session.Launch(ctx, device.App{ID: ids[0], Name: app.Label}, nil)
	}
	installed, err := session.Apps(ctx)
	if err != nil {
		return err
	}
	for _, a := range installed {
		if slices.Contains(app.IDs(kind), a.ID) {
			return session.Launch(ctx, a, nil)
		}
	}
	return errors.New("scheduled app isn't installed")
}
