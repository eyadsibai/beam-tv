package lg

import (
	"context"
	"errors"
	"fmt"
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
	host, key, err := d.messageTarget(ctx, direct, savedKeyFile)
	if err != nil {
		return err
	}
	return d.onMessageTV(ctx, direct, host, key, func(tv *TV, power string) error {
		if tvOff(power) {
			return d.notShown(device.ErrOff, "is off", "on", nil)
		}
		if power == screenOff {
			return d.notShown(device.ErrOff, "has its picture off", "tv screen on", nil)
		}
		return run(tv)
	})
}

var errMessageNotPaired = device.Errorf(device.ErrNotPaired, "not paired with the TV; pair it first with rimokon pair")

// messageTarget is the address a message goes to, and the TV's saved key.
func (d *Driver) messageTarget(ctx context.Context, direct bool, savedKeyFile func() (string, error)) (host, key string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	host = d.conf.host
	if direct {
		if over := override(); over != "" && over != host {
			return "", "", device.Errorf(device.ErrCantDo, "LGTV_HOST points at a different TV; no notification sent")
		}
		if host == "" {
			return "", "", device.Errorf(device.ErrCantDo, "set the TV's host first; no notification sent")
		}
	} else if host, err = d.conf.findHost(); err != nil {
		return "", "", err
	}
	if strings.ContainsAny(host, "/@?#") {
		return "", "", device.Errorf(device.ErrCantDo, "the TV's configured host isn't an address; no notification sent")
	}
	keyfile, err := savedKeyFile()
	if err != nil {
		return "", "", errMessageNotPaired
	}
	key, ok := pair.Load(keyfile)
	if !ok || key == "" {
		return "", "", errMessageNotPaired
	}
	return host, key, nil
}

const screenOff = "Screen Off"

// tvOff: the power states of a TV that answers while it's off.
func tvOff(power string) bool {
	switch power {
	case activeStandby, "Suspend", "Standby", "off":
		return true
	}
	return false
}

// onMessageTV runs run on a connection made with the saved key, with the TV's power state ("" when
// it doesn't say: some webOS models don't).
func (d *Driver) onMessageTV(ctx context.Context, direct bool, host, key string, run func(tv *TV, power string) error) error {
	tv := &TV{conf: d.conf, host: host, port: d.port, say: io.Discard}
	if direct {
		connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := ws.DialURL(connectCtx, &url.URL{Scheme: "wss", Host: net.JoinHostPort(host, d.port)}, nil)
		cancel()
		if err != nil {
			return d.notShown(device.ErrUnreachable, "is off or can't be reached", "on", err)
		}
		tv.startReading(conn)
	} else if err := tv.connectWithin(ctx, 14*time.Second); err != nil {
		return d.notShown(device.ErrUnreachable, "is off or can't be reached", "on", err)
	}
	defer tv.close()

	pairCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	err := tv.registerSavedKey(pairCtx, key)
	cancel()
	if err != nil {
		// Never wait for a second registration reply or save a replacement
		// key if the TV has forgotten the saved one.
		tv.ws.Abort()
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
		remember(host)
	}
	power := ""
	if p, err := tv.callWithin(ctx, "ssap://com.webos.service.tvpower/power/getPowerState", nil, 3*time.Second); err == nil {
		power, _ = p.Get("state").(string)
	}
	return run(tv, power)
}

// notShown is a message that nobody could see: how the TV is, and the command that turns it on.
func (d *Driver) notShown(kind error, how, on string, err error) error {
	cmd := "rimokon "
	if d.named() {
		cmd += "-t " + d.conf.name + " "
	}
	return device.Wrap(kind, fmt.Sprintf("%s %s, so the message wasn't shown. To turn it on: %s", d.theTV(), how, cmd+on), err)
}

// named says whether the TV has a name to call it by: one that LGTV_HOST points at hasn't.
func (d *Driver) named() bool { return d.conf.name != "" && !d.conf.elsewhere() }

func (d *Driver) theTV() string {
	if d.named() {
		return "the " + d.conf.name + " TV"
	}
	return "the TV"
}

// messageSettle is how long a TV that was woken gets, once it says it's on, before a message is
// sent: what it shows while it starts may cover it. (tests change it)
var messageSettle = 3 * time.Second

// WakeForMessage turns the TV on, or only its picture, and waits until it can show a message
// (device.MessageWaker). A TV that isn't paired is never turned on.
func (d *Driver) WakeForMessage(ctx context.Context, direct bool, say func(string)) error {
	keyFile := func() (string, error) { return d.conf.keyFileWithMove(!direct) }
	wait, cancel := context.WithTimeout(ctx, wakeWait)
	defer cancel()
	woken, lit, last := false, false, ""
	dark := func(err error) error {
		return device.Wrap(device.ErrOff, d.theTV()+" didn't turn its picture on, so the message wasn't shown", err)
	}
	type target struct {
		host, key string
		err       error
		answers   bool
	}
	for {
		// Finding the TV can take seconds, and can't be cut short: a stop leaves it behind.
		found := make(chan target, 1)
		go func() {
			host, key, err := d.messageTarget(wait, direct, keyFile)
			found <- target{host, key, err, err == nil && knock(host)}
		}()
		var to target
		select {
		case to = <-found:
		case <-ctx.Done():
			return ctx.Err()
		}
		err, power := to.err, "off"
		if err != nil && wait.Err() == nil {
			return err
		}
		if to.answers {
			err = d.onMessageTV(wait, direct, to.host, to.key, func(tv *TV, now string) error {
				power = now
				if power != screenOff {
					return nil
				}
				defer context.AfterFunc(wait, tv.ws.Abort)()
				return setScreen(tv, true)
			})
		}
		if wait.Err() != nil { // the time ended this look too: it says nothing about the TV
			if err := ctx.Err(); err != nil {
				return err
			}
			if last == screenOff {
				return dark(nil)
			}
			return device.Errorf(device.ErrOff, d.theTV()+" was asked to turn on, but didn't in time, so the message wasn't shown; "+wifiHint)
		}
		last = power
		// While it starts, a TV may drop a connection or not answer yet.
		if err != nil && (!woken || errors.Is(err, device.ErrNotPaired)) {
			var e *device.Error
			if power == screenOff {
				return dark(err)
			} else if !errors.As(err, &e) || e.Kind != device.ErrUnreachable {
				return err
			}
		}
		switch {
		case err == nil && power == screenOff:
			if !lit {
				say(screenLit)
				lit = true
			}
		case err == nil && !tvOff(power):
			if woken {
				return sleepCtx(ctx, messageSettle)
			}
			return nil
		default:
			if _, err := d.conf.wake(); err != nil {
				return device.Wrap(device.ErrOff, d.theTV()+" is off or can't be reached, so the message wasn't shown. It can't be turned on: "+err.Error(), err)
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
func (tv *TV) registerSavedKey(ctx context.Context, savedKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, tv.ws.Abort)
	defer stop()
	payload := registrationPayload()
	payload["client-key"] = savedKey
	if err := tv.send(map[string]any{"type": "register", "id": "register", "payload": payload}); err != nil {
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
