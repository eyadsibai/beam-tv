package term

import (
	"errors"
	"time"
)

// HoldMode describes how a particular remote key can be held on the selected
// driver. A toggle or an unsupported long-press key stays TapOnly.
type HoldMode int

const (
	TapOnly HoldMode = iota
	RepeatHold
	NativeHold
)

// RemoteHold distinguishes terminal-reported presses, repeats and releases.
// One event loop owns it; Cancel is used for focus loss, disconnect, timeout
// and close. A native hold begins on the first repeat event, not on the
// initial press: a quick tap uses the driver's ordinary key command.
type RemoteHold struct {
	tap           func(string) error
	begin         func(string) (func() error, error)
	key, physical string
	mode          HoldMode
	release       func() error
	timer         *time.Timer
}

func NewRemoteHold(tap func(string) error, begin func(string) (func() error, error)) *RemoteHold {
	return &RemoteHold{tap: tap, begin: begin}
}

func (h *RemoteHold) press(key, physical string, mode HoldMode) error {
	// A second key cannot reuse the previous target or leave it held down.
	if err := h.Cancel(); err != nil {
		return err
	}
	h.key, h.physical, h.mode = key, physical, mode
	if mode == NativeHold {
		return nil // wait for release (tap) or the first repeat (hold)
	}
	return h.tapCurrent()
}

func (h *RemoteHold) tapCurrent() error {
	if err := h.tap(h.key); err != nil {
		h.key = "" // the write's effect is uncertain; don't repeat it
		return err
	}
	return nil
}

func (h *RemoteHold) repeat(physical string) error {
	if physical == "" || h.physical != physical || h.key == "" {
		return nil
	}
	switch h.mode {
	case RepeatHold:
		return h.tapCurrent()
	case NativeHold:
		if h.release != nil {
			return nil // the protocol holds the key, not a stream of taps
		}
		if h.begin == nil {
			h.key = ""
			return errors.New("native key hold isn't supported")
		}
		release, err := h.begin(h.key)
		if err != nil {
			h.key = "" // never turn a failed hold into a short key on release
			return err
		}
		if release == nil {
			h.key = ""
			return errors.New("native key hold didn't provide a release")
		}
		h.release = release
		h.timer = time.NewTimer(30 * time.Second)
	}
	return nil
}

func (h *RemoteHold) releaseKey(physical string) error {
	if physical == "" || h.physical != physical || h.key == "" {
		return nil
	}
	if h.mode == NativeHold && h.release == nil {
		key := h.key
		h.key, h.physical = "", ""
		return h.tap(key)
	}
	return h.Cancel()
}

// Deadline is nil when no native hold is active. Select on it and Cancel on
// expiry, so a missing terminal release event can't hold a key indefinitely.
func (h *RemoteHold) Deadline() <-chan time.Time {
	if h.timer == nil {
		return nil
	}
	return h.timer.C
}

func (h *RemoteHold) Cancel() error {
	h.key, h.physical = "", ""
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	release := h.release
	h.release = nil
	if release != nil {
		return release()
	}
	return nil
}

// Handle matches repeat and release by physical identity, preserving the
// action selected at the press. A modifier change must not lose the release
// or redirect a held key to another action. Mode applies only to a press.
func (h *RemoteHold) Handle(e RemoteKeyEvent, mode HoldMode) error {
	switch e.Phase {
	case KeyPress:
		return h.press(e.Key, e.Physical, mode)
	case KeyRepeat:
		return h.repeat(e.Physical)
	case KeyRelease:
		return h.releaseKey(e.Physical)
	case KeyFocusLost:
		return h.Cancel()
	case KeyLegacyTap:
		if err := h.Cancel(); err != nil {
			return err
		}
		return h.tap(e.Key)
	}
	return nil
}
