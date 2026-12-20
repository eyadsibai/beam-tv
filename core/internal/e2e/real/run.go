//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"

	acceptance "github.com/eyadsibai/beam-tv/core/internal/e2e"
)

// RunDirected is the explicit native LG and optional Sonos acceptance program. The entrypoint
// validates the intent and provides saved source paths. Tests supply fake
// profiles in a sealed namespace instead. The legacy physical runner remains
// available until this program can be exercised on explicitly authorized hardware.
func RunDirected(ctx context.Context, intent Intent, sources Sources, parent string, out, diagnostic io.Writer) (err error) {
	journeys := directedJourneys
	if intent.speaker != "" {
		journeys = directedSpeakerJourneys
	} else if intent.generic {
		journeys = genericJourneys
	}
	return runJourneys(ctx, intent, sources, parent, out, diagnostic, journeys)
}

func runJourneys(ctx context.Context, intent Intent, sources Sources, parent string, out, diagnostic io.Writer, journeys []journey) (err error) {
	r, err := prepare(ctx, intent, sources, parent)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.close()) }()
	if r.hostDefaulted {
		fmt.Fprintf(diagnostic, "e2e: BEAM_E2E_HOST isn't set: testing the first LG TV in the config, %s\n", r.selection.TV.Host)
	}
	restorer := acceptance.NewRestorer(r, acceptance.RestoreOptions{
		HasSpeaker: r.selection.Speaker != nil, AllowWake: intent.wake && r.selection.Speaker == nil, MAC: r.selection.TV.MAC, LateBoot: intent.lateBoot,
	})
	// The journey context is canceled on a signal. Restoration always
	// has its own context, and the final restore stops all tracked
	// journey groups before any restore command.
	defer func() {
		restoreCtx := context.Background()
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
	for _, j := range journeys {
		if err = ctx.Err(); err != nil {
			return err
		}
		// A previous journey may have used beam use. Write only the
		// selected profile before every journey.
		link := ""
		if r.selection.Speaker != nil {
			link = r.selection.Speaker.Name
		}
		if err = r.setSpeakerLink(link); err != nil {
			return err
		}
		fmt.Fprintf(out, "RUN %s\n", j.name)
		journeyErr := j.run(ctx, r, diagnostic)
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), journeyErr)
		}
		// Each operation is attempted even after a failure. Canceling a
		// spare sleep timer and stopping any still-running journey happen
		// before the saved app/volume/mute is restored.
		restoreCtx := context.Background()
		cleanupErr := r.resetForRestore(restoreCtx)
		if cleanupErr == nil {
			cleanupErr = errors.Join(r.Run(restoreCtx, "tv", "off", "--cancel"),
				restorer.RestoreSome(restoreCtx), r.assertNoLegacy())
		}
		if cleanupErr == nil {
			cleanupErr = r.verifySavedSpeaker(restoreCtx)
		}
		if cleanupErr != nil {
			fmt.Fprintf(out, "FAIL %s\n", j.name)
			return errors.Join(journeyErr, fmt.Errorf("%s cleanup: %w", j.name, cleanupErr))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var skip skipped
		switch {
		case errors.As(journeyErr, &skip):
			fmt.Fprintf(out, "SKIP %s: %s\n", j.name, skip.reason)
		case journeyErr != nil:
			fmt.Fprintf(out, "FAIL %s\n", j.name)
			return fmt.Errorf("%s: %w", j.name, journeyErr)
		default:
			fmt.Fprintf(out, "PASS %s\n", j.name)
		}
	}
	return nil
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
