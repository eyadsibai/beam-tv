//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const publicYouTubeID = "jNQXAC9IVRw" // Me at the zoo, the legacy journey's public 19-second video.

func simulatorOnly(reason string) func(context.Context, *runner, io.Writer) error {
	return func(context.Context, *runner, io.Writer) error { return skipped{reason} }
}

// The generic real-TV suite is the directed journeys and nineteen more. Its
// power journeys require the same wake opt-in. The screenshot, public
// YouTube, 4K, peek and Developer Mode cases are individually authorized;
// the four simulator-only cases skip, and the last eight run only when
// RIMOKON_E2E_RUN names them.
var genericJourneys = append(append([]journey{}, directedJourneys...),
	journey{"power_off_with_quick_start_is_standby", simulatorOnly("whether a real TV has Quick Start+ on is its own setting")},
	journey{"sleep_timer_turns_the_tv_off", simulatorOnly("this one lets the timer fire")},
	journey{"type_into_a_text_field", simulatorOnly("typing needs a text field open on the TV, which these tests won't go looking for")},
	journey{"close_youtube_a_phone_cast_to", simulatorOnly("the phone's cast is the test sending DIAL's launch to the simulator")},
	journey{"screenshot", screenshotJourney},
	journey{"youtube", publicYouTubeJourney},
	journey{"netflix_movie", netflixMovieJourney},
	journey{"cast_a_public_link_to_the_end", castPublicLinkToTheEnd},
	journey{"cast_a_converted_4k60_link", castConverted4K},
	journey{"peek_then_ctrl_c", peekThenInterrupt},
	journey{"devmode_status_is_read_only", developerModeJourney},
	// Without "cast" in their names, RIMOKON_E2E_RUN=cast doesn't add their 12 minutes.
	journey{"timing_of_starts", castStarts(5)},
	journey{"timing_of_pauses", castTiming(timePauses(10))},
	journey{"timing_of_quick_pauses", castTiming(timeQuickPauses(3))},
	journey{"timing_of_seeks", castTiming(timeSeeks(90, 40, 120, 60, 150, 80, 130, 35, 117, 70))},
	journey{"timing_of_seeks_then_pauses", castTiming(timeSeeksThenPauses(90, 40, 120, 60))},
	journey{"timing_of_jumps_while_paused", castTiming(timePausedJumps(jumpsWhilePaused...))},
	// Nor "timing" or "power": it turns the TV off and on five times.
	journey{"starts_after_on", castAfterOn(0, 2*time.Second, 4*time.Second, 6*time.Second, 9*time.Second)},
	journey{"key_answers", keyAnswers(20)},
)

func pngFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	image, err := png.DecodeConfig(file)
	if err != nil || image.Width <= 0 || image.Height <= 0 {
		return errors.New("beam tv shot didn't save a valid PNG with positive dimensions")
	}
	return nil
}

func screenshotJourney(ctx context.Context, r *runner, _ io.Writer) error {
	if !r.intent.optional.screenshot {
		return skipped{"set RIMOKON_E2E_SCREENSHOT=1 to authorize screenshots of the selected TV"}
	}
	path := filepath.Join(r.root, "shot.png")
	result, err := r.ok(ctx, "tv", "shot", path)
	if err != nil {
		return err
	}
	if !strings.Contains(result.Out, path) {
		return errors.New("beam tv shot didn't report the requested scratch file")
	}
	if err := pngFile(path); err != nil {
		return err
	}
	result, err = r.ok(ctx, "tv", "shot")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(result.Out), "\n")
	saved := lines[len(lines)-1]
	pictures := filepath.Join(r.root, "Pictures")
	if !filepath.IsAbs(saved) || saved == pictures || !inside(pictures, saved) {
		return errors.New("beam tv shot didn't save in the scratch Pictures directory")
	}
	return pngFile(saved)
}

type publicVideoTV interface {
	status(context.Context) (statusSnapshot, error)
	okWithin(context.Context, time.Duration, ...string) (Result, error)
	waitApp(context.Context, time.Duration, string) error
}

// The launcher reports the app, not its contents. Only the person looking
// at the TV can distinguish a movie from the catalogue or a profile chooser.
func netflixMovieJourney(ctx context.Context, r *runner, diagnostic io.Writer) error {
	id := r.intent.optional.netflixMovie
	if id == "" {
		return skipped{"the owner must select netflix_movie and supply a movie number"}
	}
	saved, err := r.withInput(ctx, 10*time.Second, "https://www.netflix.com/title/"+id+"\n", "shows", "add", "checkfilm", "--kind", "movie")
	if err != nil {
		return err
	}
	if saved.Code != 0 {
		return errors.New("couldn't save the movie in the scratch settings")
	}
	shown, err := r.ok(ctx, "show", "checkfilm")
	if err != nil {
		return err
	}
	if !strings.Contains(shown.Out, "Asked Netflix to open it.") {
		return errors.New("the launcher didn't request the saved title")
	}
	if err := r.waitApp(ctx, 30*time.Second, "netflix"); err != nil {
		return err
	}
	fmt.Fprintln(diagnostic, "Check the title on screen now. This checks only the app. Record the picture privately before the runner puts the TV back.")
	if err := r.pause(ctx, 15*time.Second); err != nil {
		return err
	}
	return r.waitApp(ctx, 2*time.Second, "netflix")
}

