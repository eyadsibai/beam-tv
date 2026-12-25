package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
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
				if reply = strings.ToLower(strings.TrimSpace(reply)); reply != "" {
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
		if _, ok := c.drv.(device.AppOpener); ok { // it opens the package Beam knows, and no other
			return c.launchApp(ctx, []string{s.Service}, notice)
		}
		return c.openService(ctx, a, notice)
	}
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(c.stderr)
	}
	if opener, ok := c.drv.(device.PreparedShowOpener); ok {
		err = opener.OpenShowPrepared(ctx, s, c.appWithStartupVolume)
	} else if p, ok := c.drv.(device.YouTubePlayer); ok && s.Service == "YouTube" {
		if code := c.wakeForApp(ctx); code != 0 {
			return code
		}
		// Not through beam youtube, which has no startup volume, and takes an ID like -abc for an option
		if err := c.appWithStartupVolume(ctx, nil, device.App{ID: a.IDs(c.kind)[0], Name: s.Service}, func(ctx context.Context) error {
			return p.PlayYouTube(ctx, s.ID, func(line string) { fmt.Fprintln(c.stdout, line) })
		}); err != nil {
			return c.say(err)
		}
		return 0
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

// openService opens a saved show's app, and no other: beam app also takes an app with the words in its
// name, and a button mustn't open "Shahid Extras" when Shahid isn't there.
func (c *command) openService(ctx context.Context, a *apps.App, notice string) int {
	tv, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer tv.Close()
	if code := c.wakeForApp(ctx); code != 0 {
		return code
	}
	ids := a.IDs(c.kind)
	var found []device.App
	var err error
	if r, ok := tv.(device.AppResolver); ok && len(ids) > 0 { // some of these TVs don't list their apps
		found = make([]device.App, 1)
		found[0], err = r.Resolve(ctx, []string{a.Label})
	} else {
		found, err = tv.Apps(ctx)
	}
	if err != nil {
		return c.gone("app", err)
	}
	for _, app := range found {
		if app.ID != "" && (slices.Contains(ids, app.ID) || serviceName(a, app.Name)) {
			return c.startApp(ctx, tv, app, nil, notice)
		}
	}
	return c.die("this TV didn't list " + a.Label)
}

func serviceName(a *apps.App, label string) bool {
	for _, name := range a.Names() {
		if strings.EqualFold(name, label) {
			return true
		}
	}
	return false
}
