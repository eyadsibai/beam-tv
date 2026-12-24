//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
)

// RunDirected is the explicit native LG and optional Sonos acceptance program. The entrypoint
// validates the intent and provides saved source paths. Tests supply fake
// profiles in a sealed namespace instead. The legacy physical runner remains
// available until this program can be exercised on explicitly authorized hardware.
func RunDirected(ctx context.Context, intent Intent, sources Sources, parent string, out, diagnostic io.Writer) (err error) {
	journeys, _ := modeJourneys(intent.speaker != "", intent.generic)
	return runJourneys(ctx, intent, sources, parent, out, diagnostic, journeys)
}

// modeJourneys are a mode's journeys and what to call them.
func modeJourneys(speaker, generic bool) ([]journey, string) {
	switch {
	case speaker:
		return directedSpeakerJourneys, "directed Sonos"
	case generic:
		return genericJourneys, "generic LG"
	}
	return directedJourneys, "directed LG"
}

// selectJourneys are the journeys whose names RIMOKON_E2E_RUN matches.
func selectJourneys(journeys []journey, pattern *regexp.Regexp) []journey {
	if pattern == nil {
		return journeys
	}
	var chosen []journey
	for _, j := range journeys {
		if pattern.MatchString(j.name) {
			chosen = append(chosen, j)
		}
	}
	return chosen
}

// tally is what the journeys came to, printed at the end as go test does.
type tally struct {
	passed, skipped int
	failed          []string
	failures        []error
	chosen, all     int
	stoppedAfter    string
	otherDevice     bool // it stopped as another device answered at the TV's address
	// interrupted: a signal ended the run, during that journey if any.
	interrupted bool
	during      string
}

func (t *tally) fail(name string, err error) {
	t.failed = append(t.failed, name)
	t.failures = append(t.failures, fmt.Errorf("%s: %w", name, err))
}

func (t *tally) print(out io.Writer) {
	fmt.Fprintf(out, "summary: %d passed, %d failed, %d skipped", t.passed, len(t.failed), t.skipped)
	if t.stoppedAfter != "" {
		notRun := t.chosen - t.passed - len(t.failed) - t.skipped
		why := "the TV couldn't be checked or put back"
		if t.otherDevice {
			why = "another device answered at the TV's address"
		}
		fmt.Fprintf(out, ", %d not run: stopped, as %s after %s", notRun, why, t.stoppedAfter)
	} else if t.interrupted {
		notRun := t.chosen - t.passed - len(t.failed) - t.skipped
		if t.during != "" {
			fmt.Fprintf(out, ", %d not run: interrupted during %s", notRun, t.during)
		} else {
			fmt.Fprintf(out, ", %d not run: interrupted", notRun)
		}
	}
	if t.chosen != t.all {
		fmt.Fprintf(out, " (RIMOKON_E2E_RUN chose %d of %d)", t.chosen, t.all)
	}
	fmt.Fprintln(out)
	if len(t.failed) > 0 {
		fmt.Fprintln(out, "failed: "+strings.Join(t.failed, ", "))
	}
}

// beforeJourneys, for the tests, acts once the TV's state is saved.
var beforeJourneys func(*runner)

