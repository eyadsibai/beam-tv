package castv2

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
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
	Inactive    bool    // the receiver explicitly says the display is off or on another input
	Level       float64 // 0 to 1 (1 when the device doesn't say)
	VolumeKnown bool    // the receiver explicitly reported a valid level
	Muted       bool
	MutedKnown  bool
	AppID       string
	DisplayName string
	Namespaces  []string
	SessionID   string
	TransportID string
	StatusText  string
}

// UpperVolumePercent gives the integer upper bound of a reported level.
// Compare in the receiver's units after rounding to avoid floating-point
// multiplication nudging an exact percentage above its own bound.
func (s ReceiverStatus) UpperVolumePercent() (int, bool) {
	if !s.VolumeKnown || s.Level < 0 || s.Level > 1 || math.IsNaN(s.Level) {
		return 0, false
	}
	percent := int(math.RoundToEven(s.Level * 100))
	if s.Level > float64(percent)/100 {
		percent++
	}
	return percent, true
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
	level := Number{Value: 1}
	set(&level, vol, "level", number)
	_, known := number(vol["level"])
	s := ReceiverStatus{Level: level.Value, VolumeKnown: known && level.Value >= 0 && level.Value <= 1}
	s.Muted, s.MutedKnown = vol["muted"].(bool)
	s.Inactive = st["isStandBy"] == true || st["isActiveInput"] == false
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
// LOAD_FAILED, INVALID_REQUEST, ...) and its reason, if it gave one. Both are the device's
// own text, so Error doesn't repeat them.
type RefusedError struct {
	Type, Reason string
}

func (e RefusedError) Error() string { return "the device refused it" }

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
// the status the device answers with, the app's transport in it. A launch the device
// cancelled (another app was closing, say) is asked for once more, as pychromecast did. All
// of it together takes one request's timeout at most.
func (c *Conn) Launch(ctx context.Context, appID string) (ReceiverStatus, error) {
	if st := c.Receiver(); launched(st, appID) {
		return st, nil
	}
	whole, cancel := context.WithTimeout(ctx, c.request)
	defer cancel()
	limit := c.request
	if dl, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(dl).Round(time.Millisecond))
	}
	st, err := c.launch(whole, appID)
	if errors.As(err, new(TimeoutError)) {
		err = TimeoutError{limit} // not what was left for its last step
	}
	return st, err
}

func (c *Conn) launch(ctx context.Context, appID string) (ReceiverStatus, error) {
	st, err := c.receiverRequest(ctx, Payload{"type": "LAUNCH", "appId": appID})
	if re, ok := err.(RefusedError); ok && re.Type == "LAUNCH_ERROR" && re.Reason == "CANCELLED" {
		st, err = c.receiverRequest(ctx, Payload{"type": "LAUNCH", "appId": appID})
	}
	if err != nil || launched(st, appID) {
		return st, err
	}
	up, err := c.appUp(ctx, appID)
	if _, ok := err.(TimeoutError); ok {
		return st, errors.New("the app didn't start")
	}
	if err != nil {
		return st, err
	}
	return up, nil
}

// appUp waits for the status that has the app appID on the device, for a launch answered
// before the app was up: it follows, or came already.
func (c *Conn) appUp(ctx context.Context, appID string) (ReceiverStatus, error) {
	var up ReceiverStatus
	errUp := errors.New("up already")
	p, err := c.Await(ctx, c.request, func(m Message, p Payload) bool {
		return m.Namespace == NSReceiver && Type(p) == "RECEIVER_STATUS" && launched(parseReceiverStatus(p), appID)
	}, func(context.Context) error {
		if up = c.Receiver(); launched(up, appID) {
			return errUp
		}
		return nil
	})
	if err == errUp {
		return up, nil // the one that passed: the device may have another app on it by now
	}
	if err != nil {
		return ReceiverStatus{}, err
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
