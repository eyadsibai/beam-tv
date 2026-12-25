package androidtv

import (
	"context"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

var holdKeys = []string{"UP", "DOWN", "LEFT", "RIGHT", "ENTER", "HOME", "BACK"}

// Native holds are useful for navigation, including keys whose long press
// opens a menu. Audio, power and transport keys deliberately stay on their
// ordinary command paths; a native repeat could bypass their volume policy.
func nativeHoldCode(key device.Key) (remotev2.KeyCode, error) {
	code, ok := keyCode(string(key))
	if !ok {
		return 0, device.Errorf(device.ErrCantDo, "unknown key")
	}
	for _, name := range holdKeys {
		if allowed, ok := keyCode(name); ok && code == allowed {
			return code, nil
		}
	}
	return 0, device.Unsupported("hold that remote key")
}

// HoldKey is rimokon key --hold on Android TV. StartLong and EndLong are the
// same protocol directions used for Info's long press of OK. A canceled hold
// releases on its original connection, without looking up the TV again.
func (d *Driver) HoldKey(ctx context.Context, key device.Key, duration time.Duration) error {
	code, err := nativeHoldCode(key)
	if err != nil {
		return err
	}
	if duration <= 0 || duration > 30*time.Second {
		return device.Errorf(device.ErrCantDo, "a key hold must be longer than zero and at most 30s")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s, err := d.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	// A one-shot command owns this connection. Arm the delivery deadline
	// after opening it, just as for a hold started by an open remote.
	presses := keypress.New(func(string) {})
	defer presses.End()
	start := presses.At("hold", time.Now())
	release, err := s.beginNativeHold(start.In(ctx), code)
	start.Done()
	if err != nil {
		return err
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case <-s.r.Done():
	}
	err = release()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	// A successful write can still be queued behind a lost connection.
	wait, cancel := context.WithTimeout(ctx, 2*keypress.Wait)
	defer cancel()
	if s.r.Link().Settled(wait) != nil || s.r.Link().KeyLost() {
		return device.Errorf(device.ErrUnreachable, "the connection to the TV closed before Rimokon let go of the key")
	}
	return nil
}

// beginNativeHold returns a single-use release on the same session. Even
// cancellation or loss of the connection must attempt that release. It is
// never retried on a new connection, which might control a different TV.
func (s *session) beginNativeHold(ctx context.Context, code remotev2.KeyCode) (func() error, error) {
	var end func() error
	err := s.r.Link().Send(ctx, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.pressed.Store(true)
		var err error
		end, err = sendLong(func(dir remotev2.Direction) error {
			send := func() error { return s.r.SendKey(code, dir) }
			var err error
			if dir == remotev2.EndLong {
				err = s.r.Link().Release(send)
			} else {
				err = send()
			}
			if err != nil {
				return s.lost(err)
			}
			return nil
		})
		return err
	})
	return end, err
}

func sendLong(send func(remotev2.Direction) error) (func() error, error) {
	endSignals := device.HoldSignals()
	end := sync.OnceValue(func() error {
		defer endSignals()
		return send(remotev2.EndLong)
	})
	// Even a failed write might have reached the TV. The release belongs
	// to this connection and is never subject to the press's deadline.
	if err := send(remotev2.StartLong); err != nil {
		end()
		return nil, err
	}
	return end, nil
}
