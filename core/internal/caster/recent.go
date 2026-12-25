package caster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/caster/recent"
)

// Start a session for a deliberate new play, never for a load attempt. A
// re-encode or a seek may replace the attempt without starting a new play.
func (p *queuePlayer) recentSession(it item) *recent.Session {
	if p.queueFile == "" {
		return nil
	}
	store := recent.New(filepath.Dir(p.queueFile))
	session, _ := store.Session(recent.Source{Kind: it.Kind, Ref: it.Src, Title: it.Title, LibraryServer: it.Server, Transcode: it.Transcode, Subs: it.Subs, Audio: it.Audio})
	return session
}

// The list is optional. An unavailable store must not interrupt playback,
// delay the controller for a full lock timeout, or expose a private source.
func confirmRecent(session *recent.Session, tv tv) {
	if session == nil || tv.name == "" || tv.host == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_ = session.Confirm(ctx, recent.Target{Name: tv.name, Identity: tv.via + "|" + tv.host})
}

// The list and recording controls are local, even if no service is running.
func (c *command) recentItems(args []string) error {
	store := recent.New(c.stateDir)
	ctx := context.Background()
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "--json":
		list, err := store.List(ctx)
		if err != nil {
			return err
		}
		if len(args) != 0 {
			return json.NewEncoder(c.stdout).Encode(list)
		}
		if !list.Enabled {
			fmt.Fprintln(c.stdout, "Recording is off. To start: rimokon cast recent enable")
		}
		if len(list.Items) == 0 {
			fmt.Fprintln(c.stdout, "No recent plays.")
		}
		for _, i := range list.Items {
			fmt.Fprintf(c.stdout, "%s  %s  %s  %s\n", i.ID, i.PlayedAt.Local().Format("2006-01-02 15:04 MST"), i.Device, i.Title)
		}
		return nil
	case len(args) == 1 && args[0] == "enable":
		return store.SetEnabled(ctx, true, false)
	case len(args) == 1 && args[0] == "disable":
		return store.SetEnabled(ctx, false, false)
	case len(args) == 2 && args[0] == "disable" && args[1] == "--purge":
		return store.SetEnabled(ctx, false, true)
	case len(args) == 1 && args[0] == "clear":
		return store.Clear(ctx)
	case len(args) == 2 && args[0] == "remove":
		return store.Remove(ctx, args[1])
	default:
		return errors.New("usage: rimokon cast recent [--json | enable | disable [--purge] | remove ID | clear]")
	}
}

// displayTitle is what may be shown of a video later: nothing private from its address.
func displayTitle(it item) string {
	return recent.DisplayTitle(recent.Source{Kind: it.Kind, Ref: it.Src, Title: it.Title, LibraryServer: it.Server})
}
