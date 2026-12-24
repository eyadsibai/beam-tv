package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

var screenCheck = caster.ScreenCheck

func (c *command) testScreen(ctx context.Context, args []string, tv *config.Dict) (code int) {
	defer func() {
		if code != 0 {
			c.logErr = "screen check failed"
		}
	}()
	if len(args) > 1 || len(args) == 1 && args[0] != "--panel-care" {
		fmt.Fprintln(c.stderr, naming.Command()+": usage: rimokon test-screen [--panel-care]")
		return 2
	}
	kind := c.drv.Info().Kind
	if len(args) == 1 {
		if kind != "lg" {
			return c.cantDo("open panel care settings with rimokon")
		}
		_, unlock, err := caster.LockScreenCheck()
		if err != nil {
			return c.die(err.Error())
		}
		defer unlock()
		s, code := c.connect(ctx, c.stderr)
		if code != 0 {
			return code
		}
		defer s.Close()
		if err := s.Key(ctx, device.Key("MENU")); err != nil {
			return c.failed("test-screen", err)
		}
		fmt.Fprintln(c.stdout, "TV settings opened. Find OLED or panel care, if your model offers it. The TV runs any panel care you choose.")
		return 0
	}
	if kind == "cec" {
		return c.cantDo("receive screen test patterns")
	}
	host := os.Getenv(config.CastAddressVariable)
	remember := c.rememberScreen
	if host != "" {
		// A cast address override may point to a completely different TV.
		// Never query or reopen an app on the configured device in that case.
		remember = func(context.Context) caster.ScreenForeground { return caster.ScreenForeground{} }
	}
	if host == "" {
		if locator, ok := c.drv.(device.Locator); ok {
			var err error
			host, err = locator.Host(ctx)
			if err != nil {
				return c.say(err)
			}
		}
	}
	if host == "" {
		return c.die("no TV address; run: rimokon setup")
	}
	useCast := screenUsesCast(kind, tv)
	return c.stoppablyThen(ctx, holdForCleanUp, func(ctx context.Context) int {
		err := screenCheck(ctx, host, useCast, kind == "lg", os.Stdin, c.stdout, remember)
		if err != nil && ctx.Err() == nil {
			return c.die(err.Error())
		}
		if err != nil && err != ctx.Err() {
			fmt.Fprintf(c.stderr, "%s: %v\n", naming.Command(), err)
		}
		return 0
	})
}

// rememberScreen keeps only an app or input explicitly reported by the TV.
// It doesn't pair or wake a TV just to learn what was on it. Reopening it does
// not promise to resume the exact video inside the app.
func (c *command) rememberScreen(ctx context.Context) caster.ScreenForeground {
	if kind := c.drv.Info().Kind; kind != "lg" && kind != "androidtv" {
		return caster.ScreenForeground{}
	}
	current := func(ctx context.Context) (device.App, error) {
		wait, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		s, err := c.drv.Connect(wait, device.PairNever)
		if err != nil {
			return device.App{}, err
		}
		defer s.Close()
		return s.Foreground(wait)
	}
	app, err := current(ctx)
	if err != nil || app.ID == "" {
		return caster.ScreenForeground{}
	}
	return caster.ScreenForeground{
		App: app.ID,
		Current: func(ctx context.Context) (string, error) {
			a, err := current(ctx)
			return a.ID, err
		},
		Restore: func(ctx context.Context) error {
			s, err := c.drv.Connect(ctx, device.PairNever)
			if err != nil {
				return err
			}
			defer s.Close()
			if r, ok := s.(device.Recaller); ok {
				return r.Reopen(ctx, app.ID)
			}
			return s.Launch(ctx, app, nil)
		},
	}
}

func screenUsesCast(kind string, tv *config.Dict) bool {
	return kind == "chromecast" || kind == "androidtv" && tv != nil &&
		!slices.Contains([]string{"", "0", "no", "off", "false", "dlna"}, strings.ToLower(tv.Value("cast")))
}
