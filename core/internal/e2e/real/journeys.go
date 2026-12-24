//go:build linux || darwin

package real

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type journey struct {
	name string
	run  func(context.Context, *runner, io.Writer) error
}

var directedJourneys = []journey{
	{"volume_up_down_set", volumeUpDownSet},
	{"mute_and_unmute", muteAndUnmute},
	{"sleep_timer_set_and_cancel", sleepTimerCancel},
	{"apps_list_open_and_close", appsListOpenClose},
	{"inputs_list_switch_and_back", inputsListSwitchBack},
	{"key_presses", keyPresses},
	{"remote_in_a_terminal", remoteInTerminal},
	{"notify", notify},
	{"notify_in_arabic", notifyArabic},
	{"device_first_t_beam_tv_and_use", deviceFirst},
	{"web_tvs_needs_the_token", webTVsNeedsToken},
	{"youtube_search_on_tv", youtubeSearch},
	{"private_input_stays_out_of_the_log", privateInput},
	// The casts come before the power journeys: right after a wake the
	// LG's DLNA renderer takes 30-40 s to answer (#606), which the one
	// cast after them is for.
	{"cast_a_file_and_stop", castFile},
	{"cast_a_queue_next_jump_and_prev", castQueue},
	{"cast_a_link_and_stop", castLink},
	{"cast_a_broadcast_and_stop", castBroadcast},
	{"web_cast_with_the_token", webCast},
	{"power_off_then_status_and_pipe_say_off", powerOffAndWake},
	{"power_on_with_wake_on_lan", powerOffAndWake},
	{"sound_right_after_wake_on_lan", soundRightAfterWake},
	{"cast_right_after_wake_on_lan", castRightAfterWake},
}

type skipped struct{ reason string }

func (s skipped) Error() string { return s.reason }

func (r *runner) need(ok bool, reason string) error {
	if ok {
		return nil
	}
	if r.strict {
		return errors.New(reason + " (RIMOKON_CONTRACT_STRICT is set)")
	}
	return skipped{reason}
}

func expect(ok bool, what string) error {
	if ok {
		return nil
	}
	return errors.New(what)
}

func waitFor(ctx context.Context, limit time.Duration, what string, condition func(context.Context) (bool, error)) error {
	deadline, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for deadline.Err() == nil {
		ok, err := condition(deadline)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-deadline.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("timed out after %v waiting for %s", limit, what)
}

func (r *runner) waitTV(ctx context.Context, limit time.Duration, what string, condition func(statusSnapshot) bool) error {
	return waitFor(ctx, limit, what, func(ctx context.Context) (bool, error) {
		tv, err := r.status(ctx)
		return err == nil && condition(tv), err
	})
}

func (r *runner) waitVolume(ctx context.Context, value int) error {
	return r.waitTV(ctx, 20*time.Second, "the volume to change", func(tv statusSnapshot) bool {
		return tv.Volume != nil && *tv.Volume == value
	})
}

func (r *runner) waitMute(ctx context.Context, value bool) error {
	return r.waitTV(ctx, 20*time.Second, "mute to change", func(tv statusSnapshot) bool {
		return tv.Muted != nil && *tv.Muted == value
	})
}

func (r *runner) waitApp(ctx context.Context, limit time.Duration, app string) error {
	return r.waitTV(ctx, limit, "the requested app on screen", func(tv statusSnapshot) bool { return tv.App == app })
}

func volumeUpDownSet(ctx context.Context, r *runner, _ io.Writer) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	if tv.Volume == nil {
		return errors.New("the TV didn't report its volume")
	}
	original := *tv.Volume
	base := min(max(original, 2), 98)
	if base != original {
		if err = r.Run(ctx, "vol", strconv.Itoa(base)); err != nil {
			return err
		}
	}
	for _, step := range []struct {
		arg   string
		level int
	}{{"up", base + 1}, {"down", base}, {strconv.Itoa(base + 2), base + 2}} {
		if err = r.Run(ctx, "vol", step.arg); err != nil {
			return err
		}
		if err = r.waitVolume(ctx, step.level); err != nil {
			return err
		}
	}
	result, err := r.ok(ctx, "vol")
	if err != nil {
		return err
	}
	fields := strings.Fields(result.Out)
	if len(fields) < 2 || fields[0] != "volume:" || fields[1] != strconv.Itoa(base+2) {
		return errors.New("beam vol did not report the set volume")
	}
	tv, err = r.status(ctx)
	if err != nil {
		return err
	}
	if tv.Volume == nil || *tv.Volume != base+2 {
		return errors.New("status did not report the set volume")
	}
	if err = r.Run(ctx, "vol", strconv.Itoa(original)); err != nil {
		return err
	}
	return r.waitVolume(ctx, original)
}

