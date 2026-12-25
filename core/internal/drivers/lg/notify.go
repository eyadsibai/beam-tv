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
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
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
	return d.atMessageHost(ctx, direct, func(host string) error {
		return d.notifyAt(ctx, host, direct, savedKeyFile, run)
	})
}

// atMessageHost calls use with the address a message goes to: direct is the exact saved one.
func (d *Driver) atMessageHost(ctx context.Context, direct bool, use func(host string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !direct || demomode.Active() != nil {
		// In a demo withHost checks only the owned endpoint. Even a
		// direct message must pass that check before reading a saved key.
		return d.conf.withHost(ctx, use)
	}
	host := d.conf.host
	if over := override(); over != "" && over != host {
		return device.Errorf(device.ErrCantDo, "LGTV_HOST points at a different TV; no notification sent")
	}
	if host == "" {
		return device.Errorf(device.ErrCantDo, "set the TV's host first; no notification sent")
	}
	return use(host)
}

// CheckMessage uses the same saved-key and power check as a toast, without
// sending a toast. DLNA can also work without a webOS pairing.
func (d *Driver) CheckMessage(ctx context.Context, host string) error {
	if demo := demomode.Active(); demo != nil && host != demo.Endpoints().LGTLS.Addr().String() {
		return demomode.ErrOutside
	}
	keyFile := d.conf.keyFile
	if host == d.conf.host && d.conf.elsewhere() {
		// CAST_HOST selected the configured TV even though LGTV_HOST
		// names another. Never send the override's key to the saved TV.
		keyFile = func() (string, error) { return pair.Path("lg", d.conf.name, clientKey), nil }
	}
	return d.notifyAt(ctx, host, true, keyFile, nil)
}

// A nil run checks power for a video message. A missing webOS key
// leaves power unknown, but a key rejected by the TV ends the attempt.
func (d *Driver) notifyAt(ctx context.Context, host string, direct bool, savedKeyFile func() (string, error), run func(*TV) error) error {
	return d.messageAt(ctx, host, direct, savedKeyFile, run != nil, func(tv *TV, name, power string) error {
		if err := device.MessagePower(name, power); err != nil {
			return err
		}
		if run != nil {
			return run(tv)
		}
		return nil
	})
}

var errMessageNotPaired = device.Errorf(device.ErrNotPaired, "not paired with the TV; pair it first with rimokon pair")

// messageKey is the key to register with at host, and its file: "" when there's none to be had.
// One the TV has refused is as good as none, whoever sends the message: it doesn't wait for a yes.
func messageKey(host string, savedKeyFile func() (string, error)) (keyfile, key string, err error) {
	if strings.ContainsAny(host, "/@?#") {
		return "", "", device.Errorf(device.ErrCantDo, "the TV's configured host isn't an address; no notification sent")
	}
	if keyfile, err = savedKeyFile(); err != nil {
		return "", "", errMessageNotPaired
	}
	key, _ = pair.Load(keyfile)
	if key != "" && pair.NotPaired(keyfile, key, host) {
		return "", "", errMessageNotPaired
	}
	return keyfile, key, nil
}

// messageAt calls use on a connection made with the saved key, with the TV's name and its power
// state ("" when it doesn't say).
func (d *Driver) messageAt(ctx context.Context, host string, direct bool, savedKeyFile func() (string, error), needsKey bool, use func(tv *TV, name, power string) error) error {
	keyfile, key, err := messageKey(host, savedKeyFile)
	if err != nil {
		return err
	}
	if key == "" {
		if needsKey {
			return errMessageNotPaired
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
			return errMessageNotPaired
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
	// Some webOS models do not expose this query. A known off state is refused,
	// but a paired TV that answers other requests without a power state isn't.
	power := ""
	if p, err := tv.callWithin(ctx, "ssap://com.webos.service.tvpower/power/getPowerState", nil, 3*time.Second); err == nil {
		power, _ = p.Get("state").(string)
	}
	return use(tv, name, power)
}

// messageSettle is how long a TV that was woken gets, once it says it's on, before a message is
// sent: what it shows while it starts may cover it. (tests change it)
var messageSettle = 3 * time.Second

// WakeForMessage turns the TV on, or only its picture, and waits until it can show a message
// (device.MessageWaker). A TV that isn't paired is never turned on.
func (d *Driver) WakeForMessage(ctx context.Context, direct bool, say func(string)) error {
	if demomode.Active() != nil {
		// The wake path probes the standard port and may send a wake packet.
		return demomode.ErrOutside
	}
	const screenOff = "Screen Off"
	theTV := "the TV"
	if d.conf.name != "" && !d.conf.elsewhere() {
		theTV = "the " + d.conf.name + " TV"
	}
	dark := func(err error) error {
		return device.Wrap(device.ErrOff, theTV+" didn't turn its picture on, so the message wasn't shown", err)
	}
	deadline := time.Now().Add(wakeWait)
	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	// look finds the TV, which may come up at a new address, and turns its picture on if only that
	// is off. power is "off" for a TV that doesn't answer.
	look := func() (power string, err error) {
		keyFile := func() (string, error) { return d.conf.keyFileWithMove(!direct) }
		err = d.atMessageHost(wait, direct, func(host string) error {
			power = "off"
			if _, key, err := messageKey(host, keyFile); err != nil {
				return err
			} else if key == "" {
				return errMessageNotPaired
			}
			if !knock(host) { // sooner than a connection that isn't answered
				return device.MessageUnreachable(d, "", nil)
			}
			return d.messageAt(wait, host, direct, keyFile, true, func(tv *TV, _, now string) error {
				if power = now; power != screenOff {
					return nil
				}
				defer context.AfterFunc(wait, tv.ws.Abort)()
				return setScreen(tv, true)
			})
		})
		return power, err
	}
	// With another TV at the saved address, this one can still be found by its name.
	findable := !direct && override() == "" && !discover.Off() && !route.Remote(d.conf.host)
	woken, lit, last := false, false, ""
	type looked struct {
		power string
		err   error
	}
	for {
		// Finding the TV can take seconds, and can't be cut short: a stop leaves it behind.
		done := make(chan looked, 1)
		go func() {
			power, err := look()
			done <- looked{power, err}
		}()
		var now looked
		select {
		case now = <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		power, err := now.power, now.err
		if err := ctx.Err(); err != nil {
			return err
		}
		// The time ended this look too, so it says nothing about the TV. (By the clock: a connection
		// can end at the deadline a moment before wait does.)
		if !time.Now().Before(deadline) {
			if last == screenOff {
				return dark(nil)
			}
			return device.Errorf(device.ErrOff, theTV+" was asked to turn on, but didn't in time, so the message wasn't shown; "+wifiHint)
		}
		last = power
		var e *device.Error // its own kind: a connection lost later has "unreachable" under it
		gone := errors.As(err, &e) && e.Kind == device.ErrUnreachable
		switch otherTV := errors.Is(err, errOtherLG); {
		case err == nil || gone || otherTV && findable:
		case power == screenOff && !woken:
			return dark(err)
		case !woken || otherTV || errors.Is(err, device.ErrNotPaired):
			return err
		} // else: while it starts, a TV may drop a connection or not answer yet
		switch {
		case err == nil && power == screenOff:
			if !lit {
				say(screenLit)
				lit = true
			}
		case err == nil && device.MessagePower("", power) == nil:
			if woken {
				return sleepCtx(ctx, messageSettle)
			}
			return nil
		default:
			if _, err := d.conf.wake(); err != nil {
				return device.Wrap(device.ErrOff, theTV+" is off or can't be reached, so the message wasn't shown. It can't be turned on: "+err.Error(), err)
			}
			if !woken {
				say(wakingUp)
				woken = true
			}
		}
		sleepCtx(wait, wakeEvery)
	}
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
