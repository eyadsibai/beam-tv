package lg

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// Notify delivers an ordinary argument message using the same host resolution
// and staggered connection attempts as the other LG commands.
func (d *Driver) Notify(ctx context.Context, msg string) error {
	return d.notify(ctx, msg, false)
}

// NotifyDirect delivers a private stdin message only to the exact saved
// address, with no discovery or connection retry. Neither form wakes or pairs.
func (d *Driver) NotifyDirect(ctx context.Context, msg string) error {
	return d.notify(ctx, msg, true)
}

func (d *Driver) notify(ctx context.Context, msg string, direct bool) error {
	return d.withNotificationTV(ctx, direct, d.conf.keyFile, func(tv *TV) error {
		reply, err := tv.callWithin(ctx, "ssap://system.notifications/createToast", map[string]any{"message": msg}, 5*time.Second)
		if err != nil {
			// Device replies may quote the message; use only our own words.
			var refused tvError
			if errors.As(err, &refused) {
				return device.Wrap(device.ErrRefused, "the TV refused the notification", err)
			}
			return device.Wrap(device.ErrNoAnswer, "the TV didn't acknowledge the notification", err)
		}
		acknowledged, _ := reply.Get("returnValue").(bool)
		if !acknowledged {
			return device.Errorf(device.ErrBadReply, "the TV didn't acknowledge the notification")
		}
		return nil
	})
}

// withNotificationTV connects to an already paired TV without waking it or
// accepting a pairing prompt. Private notifications and alerts use direct.
func (d *Driver) withNotificationTV(ctx context.Context, direct bool, savedKeyFile func() (string, error), run func(*TV) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !direct {
		return d.conf.withHost(ctx, func(host string) error {
			return d.notifyAt(ctx, host, false, savedKeyFile, run)
		})
	}
	host := d.conf.host
	if over := override(); over != "" && over != host {
		return device.Errorf(device.ErrCantDo, "LGTV_HOST points at a different TV; no notification sent")
	}
	if host == "" {
		return device.Errorf(device.ErrCantDo, "set the TV's host first; no notification sent")
	}
	return d.notifyAt(ctx, host, true, savedKeyFile, run)
}

// CheckMessage uses the same saved-key and power check as a toast, without
// sending a toast. DLNA can also work without a webOS pairing.
func (d *Driver) CheckMessage(ctx context.Context, host string) error {
	keyFile := d.conf.keyFile
	if host == d.conf.host && d.conf.elsewhere() {
		// CAST_HOST selected the configured TV even though LGTV_HOST
		// names another. Never send the override's key to the saved TV.
		keyFile = func() (string, error) { return pair.Path("lg", d.conf.name, "client-key"), nil }
	}
	return d.notifyAt(ctx, host, true, keyFile, nil)
}

// A nil run checks power for a video message. A missing webOS key
// leaves power unknown, but a key rejected by the TV ends the attempt.
func (d *Driver) notifyAt(ctx context.Context, host string, direct bool, savedKeyFile func() (string, error), run func(*TV) error) error {
	if strings.ContainsAny(host, "/@?#") {
		return device.Errorf(device.ErrCantDo, "the TV's configured host isn't an address; no notification sent")
	}
	notPaired := device.Errorf(device.ErrNotPaired, "not paired with the TV; pair it first with rimokon pair")
	keyfile, err := savedKeyFile()
	if err != nil {
		return notPaired
	}
	key, ok := pair.Load(keyfile)
	if !ok || key == "" {
		if run != nil {
			return notPaired
		}
		if d.conf.mac == "" {
			return nil
		}
		// Even a DLNA-only message must not go to a different TV at
		// the saved address. Check the peer without registering below.
	}

	name := d.conf.name
	if host != d.conf.host && d.conf.elsewhere() {
		name = ""
	}
	tv := &TV{conf: d.conf, host: host, port: d.port, say: io.Discard}
	if direct {
		connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := ws.DialURL(connectCtx, &url.URL{Scheme: "wss", Host: net.JoinHostPort(host, d.port)}, nil)
		cancel()
		if err != nil {
			return device.MessageUnreachable(d, name, err)
		}
		tv.startReading(conn)
	} else if err := tv.connectWithin(ctx, 14*time.Second); err != nil {
		return device.MessageUnreachable(d, name, err)
	}
	defer tv.close()
	if key == "" {
		_, err := tv.checkPeer(tv.ws)
		return err
	}

	pairCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	err = tv.registerSavedKey(pairCtx, keyfile, key)
	cancel()
	if err != nil {
		// Never wait for a second registration reply or save a replacement
		// key if the TV has forgotten the saved one.
		tv.ws.Abort()
		if errors.Is(err, errOtherLG) {
			return err
		}
		if errors.Is(err, errNotPaired) {
			return notPaired
		}
		kind := device.ErrNoAnswer
		if errors.Is(err, device.ErrBadReply) {
			kind = device.ErrBadReply
		} else if errors.Is(err, device.ErrRefused) {
			kind = device.ErrRefused
		}
		return device.Wrap(kind, "can't confirm pairing with the TV; no notification sent", err)
	}
	if !direct {
		tv.conf.remember(host, tv.peerMAC)
	}
	// Some webOS models do not expose this query. Refuse a known off state,
	// but allow a paired TV that answers other requests without a power state.
	if p, err := tv.callWithin(ctx, "ssap://com.webos.service.tvpower/power/getPowerState", nil, 3*time.Second); err == nil {
		power, _ := p.Get("state").(string)
		if err := device.MessagePower(name, power); err != nil {
			return err
		}
	}
	if run != nil {
		return run(tv)
	}
	return nil
}

// registerSavedKey gives webOS only the saved key. The first response
// must acknowledge exactly that key. A read or notification is never permission to pair, to
// accept a replacement key, or to rewrite the pairing file.
func (tv *TV) registerSavedKey(ctx context.Context, keyfile, savedKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !pair.MayAsk(ctx) && pair.NotPaired(keyfile, savedKey, tv.host) {
		return errNotPaired
	}
	stop := context.AfterFunc(ctx, tv.ws.Abort)
	defer stop()
	payload := registrationPayload()
	payload["client-key"] = savedKey
	if err := tv.sendRegistration(payload); err != nil {
		return err
	}
	msg, _ := tv.next(3 * time.Second)
	if err := ctx.Err(); err != nil {
		return err
	}
	if msg == nil {
		return errNoAnswer
	}
	if msg.Get("id") != "register" {
		return device.ErrBadReply
	}
	switch msg.Get("type") {
	case "registered":
		key, _ := payloadOf(msg).Get("client-key").(string)
		if key == savedKey {
			return nil
		}
		return errNotPaired
	case "response":
		if payloadOf(msg).Get("pairingType") == "PROMPT" {
			pair.Refused(keyfile, savedKey, tv.host)
			return errNotPaired
		}
		fallthrough
	case "error":
		var refused tvError
		if errors.As(refusal(msg), &refused) {
			words := strings.Fields(refused.text)
			if refused.code == "401" || refused.code == "403" || len(words) > 0 && (words[0] == "401" || words[0] == "403") {
				return errNotPaired
			}
			return device.Wrap(device.ErrRefused, "registration refused", refused)
		}
	}
	return device.ErrBadReply
}