func muteAndUnmute(ctx context.Context, r *runner, diagnostic io.Writer) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	if tv.Muted == nil {
		return errors.New("the TV didn't report mute")
	}
	original := *tv.Muted
	started := time.Now()
	if err = r.Run(ctx, "mute"); err != nil {
		return err
	}
	fmt.Fprintf(diagnostic, "e2e: beam mute took %.3fs\n", time.Since(started).Seconds())
	if err = r.waitMute(ctx, true); err != nil {
		return err
	}
	result, err := r.ok(ctx, "vol")
	if err != nil {
		return err
	}
	if err = expect(strings.Contains(result.Out, "(muted)"), "beam vol did not say muted"); err != nil {
		return err
	}
	tv, err = r.status(ctx)
	if err != nil {
		return err
	}
	if err = expect(tv.Muted != nil && *tv.Muted, "status did not say muted"); err != nil {
		return err
	}
	started = time.Now()
	if err = r.Run(ctx, "unmute"); err != nil {
		return err
	}
	fmt.Fprintf(diagnostic, "e2e: beam unmute took %.3fs\n", time.Since(started).Seconds())
	if err = r.waitMute(ctx, false); err != nil {
		return err
	}
	result, err = r.ok(ctx, "vol")
	if err != nil {
		return err
	}
	if err = expect(!strings.Contains(result.Out, "muted"), "beam vol still says muted"); err != nil {
		return err
	}
	if original {
		return r.Run(ctx, "mute")
	}
	return nil
}

func sleepTimerCancel(ctx context.Context, r *runner, diagnostic io.Writer) error {
	name := r.selection.TV.Name
	result, err := r.ok(ctx, "tv", "off", "--cancel")
	if err != nil {
		return err
	}
	if result.Out != name+" has no sleep timer\n" {
		return errors.New("beam did not say the selected TV has no sleep timer")
	}
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	if err = expect(tv.SleepIn == nil, "status still has a sleep timer"); err != nil {
		return err
	}
	// In the scratch a timer is a process of Beam's that waits, which the
	// scratch's watchdog stops even if this run is killed. On a Mac that
	// can't be made sure of, so a timer isn't set there.
	if runtime.GOOS != "linux" {
		fmt.Fprintln(diagnostic, "e2e: not setting a sleep timer: only on Linux is it sure to be stopped if this run is killed")
		return nil
	}
	// The timer's own process turns the TV off when it fires, even if this
	// run stalls before cancelling it: only with leave to wake the TV again.
	if err := sleepTimerAllowed(r); err != nil {
		return err
	}
	result, err = r.ok(ctx, "tv", "off", "--in", "2m")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(result.Out, name+" turns off in 2 min") {
		return fmt.Errorf("beam tv off --in 2m didn't say when the TV turns off: %q", r.diagnostic(result))
	}
	if tv, err = r.status(ctx); err != nil {
		return err
	}
	if err = sleepArmed(tv, 120); err != nil {
		return err
	}
	if result, err = r.ok(ctx, "tv", "off", "--cancel"); err != nil {
		return err
	}
	if result.Out != "cancelled "+name+"'s sleep timer\n" {
		return errors.New("beam tv off --cancel didn't say it cancelled the timer")
	}
	if tv, err = r.status(ctx); err != nil {
		return err
	}
	return sleepCancelled(tv)
}

