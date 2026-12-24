package lg

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const (
	audioWakeWindow = time.Minute
	audioRetryLimit = 15 * time.Second
	audioRetryEvery = 500 * time.Millisecond
)

// The wake command and the next audio command can run in different processes.
// Bind the short-lived readiness hint to the configured address and identity.
func (c tvConf) wakeMarker() string {
	if c.host == "" || config.NormMAC(c.mac) == "" || c.elsewhere() {
		return ""
	}
	id := sha256.Sum256([]byte(c.host + "\x00" + config.NormMAC(c.mac)))
	return filepath.Join(config.StateDir(), fmt.Sprintf("lg-wake-%x", id))
}

func (c tvConf) noteWake() {
	if path := c.wakeMarker(); path != "" {
		// A state directory that cannot be written must not make turning the TV on fail.
		_ = config.WritePrivate(path, nil)
	}
}

func (c tvConf) audioDeadline(host string, now time.Time) time.Time {
	path := c.wakeMarker()
	if path == "" || host != c.host {
		return time.Time{}
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.ModTime().After(now) {
		return time.Time{}
	}
	deadline := st.ModTime().Add(audioWakeWindow)
	if !deadline.After(now) {
		return time.Time{}
	}
	if end := now.Add(audioRetryLimit); end.Before(deadline) {
		return end
	}
	return deadline
}

func audioNotReady(err error) bool {
	var refused tvError
	if !errors.As(err, &refused) {
		return false
	}
	if refused.code != "" {
		return refused.code == "19"
	}
	return strings.HasPrefix(refused.text, "19 ")
}

// ErrSuperseded is Mute's answer when the TV refused the change after its wake (code 19)
// and a later mute or unmute replaced it before a retry: the TV didn't take this one, and
// the later one is what it ends with.
var ErrSuperseded = errors.New("superseded by a later mute/unmute")

// audioWrite retries only an explicit refusal with code 19 after a recent
// wake. A successful write, a lost reply or a different refusal is final.
func (s *session) audioWrite(ctx context.Context, uri string, payload any, superseded func() bool) error {
	if err := s.recheckAudioPolicy(ctx, uri, payload); err != nil {
		return err
	}
	if superseded != nil && superseded() {
		return nil
	}
	_, err := s.tv.callWithin(ctx, uri, payload, 15*time.Second)
	if !audioNotReady(err) {
		return typed(err)
	}
	last := err
	deadline := s.tv.conf.audioDeadline(s.tv.host, time.Now())
	if deadline.IsZero() {
		return typed(last)
	}
	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	debug(fmt.Sprintf("the TV's audio isn't ready yet since its wake (%v): retrying until %s", last, deadline.Format(time.TimeOnly)))
	for {
		if superseded != nil && superseded() {
			return ErrSuperseded
		}
		if sleepCtx(wait, audioRetryEvery) != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if superseded != nil && superseded() {
				return ErrSuperseded
			}
			return typed(last)
		}
		if superseded != nil && superseded() {
			return ErrSuperseded
		}
		if err := s.recheckAudioPolicy(wait, uri, payload); err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return typed(last)
			}
			return err
		}
		if superseded != nil && superseded() {
			return ErrSuperseded
		}
		_, err = s.tv.callWithin(wait, uri, payload, 15*time.Second)
		if errors.Is(err, context.DeadlineExceeded) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if superseded != nil && superseded() {
				return ErrSuperseded
			}
			// A write whose reply was lost may already have taken effect.
			return device.Wrap(device.ErrNoAnswer, "the TV didn't answer", err)
		}
		if !audioNotReady(err) {
			return typed(err)
		}
		last = err
	}
}
