package samsung

import (
	"context"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
)

// Which TV answers at the address, and where this one is when it isn't there any more (#187).

// spot is where the TV is, once a command has looked. The driver pairAt makes for another address
// has one of its own.
type spot struct {
	mu     sync.Mutex
	host   string // where something answered that isn't another TV, "" until then
	looked bool   // it was looked for elsewhere, which is done once
}

// They're variables so the tests can stand in for the network.
var (
	macOf = func(host string) string { return discover.MACWithin(host, 200*time.Millisecond) }
	again = discover.SamsungAgain
)

const (
	knockWait    = 700 * time.Millisecond
	identityWait = 2 * time.Second // for the TV to say which it is
)

// where is the TV's address, asked before anything goes to the TV. Another TV there is
// follow.ErrAnother, unless this one is found elsewhere. One that can't be told, with no MAC address
// saved, say, is taken for the TV. An address SAMSUNGTV_HOST gives is never left for another.
func (d *Driver) where(ctx context.Context) (string, error) {
	h, err := d.address()
	if err != nil || d.elsewhere() || config.NormMAC(d.mac) == "" {
		return h, err
	}
	at := d.at
	if at == nil {
		at = &spot{}
	}
	at.mu.Lock()
	defer at.mu.Unlock()
	if at.host != "" {
		return at.host, nil
	}
	answers := false
	way := follow.Way{Saved: h, Answers: func() bool {
		answers = discover.Knock(h, d.infoPort, knockWait)
		return answers
	}}
	if override() == "" && !at.looked {
		way.Find = func(ctx context.Context) string {
			at.looked = true
			return again(ctx, func(ctx context.Context, host string) bool {
				in, ok := d.deviceInfo(ctx, host, identityWait)
				return ok && d.whose(in, macOf(host)) == same
			})
		}
	}
	host := h
	err = way.Use(ctx, func(there string) error {
		host = there
		if there != h {
			at.host = there
			follow.Remember("samsung", d.name, h, there)
			return nil
		}
		if !answers {
			return nil // in standby, or gone: the request that follows says so
		}
		if d.whoseAt(ctx, h) == another {
			return follow.ErrAnother
		}
		if ctx.Err() == nil {
			at.host = h
		}
		return nil
	})
	return host, err
}

// now is the address last used, for a message or a note.
func (d *Driver) now() string {
	if at := d.at; at != nil && !d.elsewhere() {
		at.mu.Lock()
		defer at.mu.Unlock()
		if at.host != "" {
			return at.host
		}
	}
	h, _ := d.address()
	return h
}

// followed says whether host is where the TV was found, by its MAC address, instead of the one saved.
func (d *Driver) followed(host string) bool {
	return d.name != "" && override() == "" && host != d.host
}

// whose is which TV something is.
type whose int

const (
	unknown whose = iota
	same
	another
)

// whoseAt is which TV answers at host. The neighbour table often tells, without asking the TV.
func (d *Driver) whoseAt(ctx context.Context, host string) whose {
	mac := macOf(host)
	if discover.SameMAC(mac, d.mac) {
		return same
	}
	in, ok := d.deviceInfo(ctx, host, identityWait)
	if !ok {
		return unknown
	}
	return d.whose(in, mac)
}

// whose is which TV gave this device info, at an address with this MAC address in the neighbour table.
// The info has the TV's Wi-Fi address, also when it's on a cable, and the one saved may be the cable's,
// typed in for Wake-on-LAN. So it's another TV only when both are known and neither is the one saved.
func (d *Driver) whose(in info, neighbour string) whose {
	wifi, _ := in.dev.Get("wifiMac").(string)
	switch {
	case config.NormMAC(d.mac) == "":
		return unknown
	case discover.SameMAC(wifi, d.mac) || discover.SameMAC(neighbour, d.mac):
		return same
	case known(wifi) && known(neighbour):
		return another
	}
	return unknown
}

// known says whether a MAC address is one a TV can have.
func known(mac string) bool {
	m := config.NormMAC(mac)
	return m != "" && m != "000000000000"
}

// anotherAt says whether the TV that gave this device info at h isn't the one saved.
func (d *Driver) anotherAt(h string, in info) bool {
	return !d.elsewhere() && d.whose(in, macOf(h)) == another
}
