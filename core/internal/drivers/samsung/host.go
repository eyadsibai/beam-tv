package samsung

import (
	"context"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
)

// Which TV answers at the address, and where this one is when it isn't there any more (#187).

// spot is where the TV is, once a command has looked. The driver pairAt makes for another address
// has one of its own.
type spot struct {
	mu     sync.Mutex
	moved  string    // where it was found instead of the address saved, "" while it wasn't
	asked  time.Time // when something that isn't another TV last answered at its address
	looked time.Time // when it was last looked for elsewhere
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

// How long an answer to who's there holds, and how long after a search the next may come. A short
// command searches once at most. A program that stays open asks again, as the address may be another
// TV's by then. The tests change them.
var (
	trusted     = 5 * time.Second
	searchEvery = time.Minute
)

// where is the TV's address, asked before anything goes to the TV. Another TV there is
// follow.ErrAnother, unless this one is found elsewhere. One that can't be told, with no MAC address
// saved, say, is taken for the TV. An address SAMSUNGTV_HOST gives is never left for another.
func (d *Driver) where(ctx context.Context) (string, error) {
	h, _, err := d.find(ctx, trusted)
	return h, err
}

// whereNow is where for what shows the TV's token: who's there is asked each time. What doesn't say has to
// be the TV as far as the neighbour table knows, once it's connected to (notAStranger).
func (d *Driver) whereNow(ctx context.Context) (h string, saysNothing bool, err error) {
	h, who, err := d.find(ctx, 0)
	return h, who == silent, err
}

// errDoesntSay isn't follow.ErrAnother: a TV on a cable that's saved with its Wi-Fi address looks like this
// until it has started.
var errDoesntSay = device.Errorf(device.ErrNoAnswer, "something answers at the TV's address, but doesn't say which TV it is, "+
	"so the pairing token wasn't sent. If the TV is starting, try again in a minute")

func (d *Driver) find(ctx context.Context, trust time.Duration) (string, whose, error) {
	who := unknown
	h, err := d.address()
	if err != nil || d.elsewhere() || config.NormMAC(d.mac) == "" {
		return h, who, err
	}
	at := d.at
	if at == nil {
		at = &spot{}
	}
	at.mu.Lock()
	defer at.mu.Unlock()
	if at.moved != "" && override() == "" {
		h = at.moved
	}
	if time.Since(at.asked) < trust {
		return h, who, nil
	}
	answers := false
	way := follow.Way{Saved: h, Answers: func() bool {
		answers = discover.Knock(h, d.infoPort, knockWait)
		return answers
	}}
	if override() == "" && !d.pinned && (at.looked.IsZero() || time.Since(at.looked) >= searchEvery) {
		way.Find = func(ctx context.Context) string {
			defer func() { at.looked = time.Now() }()
			return again(ctx, d.proven)
		}
	}
	host := h
	err = way.Use(ctx, func(there string) error {
		host = there
		if there != h {
			who = same // proven
			at.moved, at.asked = there, time.Now()
			follow.Remember("samsung", d.name, h, there)
			return nil
		}
		who = silent
		if answers {
			who = d.whoseAt(ctx, h)
		}
		if who == another {
			return follow.ErrAnother
		}
		if answers && ctx.Err() == nil { // else it's in standby, or gone: the request that follows says so
			at.asked = time.Now()
		}
		return nil
	})
	return host, who, err
}

// proven says whether what answered a search at host is the TV, by the neighbour table alone. What it
// says of itself proves nothing: while the TV is off, anything on the network can give its MAC
// address, and would get its token. Knocking first puts it in the table.
func (d *Driver) proven(_ context.Context, host string) bool {
	discover.Knock(host, d.infoPort, knockWait)
	return discover.SameMAC(macOf(host), d.mac)
}

// now is the address last used, for a message or a note.
func (d *Driver) now() string {
	if at := d.at; at != nil && override() == "" {
		at.mu.Lock()
		defer at.mu.Unlock()
		if at.moved != "" {
			return at.moved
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
	silent        // it doesn't say anything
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
		return silent
	}
	return d.whose(in, mac)
}

// notAStranger is errDoesntSay when the neighbour table has another MAC address at host than the one saved.
// It's asked of what says nothing on 8001, on the connection the token would go over: a look beforehand
// would miss what answers only then.
func (d *Driver) notAStranger(host string) error {
	if mac := macOf(host); known(mac) && !discover.SameMAC(mac, d.mac) {
		return errDoesntSay
	}
	return nil
}

// whose is which TV gave this device info, at an address with this MAC address in the neighbour table.
// The info has the TV's Wi-Fi address, also when it's on a cable, and the one saved may be the cable's,
// typed in for Wake-on-LAN. So it's another TV only when both are known and neither is the one saved.
//
// So a device at the saved address that gives the TV's Wi-Fi address for its own is taken for the TV, and gets
// its token (#901). The neighbour table can't tell it from the TV on a cable or behind a repeater, and
// refusing those until they're paired again is worse.
//
// What answers without giving a MAC address is unknown, and gets the token too: refusing it wouldn't stop who
// poses on purpose, as a TV tells its address to anyone, and would lock out a TV that moved to a cable.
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
