package device

import (
	"context"
	"fmt"
)

// MessageChecker checks a selected receiver without waking it, showing
// anything or pairing. The caller has already resolved the address.
type MessageChecker interface {
	CheckMessage(ctx context.Context, host string) error
}

// MessagePower reports a known off state. A receiver that doesn't report
// power can still show a message.
func MessagePower(name, power string) error {
	switch power {
	case "Active Standby", "Suspend", "Standby", "standby", "off":
		return notShown(name, ErrOff, "is off", "on", nil)
	case "Screen Off":
		return notShown(name, ErrOff, "has its picture off", "tv screen on", nil)
	}
	return nil
}

// MessageUnreachable is only for a connection failure before delivery.
func MessageUnreachable(name string, cause error) error {
	return notShown(name, ErrUnreachable, "is off or can't be reached", "on", cause)
}

func notShown(name string, kind error, how, on string, cause error) error {
	tv, cmd := "the TV", "rimokon "
	if name != "" {
		tv, cmd = "the "+name+" TV", "rimokon -t "+name+" "
	}
	return Wrap(kind, fmt.Sprintf("%s %s, so the message wasn't shown. To turn it on: %s", tv, how, cmd+on), cause)
}