func publicYouTubeJourney(ctx context.Context, r *runner, _ io.Writer) error {
	if !r.intent.optional.publicYouTube {
		return skipped{"set RIMOKON_E2E_PUBLIC_YOUTUBE=1 to authorize the public YouTube/DIAL playback journey"}
	}
	return playPublicVideo(ctx, r)
}

// Isolate the exact public playback commands and readbacks so the complete
// conditional journey can be exercised without contacting YouTube.
func playPublicVideo(ctx context.Context, tv publicVideoTV) error {
	before, err := tv.status(ctx)
	if err != nil {
		return err
	}
	return offYouTube(ctx, tv, before.App, func(start string) error {
		if _, err := tv.okWithin(ctx, 120*time.Second, "youtube", publicYouTubeID); err != nil {
			return err
		}
		if err := tv.waitApp(ctx, 30*time.Second, youtubeApp); err != nil {
			return err
		}
		// Beam can't read YouTube's playback state on an LG (status has no
		// playing for it), so this checks the media keys work and leave
		// YouTube on screen.
		for _, key := range []string{"pause", "play"} {
			if _, err := tv.okWithin(ctx, 90*time.Second, "tv", key); err != nil {
				return err
			}
			now, err := tv.status(ctx)
			if err != nil {
				return err
			}
			if now.App != youtubeApp {
				return errors.New("YouTube wasn't on screen after beam tv " + key)
			}
		}
		if _, err := tv.okWithin(ctx, 90*time.Second, "tv", "close", "youtube"); err != nil {
			return err
		}
		if err := tv.waitApp(ctx, 30*time.Second, start); err != nil {
			return err
		}
		// The same through the TV's own command, which plays on the TV only.
		if _, err := tv.okWithin(ctx, 120*time.Second, "tv", "youtube", publicYouTubeID); err != nil {
			return err
		}
		if err := tv.waitApp(ctx, 30*time.Second, youtubeApp); err != nil {
			return err
		}
		if _, err := tv.okWithin(ctx, 90*time.Second, "tv", "close", "youtube"); err != nil {
			return err
		}
		return tv.waitApp(ctx, 30*time.Second, start)
	})
}

// offYouTube runs a journey that opens YouTube from the app it starts on.
// Closing YouTube goes back to the app Beam opened it over, which the journey
// checks, so with YouTube already on screen it opens the TV's Web Browser
// first, and closes it however the journey ends, which goes back to YouTube;
// the run's restoration checks that. Not the Home screen, which on webOS lies
// over the app on screen rather than becoming one, nor Live TV or an input,
// which may show nothing.
func offYouTube(ctx context.Context, tv publicVideoTV, app string, run func(start string) error) (err error) {
	if app != youtubeApp {
		return run(app)
	}
	if _, err := tv.okWithin(ctx, 90*time.Second, "tv", "app", browserApp); err != nil {
		return skipped{"YouTube is on screen and the Web Browser, where this journey would start instead, didn't open"}
	}
	defer func() {
		if _, closeErr := tv.okWithin(ctx, 90*time.Second, "tv", "close", browserApp); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing the Web Browser this journey opened: %w", closeErr))
		}
	}()
	if err = tv.waitApp(ctx, 20*time.Second, browserApp); err != nil {
		return err
	}
	return run(browserApp)
}

var devmodeStatus = regexp.MustCompile(`^Developer Mode session: .* remaining\n$`)

func developerModeJourney(ctx context.Context, r *runner, _ io.Writer) error {
	if !r.intent.optional.devmode {
		return skipped{"set RIMOKON_E2E_DEVMODE=1 to authorize read-only Developer Mode status (RIMOKON_E2E_SKIP_DEVMODE=1 skips it)"}
	}
	path := filepath.Join(r.root, "config", "beam", "keys", r.selection.TV.Name+".lg-devmode-token")
	before, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return skipped{"no Developer Mode token saved for this TV"}
	}
	if err != nil {
		return err
	}
	result, err := r.okWithin(ctx, 60*time.Second, "devmode", "status")
	after, readErr := os.ReadFile(path)
	if readErr != nil || !bytes.Equal(before, after) {
		return errors.Join(err, errors.New("Developer Mode status changed the saved scratch token"))
	}
	if err != nil {
		return err
	}
	return expect(devmodeStatus.MatchString(result.Out), "beam devmode status didn't report Developer Mode session time remaining")
}
