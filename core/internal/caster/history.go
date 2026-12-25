package caster

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/places"
)

// History is rimokon cast history: the places that cast keeps, on this computer alone. It needs no
// settings, TV or service.
func History(args []string, out io.Writer) error { return history(stateDir(), args, out) }

func history(dir string, args []string, out io.Writer) error {
	store := &places.Store{Path: filepath.Join(dir, "positions.json")}
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "--clear":
		if err := store.Clear(); err != nil {
			return errors.New("couldn't clear the history (is its folder writable?)")
		}
		fmt.Fprintln(out, "The history is empty. A video that's being cast now is saved again: to keep it out, stop it first (rimokon cast stop), then clear.")
		return nil
	default:
		return errors.New("usage: rimokon cast history [--clear]")
	}
	all, err := store.Places()
	if err != nil {
		return errors.New("couldn't read the history; to start a new one: rimokon cast history --clear")
	}
	if len(all) == 0 {
		fmt.Fprintln(out, "Nothing has been cast yet.")
	}
	srcs := slices.SortedFunc(maps.Keys(all), func(a, b string) int {
		return cmp.Or(all[b].At.Compare(all[a].At), cmp.Compare(a, b))
	})
	for _, src := range srcs {
		fmt.Fprintf(out, "%s  %s  %s\n", all[src].At.Local().Format("2006-01-02 15:04"), howFar(src, all[src]), placeTitle(src, all[src]))
	}
	return nil
}

// howFar says where a video or song was, and what's wrong with that place.
func howFar(src string, p places.Place) string {
	at := clock(p.Pos)
	switch {
	case p.Watched || places.Watched(p.Pos, p.Length):
		at = "watched"
		if isAudioFile(src) {
			at = "played"
		}
	case p.Length > 0:
		at += " of " + clock(p.Length)
	}
	if placeKind(src) == "file" {
		if !exists(src) {
			at += " (the file is gone)"
		} else if p.Stale(src) {
			at += " (another file is there now)"
		}
	}
	return at
}

func placeKind(src string) string {
	switch {
	case strings.HasPrefix(src, LibraryPrefix):
		return "library"
	case IsURL(src):
		return "url"
	}
	return "file"
}

// placeTitle is cleaned again: the file may not be as cast wrote it.
func placeTitle(src string, p places.Place) string {
	return displayTitle(item{Src: src, Kind: placeKind(src), Title: p.Title, Server: p.Media.Server})
}
