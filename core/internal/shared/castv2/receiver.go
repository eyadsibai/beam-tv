package castv2

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// App ids Beam knows.
const (
	MediaReceiver = "CC1AD845" // Google's Default Media Receiver: plays a link
	YouTubeApp    = "233637DE"
	Backdrop      = "E8C28D3C" // the idle screen
)

// ReceiverStatus is the device's RECEIVER_STATUS, as pychromecast reads it: its volume,
// and the app on it (the first of its applications), if any.
type ReceiverStatus struct {
	Level       float64 // 0 to 1 (1 when the device doesn't say)
	Muted       bool
	AppID       string
	DisplayName string
	Namespaces  []string
	SessionID   string
	TransportID string
	StatusText  string
}

// HasNamespace says whether the app on the device speaks ns.
func (s ReceiverStatus) HasNamespace(ns string) bool { return slices.Contains(s.Namespaces, ns) }

func str(p Payload, k string) string {
	s, _ := p[k].(string)
	return s
}

func obj(p Payload, k string) Payload {
	o, _ := p[k].(map[string]any)
	return o
}

func parseReceiverStatus(p Payload) ReceiverStatus {
	st := obj(p, "status")
	vol := obj(st, "volume")
	s := ReceiverStatus{Level: 1}
	if l, ok := vol["level"].(float64); ok {
		s.Level = l
	}
	s.Muted, _ = vol["muted"].(bool)
	apps, _ := st["applications"].([]any)
	if len(apps) > 0 {
		app, _ := apps[0].(map[string]any)
		s.AppID, s.DisplayName = str(app, "appId"), str(app, "displayName")
		s.SessionID, s.TransportID, s.StatusText = str(app, "sessionId"), str(app, "transportId"), str(app, "statusText")
		nss, _ := app["namespaces"].([]any)
		for _, n := range nss {
			if name := str(asPayload(n), "name"); name != "" {
				s.Namespaces = append(s.Namespaces, name)
			}
		}
	}
	return s
}

func asPayload(v any) Payload {
	p, _ := v.(map[string]any)
	return p
}

// Receiver is the device's latest receiver status: the first came with Dial, and the
// device sends one whenever it changes.
func (c *Conn) Receiver() ReceiverStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.receiver == nil {
		return ReceiverStatus{Level: 1}
	}
	return *c.receiver
}

// RefusedError is the device's answer refusing a request: its type (LAUNCH_ERROR,
// LOAD_FAILED, INVALID_REQUEST, ...) and its reason, if it gave one.
type RefusedError struct {
	Type, Reason string
}

func (e RefusedError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return e.Type
}

// receiverRequest asks the device something whose answer is a RECEIVER_STATUS.
func (c *Conn) receiverRequest(ctx context.Context, payload Payload) (ReceiverStatus, error) {
	p, err := c.Request(ctx, Platform, NSReceiver, payload)
	if err != nil {
		return ReceiverStatus{}, err
	}
	if Type(p) != "RECEIVER_STATUS" {
		return ReceiverStatus{}, RefusedError{Type(p), str(p, "reason")}
	}
	return parseReceiverStatus(p), nil
}

// GetStatus asks the device for its receiver status.
func (c *Conn) GetStatus(ctx context.Context) (ReceiverStatus, error) {
	return c.receiverRequest(ctx, Payload{"type": "GET_STATUS"})
}

// Launch starts the app appID on the device (when it isn't on it already) and returns
// the status the device answers with, the app's transport in it.
func (c *Conn) Launch(ctx context.Context, appID string) (ReceiverStatus, error) {
	if st := c.Receiver(); launched(st, appID) {
		return st, nil
	}
	st, err := c.receiverRequest(ctx, Payload{"type": "LAUNCH", "appId": appID})
	if err != nil || launched(st, appID) {
		return st, err
	}
	// Answered before the app was up: its own status follows (or came already)
	errUp := errors.New("up already")
	p, err := c.Await(ctx, c.request, func(m Message, p Payload) bool {
		return m.Namespace == NSReceiver && Type(p) == "RECEIVER_STATUS" && launched(parseReceiverStatus(p), appID)
	}, func() error {
		if launched(c.Receiver(), appID) {
			return errUp
		}
		return nil
	})
	if err == errUp {
		return c.Receiver(), nil
	}
	if err != nil {
		if _, ok := err.(TimeoutError); ok {
			return st, fmt.Errorf("the app didn't start: the device has %q on it", st.AppID)
		}
		return st, err
	}
	return parseReceiverStatus(p), nil
}

// launched says whether st has the app appID on the device, with its transport.
func launched(st ReceiverStatus, appID string) bool { return st.AppID == appID && st.TransportID != "" }

// SetVolume sets the device's volume, level from 0 to 1 (held to that).
func (c *Conn) SetVolume(ctx context.Context, level float64) (ReceiverStatus, error) {
	return c.receiverRequest(ctx, Payload{"type": "SET_VOLUME", "volume": Payload{"level": min(max(0, level), 1)}})
}

// SetMuted mutes or unmutes the device.
func (c *Conn) SetMuted(ctx context.Context, muted bool) (ReceiverStatus, error) {
	return c.receiverRequest(ctx, Payload{"type": "SET_VOLUME", "volume": Payload{"muted": muted}})
}
