package lg

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pair"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
)

// Notify delivers one toast only to the selected, already paired TV whose
// screen is confirmed on. There is no discovery, wake, or retry in this path.
// webOS can prompt for a revoked saved key; quiet registration stops on that
// first reply rather than completing pairing.
func (d *Driver) Notify(ctx context.Context, msg string) error {
	host := d.conf.host
	if over := override(); over != "" {
		if d.conf.name != "" && over != host {
			return device.Errorf(device.ErrCantDo, "LGTV_HOST points at a different TV; no notification sent")
		}
		host = over
	}
	if host == "" {
		return device.Errorf(device.ErrCantDo, "set the TV's host first; no notification sent")
	}
	if strings.ContainsAny(host, "/@?#") {
		return device.Errorf(device.ErrCantDo, "the TV's configured host isn't an address; no notification sent")
	}
	notPaired := device.Errorf(device.ErrNotPaired, "not paired with the TV; pair it first with beam pair")
	keyfile, err := d.conf.keyFile()
	if err != nil {
		return notPaired
	}
	key, ok := pair.Load(keyfile)
	if !ok || key == "" {
		return notPaired
	}

	// One direct connection to the saved address. The usual connect path
	// finds an address and races a stalled handshake; neither is wanted here.
	connectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	conn, err := ws.DialURL(connectCtx, &url.URL{Scheme: "wss", Host: net.JoinHostPort(host, d.port)}, nil)
	cancel()
	if err != nil {
		return device.Wrap(device.ErrUnreachable, "the TV couldn't be reached; no notification sent", err)
	}
	tv := &TV{conf: d.conf, host: host, port: d.port, say: io.Discard}
	tv.startReading(conn)
	defer tv.close()

	pairCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	err = tv.registerForNotification(pairCtx, key)
	cancel()
	if err != nil {
		// Never wait for a second registration reply or save a replacement
		// key if the TV has forgotten the saved one.
		tv.ws.Abort()
		if errors.Is(err, errNotPaired) {
			return notPaired
		}
		kind := device.ErrNoAnswer
		if errors.Is(err, device.ErrBadReply) {
			kind = device.ErrBadReply
		}
		return device.Wrap(kind, "can't confirm pairing with the TV; no notification sent", err)
	}
	p, err := tv.callWithin(ctx, "ssap://com.webos.service.tvpower/power/getPowerState", nil, 3*time.Second)
	if err != nil {
		return device.Wrap(device.ErrBadReply, "can't confirm the TV's screen is on; no notification sent", err)
	}
	power, _ := p.Get("state").(string)
	switch power {
	case "Active":
	case "Active Standby", "Screen Off", "Suspend", "Standby", "off":
		return device.Errorf(device.ErrOff, "the TV's screen is not on; no notification sent")
	default:
		return device.Errorf(device.ErrBadReply, "can't confirm the TV's screen is on; no notification sent")
	}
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
}

// registerForNotification gives webOS only the saved key. The first response
// must acknowledge exactly that key. A toast is never permission to pair, to
// accept a replacement key, or to rewrite the pairing file.
func (tv *TV) registerForNotification(ctx context.Context, savedKey string) error {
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
	case "error":
		return errNotPaired
	case "response":
		if payloadOf(msg).Get("pairingType") == "PROMPT" {
			return errNotPaired
		}
	}
	return device.ErrBadReply
}
