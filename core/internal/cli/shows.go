package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

const showsUsage = "usage: rimokon shows [add NAME [--kind movie|series|episode] | remove NAME]"
const showUsage = "usage: rimokon show NAME  (see rimokon shows)"

func (b *beam) shows(args []string) int {
	if len(args) > 0 && args[0] == "add" && len(args) != 2 && !(len(args) == 4 && args[2] == "--kind") {
		return b.die(showsUsage + "; paste the link when asked, never on the command line")
	}
	if err := b.localSettings(); err != nil {
		return b.failed(err)
	}
	switch {
	case len(args) == 0:
		for _, name := range config.ShowNames(b.settings) {
			s, _ := config.Show(b.settings, name)
			fmt.Fprintf(b.stdout, "%s  %s\n", name, s.Service)
		}
	case args[0] == "add":
		name := args[1]
		if !config.ShowName(name) {
			return b.die("use up to 64 lowercase or Arabic letters, digits and underscores for the button name")
		}
		kind := ""
		if len(args) == 4 {
			kind = args[3]
			if kind != "movie" && kind != "series" && kind != "episode" {
				return b.die(showsUsage)
			}
		}
		if err := b.untilStopped(context.Background(), func(ctx context.Context) error {
			link, err := b.answer(ctx, "Paste the show's link (hidden): ", true)
			if err != nil {
				return errCancelled
			}
			s, err := shows.Parse(link, kind)
			if err != nil {
				return err
			}
			if _, e := term.Get(os.Stdin.Fd()); e == nil && kind == "" && (s.Service == "Netflix" || s.Service == "Disney+") {
				prompt := "Netflix kind (movie, series or episode; Enter if unsure): "
				if s.Service == "Disney+" {
					prompt = "Disney+ kind (movie; Enter if unsure): "
				}
				reply, err := b.answer(ctx, prompt, false)
				if err != nil {
					return errCancelled
				}
				if reply != "" {
					s, err = shows.Parse(link, reply)
					if err != nil {
						return err
					}
				}
			}
			return config.AddShow(name, s)
		}); err != nil {
			return b.die(err.Error())
		}
		fmt.Fprintf(b.stdout, "saved %s\n", name)
	case len(args) == 2 && args[0] == "remove":
		if err := config.RemoveShow(args[1]); err != nil {
			return b.die(err.Error())
		}
		fmt.Fprintf(b.stdout, "removed %s\n", args[1])
	default:
		return b.die(showsUsage)
	}
	return 0
}

func (b *beam) namedShow(args []string) (shows.Title, error) {
	if len(args) != 1 {
		return shows.Title{}, errors.New(showUsage)
	}
	t, ok := config.Show(b.settings, args[0])
	if !ok {
		return shows.Title{}, errors.New("no such saved show; see rimokon shows")
	}
	return t, nil
}

// whyOnlyApp describes a successful app-only request. Empty means this
// TV has a route for a title, not that the TV will honour it.
func whyOnlyApp(s shows.Title, kind string) string {
	k := device.About(kind)
	if (s.Service == "YouTube" && k.YouTube) || (k.TitleLink != nil && k.TitleLink(s)) {
		return ""
	}
	switch s.Service {
	case "Shahid", "Prime Video", "Plex":
		return "Opening " + s.Service + ". It can't open a show from outside."
	default:
		return "Opening " + s.Service + ". This TV can't open one show from outside."
	}
}

func (c *command) show(ctx context.Context, args []string) int {
	s, err := c.namedShow(args)
	if err != nil {
		return c.die(err.Error())
	}
	a := apps.Find(s.Service)
	if a == nil || !device.About(c.kind).OpensApps || (len(a.IDs(c.kind)) == 0 && !device.About(c.kind).ListsApps) {
		return c.die("this TV has no known app for " + s.Service)
	}
	if notice := whyOnlyApp(s, c.kind); notice != "" {
		if len(a.IDs(c.kind)) == 0 {
			// A set can list an app for which there is no catalogue ID.
			// The interactive app command also accepts substrings. A saved
			// button mustn't open e.g. "Shahid Extras" when Shahid isn't there.
			tv, code := c.connect(ctx, c.stderr)
			if code != 0 {
				return code
			}
			defer tv.Close()
			listed, err := tv.Apps(ctx)
			if err != nil {
				return c.gone("apps", err)
			}
			for _, installed := range listed {
				if installed.ID != "" && serviceName(a, installed.Name) {
					return c.startApp(ctx, tv, installed, nil, notice)
				}
			}
			return c.die("this TV didn't list " + s.Service)
		}
		return c.launchApp(ctx, []string{s.Service}, notice)
	}
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(c.stderr)
	}
	if opener, ok := c.drv.(device.PreparedShowOpener); ok {
		err = opener.OpenShowPrepared(ctx, s, c.appWithStartupVolume)
	} else if s.Service == "YouTube" {
		return c.youtube(ctx, []string{s.ID})
	} else {
		tv, code := c.connect(ctx, c.stderr)
		if code != 0 {
			return code
		}
		defer tv.Close()
		opener, ok := tv.(device.ShowOpener)
		if !ok {
			return c.cantDo("open a saved show")
		}
		app := device.App{ID: a.IDs(c.kind)[0], Name: s.Service}
		err = c.appWithStartupVolume(ctx, tv, app, func(ctx context.Context) error {
			return opener.OpenShow(ctx, s)
		})
	}
	if err != nil {
		return c.gone("show", err)
	}
	fmt.Fprintf(c.stdout, "Asked %s to open it.\n", s.Service)
	return 0
}

func serviceName(a *apps.App, label string) bool {
	for _, name := range a.Names() {
		if strings.EqualFold(name, label) {
			return true
		}
	}
	return false
}