func runJourneys(ctx context.Context, intent Intent, sources Sources, parent string, out, diagnostic io.Writer, journeys []journey) (err error) {
	all := len(journeys)
	if journeys = selectJourneys(journeys, intent.run); len(journeys) == 0 {
		return errors.New("RIMOKON_E2E_RUN matches none of the journeys")
	}
	r, err := prepare(ctx, intent, sources, parent)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.close()) }()
	if r.hostDefaulted {
		fmt.Fprintf(diagnostic, "e2e: RIMOKON_E2E_HOST isn't set: testing the first LG TV in the config, called %s\n", r.selection.TV.Name)
	}
	restorer := acceptance.NewRestorer(r, acceptance.RestoreOptions{
		HasSpeaker: r.selection.Speaker != nil, AllowWake: intent.wake && r.selection.Speaker == nil, MAC: r.selection.TV.MAC, LateBoot: intent.lateBoot,
	})
	// The journey context is canceled on a signal. Restoration always
	// has its own context, and the final restore stops all tracked
	// journey groups before any restore command.
	defer func() {
		restoreCtx := context.Background()
		if r.identityRefused != nil {
			fmt.Fprintln(diagnostic, "e2e: NOT PUTTING THE TV BACK: the selected LG's address answered with another MAC, so nothing more was sent to it; check which device has that address, and put the TV back by hand")
			err = errors.Join(err, r.quitCaster(restoreCtx), r.assertNoLegacy())
			return
		}
		var restoreErr error
		if saved, _ := restorer.Saved(); saved != nil {
			restoreErr = r.resetForRestore(restoreCtx)
		}
		if restoreErr == nil {
			restoreErr = restorer.Restore(restoreCtx)
		}
		if restoreErr == nil {
			restoreErr = r.verifySavedSpeaker(restoreCtx)
		}
		if restoreErr != nil {
			if r.selection.Speaker != nil {
				fmt.Fprintln(diagnostic, "e2e: COULDN'T PUT THE LG AND SONOS BACK as they were")
			} else {
				fmt.Fprintln(diagnostic, "e2e: COULDN'T PUT THE TV BACK as it was")
			}
		} else if saved, _ := restorer.Saved(); saved != nil {
			fmt.Fprintln(diagnostic, "e2e: final restoration completed")
		}
		err = errors.Join(err, restoreErr, r.assertNoLegacy())
	}()
	err = restorer.Save(ctx)
	r.savedTV, r.savedSpeaker = restorer.Saved()
	if err != nil {
		return err
	}
	saved := r.savedTV
	if saved == nil || saved.Volume == nil || saved.Muted == nil || *saved.Volume < 0 || *saved.Volume > 100 || !appID.MatchString(saved.App) {
		return errors.New("real mode stopped before any test: the TV didn't report a safely restorable volume, mute and app")
	}
	fmt.Fprintf(diagnostic, "e2e: saved TV state: on=%t, screen off=%t, volume=%d, muted=%t, app=%s\n",
		saved.On, saved.ScreenOff, *saved.Volume, *saved.Muted, saved.App)
	if r.selection.Speaker != nil {
		fmt.Fprintf(diagnostic, "e2e: saved Sonos state: volume=%d, muted=%t\n", r.savedSpeaker.Volume, r.savedSpeaker.Muted)
		fmt.Fprintln(out, "PASS real_sonos_mode")
	} else {
		fmt.Fprintln(out, "PASS real_tv_mode")
	}
	results := tally{chosen: len(journeys), all: all}
	// interrupted ends the run on a signal, with what it found so far.
	interrupted := func(during string, journeyErr error) error {
		results.interrupted, results.during = true, during
		results.print(out)
		return errors.Join(append(results.failures, ctx.Err(), journeyErr)...)
	}
	if beforeJourneys != nil {
		beforeJourneys(r)
	}
	previous := "saving the TV's state"
	for _, j := range journeys {
		if ctx.Err() != nil {
			return interrupted("", nil)
		}
		// A previous journey may have used beam use. Write only the
		// selected profile before every journey.
		link := ""
		if r.selection.Speaker != nil {
			link = r.selection.Speaker.Name
		}
		if err = r.setSpeakerLink(link); err != nil {
			// What the last command saved can't be kept, or is another
			// device's MAC: this journey and the rest don't run.
			results.stoppedAfter, results.otherDevice = previous, errors.Is(err, errDifferentMAC)
			results.print(out)
			return errors.Join(append(results.failures, err)...)
		}
		fmt.Fprintf(out, "RUN %s\n", j.name)
		journeyErr := j.run(ctx, r, diagnostic)
		if ctx.Err() != nil {
			return interrupted(j.name, journeyErr)
		}
		// Each operation is attempted even after a failure. Canceling a
		// spare sleep timer and stopping any still-running journey happen
		// before the saved app/volume/mute is restored.
		// A journey that met another device at the TV's address has no
		// clean-up: it would drive that device.
		restoreCtx := context.Background()
		var cleanupErr error
		if r.identityRefused == nil {
			cleanupErr = r.resetForRestore(restoreCtx)
			if cleanupErr == nil {
				cleanupErr = errors.Join(r.Run(restoreCtx, "tv", "off", "--cancel"), r.quitCaster(restoreCtx),
					restorer.RestoreSome(restoreCtx), r.assertNoLegacy())
			}
			if cleanupErr == nil {
				cleanupErr = r.verifySavedSpeaker(restoreCtx)
			}
			// Its own last command may have learned the MAC.
			if cleanupErr == nil {
				cleanupErr = r.refuseLearnedMAC(restoreCtx)
			}
		}
		// Another device at the TV's address ends the run: the next
		// journey would drive it.
		if r.identityRefused != nil {
			fmt.Fprintf(out, "FAIL %s\n", j.name)
			if !errors.Is(journeyErr, r.identityRefused) {
				journeyErr = errors.Join(journeyErr, r.identityRefused)
			}
			results.fail(j.name, journeyErr)
			results.stoppedAfter, results.otherDevice = j.name, true
			results.print(out)
			return errors.Join(results.failures...)
		}
		// A journey that failed is put right and the next one runs. One
		// whose clean-up failed stops the run: the TV may not be as it
		// was, or may not answer.
		if cleanupErr != nil {
			fmt.Fprintf(out, "FAIL %s\n", j.name)
			results.fail(j.name, errors.Join(journeyErr, fmt.Errorf("%s cleanup: %w", j.name, cleanupErr)))
			results.stoppedAfter = j.name
			results.print(out)
			return errors.Join(results.failures...)
		}
		var skip skipped
		switch {
		case errors.As(journeyErr, &skip):
			fmt.Fprintf(out, "SKIP %s: %s\n", j.name, skip.reason)
			results.skipped++
		case journeyErr != nil:
			fmt.Fprintf(out, "FAIL %s\n", j.name)
			fmt.Fprintf(diagnostic, "e2e: %s: %v\n", j.name, journeyErr)
			results.fail(j.name, journeyErr)
		default:
			fmt.Fprintf(out, "PASS %s\n", j.name)
			results.passed++
		}
		previous = j.name
	}
	if ctx.Err() != nil {
		return interrupted("", nil)
	}
	results.print(out)
	return errors.Join(results.failures...)
}