// sleepArmed: status has the timer, due within limit seconds.
func sleepArmed(tv statusSnapshot, limit int) error {
	if tv.SleepIn == nil || *tv.SleepIn <= 0 || *tv.SleepIn > limit {
		return fmt.Errorf("status didn't have the sleep timer due within %ds", limit)
	}
	return nil
}

// sleepCancelled: status has no timer, and the TV is still on.
func sleepCancelled(tv statusSnapshot) error {
	if tv.SleepIn != nil {
		return errors.New("status still has the cancelled sleep timer")
	}
	return expect(tv.IsOn(), "the TV isn't on after its sleep timer was cancelled")
}

func appsListOpenClose(ctx context.Context, r *runner, _ io.Writer) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	before := tv.App
	result, err := r.ok(ctx, "tv", "apps", "--json")
	if err != nil {
		return err
	}
	var apps []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err = json.Unmarshal([]byte(result.Out), &apps); err != nil {
		return errors.New("beam tv apps did not return the app list")
	}
	name := ""
	for _, app := range apps {
		if app.ID == browserApp {
			name = app.Name
			break
		}
	}
	if name == "" {
		return skipped{"this TV has no Web Browser app (the built-in app these tests open and close)"}
	}
	if before == browserApp {
		return skipped{"the TV's Web Browser is already on screen; open something else, then run this again"}
	}
	result, err = r.ok(ctx, "tv", "apps")
	if err != nil {
		return err
	}
	if !strings.Contains(result.Out, name) {
		return errors.New("the browser was absent from the plain app list")
	}
	if err = r.Run(ctx, "apps"); err != nil {
		return err
	}
	result, err = r.ok(ctx, "tv", "app", browserApp)
	if err != nil {
		return err
	}
	if result.Out != "launched "+name+"\n" {
		return errors.New("beam did not report launching the Web Browser")
	}
	if err = r.waitApp(ctx, 20*time.Second, browserApp); err != nil {
		return err
	}
	tv, err = r.status(ctx)
	if err != nil {
		return err
	}
	if tv.App != browserApp {
		return errors.New("status did not show the Web Browser")
	}
	result, err = r.ok(ctx, "tv", "close", browserApp)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(result.Out, "closed "+name+"\n") {
		return errors.New("beam did not report closing the Web Browser")
	}
	return r.waitApp(ctx, 20*time.Second, before)
}

var inputLine = regexp.MustCompile(`^(HDMI_\d)\b`)

func inputsListSwitchBack(ctx context.Context, r *runner, _ io.Writer) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	before := tv.App
	result, err := r.ok(ctx, "tv", "input")
	if err != nil {
		return err
	}
	var inputs, plugged []string
	for line := range strings.Lines(result.Out) {
		m := inputLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		inputs = append(inputs, m[1])
		if !strings.Contains(line, "nothing connected") {
			plugged = append(plugged, m[1])
		}
	}
	if len(inputs) == 0 {
		return errors.New("the TV did not report HDMI inputs")
	}
	target := ""
	for _, id := range append(plugged, inputs...) {
		if "com.webos.app."+strings.ToLower(strings.ReplaceAll(id, "_", "")) != before {
			target = id
			break
		}
	}
	if target == "" {
		return errors.New("the TV did not report another HDMI input")
	}
	number := strings.TrimPrefix(target, "HDMI_")
	app := hdmiApp + number
	// By number, then by its id as typed (hdmi_2), which must say the same.
	for _, name := range []string{number, strings.ToLower(target)} {
		result, err = r.ok(ctx, "tv", "input", name)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(result.Out, "switched to "+target) {
			return errors.New("beam tv input " + name + " did not report switching to " + target)
		}
	}
	if err = r.waitApp(ctx, 20*time.Second, app); err != nil {
		return err
	}
	tv, err = r.status(ctx)
	if err != nil {
		return err
	}
	if tv.App != app {
		return errors.New("status did not report the new input")
	}
	if strings.HasPrefix(before, hdmiApp) {
		err = r.Run(ctx, "tv", "input", strings.TrimPrefix(before, hdmiApp))
	} else {
		err = r.Run(ctx, "tv", "app", before)
	}
	if err != nil {
		return err
	}
	return r.waitApp(ctx, 20*time.Second, before)
}

