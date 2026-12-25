// Package follow finds a TV again whose address changed (#187): the steps every driver takes, each
// with its own way to tell which TV it is.
//
// The saved address goes first. When nothing answers there, or another device does, the TV is looked
// for once, and it's used at another address only once it has shown there that it's the one saved.
package follow

import (
	"context"
	"errors"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// ErrAnother is another device at the TV's address. Only this may have the TV looked for elsewhere
// after something was tried: it comes before the TV's key, token or a command goes out, and what
// failed after that must never be sent again.
var ErrAnother error = device.Errorf(device.ErrRefused, "another device answers at the TV's address. Run rimokon setup to confirm the TV")

// Way is how to get to a TV that's saved at an address.
type Way struct {
	Saved   string
	Answers func() bool // whether anything answers at Saved
	// Find looks for the same TV elsewhere: its address, "" for none. Nil doesn't look
	Find func(ctx context.Context) string
}

// Use runs use with the TV's address: Saved, or where Find has it when nothing answers at Saved or use
// says it's ErrAnother there. A TV found nowhere may be in standby: use gets Saved then, whatever
// answers there.
func (w Way) Use(ctx context.Context, use func(host string) error) error {
	if route.Marked(w.Saved) {
		return use(w.Saved)
	}
	var another error
	if w.Answers() {
		another = use(w.Saved)
		if !errors.Is(another, ErrAnother) || discover.Off() || ctx.Err() != nil {
			return another
		}
	}
	if w.Find != nil && !route.Remote(w.Saved) {
		if found := w.Find(ctx); found != "" && found != w.Saved {
			if err := ctx.Err(); err != nil {
				return err
			}
			return use(found)
		}
	}
	if another != nil {
		return another
	}
	return use(w.Saved)
}

// Remember saves the address the TV called name turned out to have, in that TV's settings and
// whichever is the current one: whether it did. It's left alone when the address there isn't from any more.
func Remember(kind, name, from, to string) bool {
	if route.Remote(from) {
		return false
	}
	moved, err := config.MoveTV(kind, name, from, to)
	return noted(kind, "TV", moved, err)
}

// RememberSpeaker is Remember for a speaker.
func RememberSpeaker(kind, name, from, to string) bool {
	moved, err := config.MoveSpeaker(kind, name, from, to)
	return noted(kind, "speaker", moved, err)
}

func noted(kind, what string, moved bool, err error) bool {
	switch {
	case err == nil && moved:
		rimokonlog.LogSafe("beam-core", "INFO", kind+": the "+what+" has another address now; saved", "")
	case err != nil && !rimokonlog.NotSaved(kind, err):
		rimokonlog.LogSafe("beam-core", "INFO", kind+": the "+what+" has another address now, which couldn't be saved", err.Error())
	}
	return moved && err == nil
}
