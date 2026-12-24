package screen

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// backgroundCloseTV is an Android TV for which closing Moonlight and restoring the
// foreground app are independent operations. Its target identifies only the configured
// TV, even while network debugging is disabled or unreachable.
type backgroundCloseTV interface {
	BackgroundCloseTarget() (target string, configured bool)
}

func (s *Screen) backgroundClose() (path string, configured bool) {
	tv, ok := s.TV.(backgroundCloseTV)
	if !ok {
		return "", false
	}
	target, configured := tv.BackgroundCloseTarget()
	if target == "" {
		return "", false
	}
	// A different TV's later off must not consume this intent. Do not put an address
	// in the file name, which may be shown in a diagnostic.
	return s.file(fmt.Sprintf("tv-close-pending-%x", sha256.Sum256([]byte(target)))), configured
}

func completedCloseNote(path string) string { return "closed " + filepath.Base(path) }

func (s *Screen) closeWasCompleted() bool {
	path, _ := s.backgroundClose()
	return path != "" && (noted(path) == "done" || noted(s.closedFile()) == completedCloseNote(path))
}

func (s *Screen) clearBackgroundClose() error {
	path, _ := s.backgroundClose()
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// clearCompletedBackgroundClose settles only an accomplished close. A pending one must
// survive successful foreground restoration, and no other TV's note is touched.
func (s *Screen) clearCompletedBackgroundClose() {
	if s.closeWasCompleted() {
		if err := s.clearBackgroundClose(); err != nil {
			s.warn("couldn't clear Moonlight's close note: %v", err)
		}
	}
}

// closeMoonlight is called in the screen's turn. For configured Android debugging, write
// the retry intent before sending Close. A failed force-stop is then independent of the
// foreground restoration: the adapter says why, and off still gives the foreground back.
// safe is false if the intent could not be saved and Close was not sent.
func (s *Screen) closeMoonlight(ctx context.Context, restoreForeground bool) (err error, safe bool) {
	path, configured := s.backgroundClose()
	if configured {
		// Starting a new close supersedes any completed result for that same
		// target. If a foreground note remains, record that it is unresolved.
		restoreForeground = restoreForeground || noted(s.closedFile()) == completedCloseNote(path)
		s.backgroundCloseHandled = true
		if err := note(path, "yes"); err != nil {
			return err, false
		}
	}
	// Save the background intent before the foreground marker: a killed off must
	// never leave only a foreground marker before an unattempted ADB close.
	if restoreForeground {
		if err := note(s.closedFile(), "yes"); err != nil {
			return err, false
		}
	}
	if !configured {
		return s.did(ctx, offPatience, s.TV.Close), true
	}
	if err := s.did(ctx, offPatience, s.TV.Close); err != nil {
		// The Android adapter reports its ADB errors. Its cancellation/timeout errors
		// are silent, so report an independent deadline if the caller is still live.
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			s.warn("couldn't close Moonlight in time (rimokon screen off tries again)")
		}
		return nil, true
	}
	// If foreground restoration is still owed, distinguish an accomplished close
	// from one which never ran, even if the user changes the ADB setting later.
	if exists(s.closedFile()) {
		if err := note(s.closedFile(), completedCloseNote(path)); err != nil {
			// Preserve the completed result in the independent close record instead.
			if err := note(path, "done"); err != nil {
				s.warn("couldn't save Moonlight's close result: %v (rimokon screen off tries again)", err)
			}
			return nil, true
		}
	}
	if err := s.clearBackgroundClose(); err != nil {
		// A record that could not be unlinked must not ask for another close.
		_ = note(path, "done")
		s.warn("couldn't clear Moonlight's close note: %v (rimokon screen off tries again)", err)
	}
	return nil, true
}
