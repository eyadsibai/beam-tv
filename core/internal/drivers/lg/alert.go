package lg

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// Alert uses only the exact saved pairing and address. Its only mutation is
// the fixed one-button notification and, if requested, closing its own ID.
func (d *Driver) Alert(ctx context.Context, title, msg, label string, duration time.Duration) error {
	if label != "OK" && label != "موافق" {
		return device.Errorf(device.ErrCantDo, "invalid alert button")
	}
	if duration < 0 {
		return device.Errorf(device.ErrCantDo, "invalid alert duration")
	}
	if !textfmt.IsNotificationLine(msg) || title != "" && !textfmt.IsNotificationLine(title) {
		return device.Errorf(device.ErrCantDo, "alert text must be one non-blank line of printable UTF-8 text")
	}
	if utf8.RuneCountInString(msg) > textfmt.NotificationMaxRunes || utf8.RuneCountInString(title) > textfmt.NotificationMaxRunes {
		return device.Errorf(device.ErrCantDo, "alert text must be at most 160 characters")
	}
	keyFile := func() (string, error) { return d.conf.keyFileWithMove(false) }
	return d.withNotificationTV(ctx, true, keyFile, func(tv *TV) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		payload := map[string]any{"message": msg, "buttons": []any{map[string]string{"label": label}}}
		if title != "" {
			payload["title"] = title
		}
		// Once sent, learn the ID even if cancelled, so we can close it.
		// The request itself is still bounded by the ordinary RPC deadline.
		createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		reply, err := tv.callWithin(createCtx, "ssap://system.notifications/createAlert", payload, 5*time.Second)
		cancel()
		if err != nil {
			var refused tvError
			if errors.As(err, &refused) {
				return device.Errorf(device.ErrRefused, "the TV refused the alert")
			}
			return device.Errorf(device.ErrNoAnswer, "the TV didn't acknowledge the alert; it may still be open")
		}
		id, isID := reply.Get("alertId").(string)
		if reply.Get("returnValue") != true || !isID || id == "" || len(id) > 512 || strings.ContainsFunc(id, unicode.IsControl) {
			return device.Errorf(device.ErrBadReply, "the TV didn't return an alert ID; the alert may still be open")
		}
		if duration == 0 && ctx.Err() == nil {
			return nil
		}
		if duration > 0 && ctx.Err() == nil {
			timer := time.NewTimer(duration)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
			case <-tv.done:
				return device.Errorf(device.ErrNoAnswer, "connection to the TV was lost; the alert may still be open")
			}
		}
		// Never retry with another address, pair, or press a remote key if
		// the connection has gone. An uncertain close is reported as such.
		wait := 5 * time.Second
		if ctx.Err() != nil {
			// MCP's subprocess stops after three seconds of grace.
			wait = 2 * time.Second
		}
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
		defer cancel()
		closed, err := tv.callReplyWithin(closeCtx, "ssap://system.notifications/closeAlert", map[string]string{"alertId": id}, wait)
		if err != nil || !alertClosed(closed, id) {
			return device.Errorf(device.ErrNoAnswer, "the TV didn't acknowledge closing this alert; it may still be open")
		}
		return nil
	})
}

// An ordinary close acknowledgement may omit the ID. A refusal is evidence
// of a viewer dismissal only if it explicitly identifies our alert and
// matches the simulated dismissal response (commercial LG hardware pending).
func alertClosed(reply message, id string) bool {
	if reply == nil || reply.Get("type") != "response" {
		return false
	}
	payload := payloadOf(reply)
	if payload.Get("returnValue") == true {
		return !payload.Has("alertId") || payload.Get("alertId") == id
	}
	return !reply.Has("error") && payload.Get("returnValue") == false &&
		payload.Get("alertId") == id && payload.Get("errorCode") == py.Number("-1") &&
		payload.Get("errorText") == "Alert already dismissed"
}
