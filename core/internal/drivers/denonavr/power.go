package denonavr

import (
	"context"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

func (s *Speaker) Power(ctx context.Context, on bool) error {
	value := "STANDBY"
	if on {
		value = "ON"
	}
	return s.withConn(ctx, func(c *connection) error { return c.change("PW", value, validPower) })
}

func (s *Speaker) Input(ctx context.Context, value string) error {
	if !ValidInput(value) {
		return device.Errorf(device.ErrCantDo, "unknown AVR input. See rimokon help speaker")
	}
	return s.withConn(ctx, func(c *connection) error { return c.change("SI", value, validLabel) })
}

func (s *Speaker) SoundMode(ctx context.Context, value string) error {
	if !ValidMode(value) {
		return device.Errorf(device.ErrCantDo, "unknown AVR sound mode. See rimokon help speaker")
	}
	return s.withConn(ctx, func(c *connection) error { return c.change("MS", value, validLabel) })
}

// LinkPower handles explicit TV-to-receiver wake and input selection. IP
// Control is a one-shot unauthenticated protocol: an asynchronous power event,
// or an AVR at the same address later, cannot prove continuity of that wake.
// TV off therefore never contacts the receiver. Explicit Power(false) remains
// available to the user.
func (s *Speaker) LinkPower(ctx context.Context, link device.ReceiverLink, on bool) error {
	if !on {
		return nil
	}
	ip, ok := netdial.Literal(s.info.Host)
	if !ok {
		return device.Errorf(device.ErrCantDo, "linked AVR power needs a literal unicast receiver address")
	}
	ip, ok = canonicalAddress(ip)
	if !ok {
		return device.Errorf(device.ErrCantDo, "linked AVR power needs a literal unicast receiver address with a valid scope")
	}
	if link.TVName == "" || link.TVKind == "" || !ValidInput(link.Input) {
		return device.Errorf(device.ErrCantDo, "linked AVR power needs an exact TV and supported speaker_input")
	}
	if link.TVKind == "cec" {
		if link.TVHost == "" || strings.EqualFold(link.TVHost, "auto") || link.CECAddress < 0 || link.CECAddress > 14 {
			return device.Errorf(device.ErrCantDo, "linked AVR power needs an explicit CEC adapter and logical address")
		}
	} else {
		tvIP, ok := netdial.Literal(link.TVHost)
		if !ok {
			return device.Errorf(device.ErrCantDo, "linked AVR power needs a literal unicast TV address")
		}
		if _, ok := canonicalAddress(tvIP); !ok {
			return device.Errorf(device.ErrCantDo, "linked AVR power needs a literal unicast TV address with a valid scope")
		}
	}
	return s.pinned(ip).withConn(ctx, func(c *connection) error {
		if err := c.change("PW", "ON", validPower); err != nil {
			return err
		}
		return c.change("SI", link.Input, validLabel)
	})
}