func keyPresses(ctx context.Context, r *runner, diagnostic io.Writer) error {
	if err := r.keyFocus(ctx, diagnostic); err != nil {
		return err
	}
	for _, args := range [][]string{{"tv", "key", "RIGHT", "LEFT", "UP", "DOWN"}, {"tv", "key", "HOME"}, {"tv", "key", "BACK"}} {
		if err := r.Run(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

func notify(ctx context.Context, r *runner, _ io.Writer) error {
	return r.Run(ctx, "tv", "notify", "beam e2e test")
}

func deviceFirst(ctx context.Context, r *runner, _ io.Writer) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	if tv.Volume == nil {
		return errors.New("the TV didn't report its volume")
	}
	original := *tv.Volume
	base := min(max(original, 2), 98)
	name := r.selection.TV.Name
	result, err := r.ok(ctx, "-t", name, "status")
	if err != nil {
		return err
	}
	if !strings.Contains(result.Out, "power:") {
		return errors.New("named TV status did not show its power")
	}
	prefix := name
	if len(prefix) > 1 {
		prefix = prefix[:len(prefix)-1]
	}
	for _, step := range []struct {
		args  []string
		env   map[string]string
		level int
	}{
		{[]string{"-t", prefix, "vol", strconv.Itoa(base + 1)}, nil, base + 1},
		{[]string{"-t", name, "vol", strconv.Itoa(base - 1)}, nil, base - 1},
		{[]string{"vol", strconv.Itoa(base + 2)}, map[string]string{"BEAM_TV": name}, base + 2},
	} {
		result, err = r.beamResult(ctx, 90*time.Second, step.env, step.args...)
		if err != nil {
			return err
		}
		if result.Code != 0 {
			return errors.New("selected TV volume command failed")
		}
		if err = r.waitVolume(ctx, step.level); err != nil {
			return err
		}
	}
	result, err = r.ok(ctx, "use", name)
	if err != nil {
		return err
	}
	if result.Out != "commands now go to "+name+"\n" {
		return errors.New("beam use did not select the saved TV")
	}
	if err = r.Run(ctx, "vol", strconv.Itoa(original)); err != nil {
		return err
	}
	return r.waitVolume(ctx, original)
}

func youtubeSearch(ctx context.Context, r *runner, _ io.Writer) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	return offYouTube(ctx, r, tv.App, func(start string) error {
		result, err := r.beamResult(ctx, 120*time.Second, nil, "youtube", "search", "--on-tv", searchText)
		if err != nil {
			return err
		}
		if result.Code != 0 || result.Out != "the results are on the TV: pick one with the arrows\n" {
			return errors.New("the native YouTube search did not report results on the TV")
		}
		if err = r.waitApp(ctx, 30*time.Second, youtubeApp); err != nil {
			return err
		}
		if err = r.Run(ctx, "tv", "close", "youtube"); err != nil {
			return err
		}
		return r.waitApp(ctx, 30*time.Second, start)
	})
}

func standbyPower(power string) bool {
	switch strings.ToLower(power) {
	case "active standby", "standby", "suspend", "off", "power off":
		return true
	default:
		return false
	}
}

func sleepTimerAllowed(r *runner) error {
	var skip skipped
	if err := r.canPowerCycle(); errors.As(err, &skip) {
		return skipped{"no timer was set before, and none is set now, as a stalled run would leave the TV off: " + skip.reason}
	}
	return nil
}

// canPowerCycle: a generic run turns the TV off only when it may wake it again.
func (r *runner) canPowerCycle() error {
	if r.intent.generic && !r.intent.wake {
		return skipped{"real LG power journeys require RIMOKON_E2E_WOL=1 to wake the exact saved TV"}
	}
	if r.intent.generic && r.selection.TV.MAC == "" {
		return skipped{"the TV's MAC isn't saved, so it couldn't be woken again"}
	}
	return nil
}

func powerOffAndWake(ctx context.Context, r *runner, _ io.Writer) error {
	if err := r.canPowerCycle(); err != nil {
		return err
	}
	if err := r.Run(ctx, "off"); err != nil {
		return err
	}
	if err := r.waitTV(ctx, 30*time.Second, "the TV to turn off", func(tv statusSnapshot) bool { return !tv.IsOn() }); err != nil {
		return err
	}
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	if tv.On {
		return errors.New("status still says the TV is on")
	}
	result, err := r.ok(ctx, "status")
	if err != nil {
		return err
	}
	if !tv.Reachable {
		if !strings.Contains(result.Err, "not reachable") || !strings.Contains(result.Err, "Is it on?") || tv.Volume != nil {
			return errors.New("status did not report the unreachable TV")
		}
	} else if !standbyPower(tv.Power) || !strings.Contains(result.Out, "power:   "+tv.reportedPower+"\n") {
		return errors.New("status did not report the TV's standby state")
	}
	if err = r.pipeOff(ctx, tv.Reachable); err != nil {
		return err
	}
	if err = volFailsFast(ctx, r, tv.Reachable); err != nil {
		return err
	}
	result, err = r.ok(ctx, "on")
	if err != nil {
		return err
	}
	if !strings.Contains(result.Out, "wake packet sent") {
		return errors.New("beam on did not report a wake packet")
	}
	result, err = r.beamResult(ctx, 60*time.Second, nil, "wait-tv", "40")
	if err != nil {
		return err
	}
	if result.Code != 0 || !strings.Contains(result.Out, "waiting for the TV") {
		return errors.New("beam wait-tv did not wait for the TV")
	}
	if err = r.waitTV(ctx, 40*time.Second, "the TV to come on", func(tv statusSnapshot) bool { return tv.IsOn() }); err != nil {
		return err
	}
	tv, err = r.status(ctx)
	if err != nil {
		return err
	}
	if !tv.Reachable || !tv.On || tv.Power != "Active" {
		return errors.New("status did not report the awakened TV")
	}
	result, err = r.ok(ctx, "status")
	if err != nil {
		return err
	}
	return expect(strings.Contains(result.Out, "power:   Active"), "beam status did not say Active")
}

func (r *runner) pipeOff(ctx context.Context, reachable bool) (err error) {
	p, err := r.start(ctx, []string{"tv", "pipe"}, nil, childIO{keepInput: true})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, p.stop()) }()
	limit := 5 * time.Second
	if reachable {
		limit = 15 * time.Second
	}
	err = waitFor(ctx, limit, "the pipe's power line", func(context.Context) (bool, error) {
		out := p.output()
		if !reachable {
			line, _, found := strings.Cut(out, "\n")
			if !found {
				return false, nil
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(line), &got); err != nil {
				return false, err
			}
			return len(got) == 1 && got["power"] == "off", nil
		}
		for line := range strings.Lines(out) {
			var data map[string]any
			if json.Unmarshal([]byte(line), &data) == nil {
				if power, ok := data["power"].(string); ok {
					return standbyPower(power), nil
				}
			}
		}
		return false, nil
	})
	return err
}

