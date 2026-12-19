//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"errors"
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

// The generic real-TV suite retains all 23 legacy journeys. Its power
// journeys require the same wake opt-in. The three additionally sensitive
// cases are individually authorized; the four simulator-only cases skip.
var genericJourneys = append(append([]journey{}, directedJourneys...),
	journey{"power_off_with_quick_start_is_standby", simulatorOnly("whether a real TV has Quick Start+ on is its own setting")},
	journey{"sleep_timer_turns_the_tv_off", simulatorOnly("this one lets the timer fire")},
	journey{"type_into_a_text_field", simulatorOnly("typing needs a text field open on the TV, which these tests won't go looking for")},
	journey{"close_youtube_a_phone_cast_to", simulatorOnly("the phone's cast is the test sending DIAL's launch to the simulator")},
	journey{"screenshot", screenshotJourney},
	journey{"youtube", publicYouTubeJourney},
	journey{"devmode_status_is_read_only", developerModeJourney},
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
		return skipped{"set BEAM_E2E_SCREENSHOT=1 to authorize screenshots of the selected TV"}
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

func publicYouTubeJourney(ctx context.Context, r *runner, _ io.Writer) error {
	if !r.intent.optional.publicYouTube {
		return skipped{"set BEAM_E2E_PUBLIC_YOUTUBE=1 to authorize the public YouTube/DIAL playback journey"}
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
	if before.App == youtubeApp {
		return skipped{"YouTube is already on screen; closing it cannot restore the previous app"}
	}
	if _, err = tv.okWithin(ctx, 120*time.Second, "tv", "youtube", publicYouTubeID); err != nil {
		return err
	}
	if err = tv.waitApp(ctx, 30*time.Second, youtubeApp); err != nil {
		return err
	}
	if _, err = tv.okWithin(ctx, 90*time.Second, "tv", "close", "youtube"); err != nil {
		return err
	}
	return tv.waitApp(ctx, 30*time.Second, before.App)
}

var devmodeStatus = regexp.MustCompile(`^Developer Mode session: .* remaining\n$`)

func developerModeJourney(ctx context.Context, r *runner, _ io.Writer) error {
	if !r.intent.optional.devmode {
		return skipped{"set BEAM_E2E_DEVMODE=1 to authorize read-only Developer Mode status (BEAM_E2E_SKIP_DEVMODE=1 skips it)"}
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