// Main is the test-only executable's entry point. A first signal cancels
// the journey context. Later signals remain captured until cleanup and final
// restoration are complete, so they cannot interrupt those operations.
func Main(args []string, get Lookup, in io.Reader, out, diagnostic io.Writer) int {
	return mainWithRun(args, get, in, out, diagnostic, RunDirected)
}

type runFunc func(context.Context, Intent, Sources, string, io.Writer, io.Writer) error

type synchronizedWriter struct {
	mu     *sync.Mutex
	output io.Writer
}

func (w synchronizedWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.output.Write(b)
}

func mainWithRun(args []string, get Lookup, in io.Reader, out, diagnostic io.Writer, run runFunc) int {
	if isMPVStandIn(args) {
		return mpvStandIn(args, get)
	}
	if IsWatchdog(args) {
		if err := WatchdogMain(args, get, in, out); err != nil {
			fmt.Fprintln(diagnostic, err)
			return 1
		}
		return 0
	}
	if isDryProfileChild(args) {
		return dryProfileChild(args, get, diagnostic)
	}
	if len(args) == 2 && args[1] == "--dry-run-real-config" {
		sources, err := SourcePaths(get)
		if err == nil {
			err = dryRun(context.Background(), get, sources, scratchParent(), out)
		}
		if err != nil {
			fmt.Fprintln(diagnostic, err)
			return 1
		}
		return 0
	}
	if len(args) != 1 {
		fmt.Fprintln(diagnostic, "the directed LG runner takes its explicit hardware opt-ins from the environment")
		return 2
	}
	intent, err := ParseIntent(get)
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	sources, err := SourcePaths(get)
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	var outputLock sync.Mutex
	out = synchronizedWriter{&outputLock, out}
	diagnostic = synchronizedWriter{&outputLock, diagnostic}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	var received atomic.Int32
	finished := make(chan struct{})
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		select {
		case sig := <-signals:
			received.Store(int32(sig.(syscall.Signal)))
			fmt.Fprintf(diagnostic, "e2e: %s: stopping the journey and restoring the TV\n", sig)
			cancel()
		case <-finished:
		}
	}()
	err = run(ctx, intent, sources, scratchParent(), out, diagnostic)
	close(finished)
	<-joined
	signal.Stop(signals)
	if err != nil {
		fmt.Fprintln(diagnostic, err)
	}
	if sig := received.Load(); sig != 0 {
		return 128 + int(sig)
	}
	if err != nil {
		return 1
	}
	return 0
}

func scratchParent() string {
	parent := os.TempDir()
	if len(parent) > 20 && syscall.Access("/tmp", 2) == nil {
		return "/tmp"
	}
	return parent
}