// standbyWait is how long sound_right_after_wake_on_lan leaves the TV off,
// for it to reach its deeper standby; the tests shorten it.
var standbyWait = 60 * time.Second

// soundRightAfterWake: off for a minute, beam on, beam wait-tv, then at
// once vol (at the level it had), mute, unmute and status. An LG can say
// Active and still refuse audio calls just after it wakes (#479: error
// 19). One refusal may happen, said in a line; none may take more than
// 30 s (no retry loop), and the TV must end on, unmuted, at its level.
func soundRightAfterWake(ctx context.Context, r *runner, diagnostic io.Writer) error {
	return soundRightAfterWakeWith(ctx, r, diagnostic, nil, nil)
}

// soundRightAfterWakeWith runs whileOff once the TV is off, and woken once
// the commands after the wake are done: the tests make the simulator refuse
// audio calls in between.
func soundRightAfterWakeWith(ctx context.Context, r *runner, diagnostic io.Writer, whileOff, woken func() error) error {
	if err := r.canPowerCycle(); err != nil {
		return err
	}
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	if tv.Volume == nil {
		return skipped{"the TV didn't say its volume"}
	}
	level := *tv.Volume
	if err = r.Run(ctx, "off"); err != nil {
		return err
	}
	if err = r.waitTV(ctx, 30*time.Second, "the TV to turn off", func(tv statusSnapshot) bool { return !tv.IsOn() }); err != nil {
		return err
	}
	if whileOff != nil {
		if err = whileOff(); err != nil {
			return err
		}
	}
	if err = r.pause(ctx, standbyWait); err != nil {
		return err
	}
	if _, err = r.ok(ctx, "on"); err != nil {
		return err
	}
	if _, err = r.okWithin(ctx, 60*time.Second, "wait-tv", "40"); err != nil {
		return err
	}
	var failed []string
	for _, args := range [][]string{{"vol", strconv.Itoa(level)}, {"mute"}, {"unmute"}, {"status"}} {
		started := time.Now()
		result, err := r.beamResult(ctx, 45*time.Second, nil, args...)
		if err != nil {
			return fmt.Errorf("beam %s right after the wake: %w (#479)", commandLabel(args), err)
		}
		if took := time.Since(started); took > 30*time.Second {
			return fmt.Errorf("beam %s took %v right after the wake: does it retry? (#479)", commandLabel(args), took.Round(time.Second))
		}
		if result.Code == 0 {
			continue
		}
		said := strings.TrimSpace(r.diagnostic(result))
		if said == "" || strings.Contains(said, "\n") {
			return fmt.Errorf("beam %s failed right after the wake without a one-line error: %q (#479)", commandLabel(args), said)
		}
		failed = append(failed, fmt.Sprintf("beam %s exited %d: %s", commandLabel(args), result.Code, said))
	}
	if woken != nil {
		if err = woken(); err != nil {
			return err
		}
	}
	if len(failed) > 1 {
		return fmt.Errorf("right after the wake, %d commands failed (#479):\n%s", len(failed), strings.Join(failed, "\n"))
	}
	if len(failed) == 1 {
		fmt.Fprintln(diagnostic, "e2e: one command failed right after the wake: "+failed[0])
	}
	return r.waitTV(ctx, 20*time.Second, fmt.Sprintf("the TV on and unmuted at volume %d", level), func(tv statusSnapshot) bool {
		return tv.IsOn() && tv.Muted != nil && !*tv.Muted && tv.Volume != nil && *tv.Volume == level
	})
}

