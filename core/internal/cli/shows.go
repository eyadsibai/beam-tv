package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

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
		if !config.IsName(name) {
			return b.die("use lowercase letters, digits and underscores for the button name")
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