// offVolWait is how long beam tv vol may take to fail with the TV off:
// the LG driver waits 14 s for a connection (connectWithin in
// drivers/lg/tv.go, which has no named constant), with a second try inside
// that, so 25 s leaves a margin but not room for a second full wait.
const offVolWait = 25 * time.Second

// volFailsFast: a TV that's off and doesn't answer makes beam tv vol fail
// (a TV in standby that answers may answer).
func volFailsFast(ctx context.Context, r *runner, reachable bool) error {
	if reachable {
		return nil
	}
	started := time.Now()
	result, err := r.beamResult(ctx, 2*offVolWait, nil, "tv", "vol")
	if err != nil {
		return err
	}
	return offVolFailure(result, time.Since(started))
}

// offVolFailure checks how beam tv vol failed with the TV off: within
// offVolWait, once, and saying what to do.
func offVolFailure(result Result, took time.Duration) error {
	const hint = "Is it on? Try: rimokon on"
	if result.Code == 0 {
		return errors.New("beam tv vol exited 0 with the TV off")
	}
	if took > offVolWait {
		return fmt.Errorf("beam tv vol took %v to fail with the TV off, more than the LG driver's connect wait allows: does it retry?", took.Round(time.Second))
	}
	switch n := strings.Count(result.Err, hint); {
	case n == 0:
		return errors.New("beam tv vol didn't say the TV is off: " + hint)
	case n > 1:
		return fmt.Errorf("beam tv vol said %q %d times: does it retry?", hint, n)
	}
	return nil
}
