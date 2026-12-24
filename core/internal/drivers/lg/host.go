package lg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/previous"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

const mdnsName = "LGwebOSTV.local"

// debug is a timing line on stderr with LGTV_DEBUG=1.
func debug(msg string) {
	if v := os.Getenv("LGTV_DEBUG"); v != "" && v != "0" {
		fmt.Fprintf(os.Stderr, "lgtv debug: %s\n", msg)
	}
}

// tvConf is the LG TV as set up: its name, address and MAC. It's empty when the TV beam
// picked isn't an LG, or there's none: then LGTV_HOST, or mDNS, finds one.
type tvConf struct{ name, host, mac string }

func confOf(c device.Config) tvConf {
	if c.Kind != "lg" {
		return tvConf{}
	}
	return tvConf{c.Name, c.Host, c.Field("mac")}
}

// override is LGTV_HOST: an LG TV given by address, for this command.
func override() string { return config.OtherAddress("lg") }

// elsewhere says whether LGTV_HOST points at another TV than the one set up.
func (c tvConf) elsewhere() bool { return override() != "" && override() != c.host }

var notAddrChars = regexp.MustCompile(`[^A-Za-z0-9.-]`)

// keyFile is the client key to pair with. An LGTV_HOST at another address than the
// configured TV's is another TV, with a key file of its own named from the address.
func (c tvConf) keyFile() (string, error) {
	return c.keyFileWithMove(true)
}

// keyFileWithMove can reuse a same-address override pairing without moving
// any files. For alert, retain the saved key and refuse another address.
func (c tvConf) keyFileWithMove(move bool) (string, error) {
	keyfile := pair.Path("lg", c.name, "client-key")
	own := func(addr string) string {
		addr = strings.Trim(notAddrChars.ReplaceAllString(addr, "_"), ".")
		if addr == "" {
			addr = "_"
		}
		return filepath.Join(filepath.Dir(keyfile), "override-"+addr+".lg-client-key")
	}
	if c.elsewhere() {
		if !move {
			return "", errors.New("the override is another TV")
		}
		return own(override()), nil
	}
	// A TV paired through LGTV_HOST and set up since keeps that pairing (moved, not copied)
	if c.host != "" {
		if _, err := os.Stat(keyfile); errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(own(c.host)); err == nil {
				if !move {
					return own(c.host), nil
				}
				if err := config.CopyPrivate(own(c.host), keyfile); err != nil {
					return "", fmt.Errorf("can't move the pairing key: %v", err)
				}
				os.Remove(own(c.host))
			}
		}
	}
	return keyfile, nil
}

// knock connects to the TV's port 3001 and lets go: whether it answered. It, lookUp and
// macOf are variables so the tests can stand in for the network.
var knock = func(host string) bool { return discover.Knock(host, "3001", 700*time.Millisecond) }

// lookUp is mDNS's address for a name; macOf the MAC of an address on this network.
var lookUp, macOf = discover.MDNS, discover.MAC

// sameTV says whether the TV at host has this MAC. Knocking first puts it in the ARP table.
func sameTV(host, mac string) bool {
	knock(host)
	return discover.SameMAC(macOf(host), mac)
}

// errNoTV is no LG TV set up, none given by LGTV_HOST, and none found by mDNS.
var errNoTV = device.Wrap(device.ErrUnreachable, "can't find the TV ("+mdnsName+"); set LGTV_HOST", device.ErrNoTV)

// findHost is the TV's address: LGTV_HOST, else the saved one while it answers, else
// LGwebOSTV.local when it's this TV (by its MAC), else the saved one (maybe in standby).
// With no address saved, LGwebOSTV.local is taken unless it's known to be another TV.
func (c tvConf) findHost() (string, error) {
	if override() != "" {
		return override(), nil
	}
	if c.host != "" && knock(c.host) {
		return c.host, nil
	}
	found := lookUp(mdnsName)
	if c.host == "" {
		switch {
		case found == "":
			return "", errNoTV
		case c.anotherTV(found):
			return "", device.Errorf(device.ErrUnreachable, fmt.Sprintf("an LG TV answers at %s, but its MAC address isn't %s's; if it is %[2]s, set tv.%[2]s.host in %[3]s",
				found, c.name, config.ConfigFile()))
		}
		return found, nil
	}
	if found != "" && c.mac != "" && sameTV(found, c.mac) {
		return found, nil
	}
	return c.host, nil
}

// anotherTV says whether the TV at host is known to have another MAC than the one saved: every
// LG TV answers to the same name (#834). Knocking first puts it in the ARP table.
func (c tvConf) anotherTV(host string) bool {
	if config.NormMAC(c.mac) == "" {
		return false
	}
	knock(host)
	mac := macOf(host)
	return mac != "" && !discover.SameMAC(mac, c.mac)
}

// remember stores the TV's address and MAC after a successful connection, unless
// LGTV_HOST is in use.
func remember(host string) {
	if override() != "" {
		return
	}
	if err := config.SaveTVConf("lg", host, macOf(host)); err != nil && !rimokonlog.NotSaved("lg", err) {
		debug(fmt.Sprintf("couldn't save the TV's address: %v", err))
	}
}

// previous is what was on before Beam opened each app, kept for close: the configured
// TV's by name, an LGTV_HOST's by address.
func (c tvConf) previous() previous.Store {
	key := c.name
	if c.elsewhere() {
		key = "@" + override()
	} else if key == "" {
		key = "lg"
	}
	return previous.Store{Kind: "lg", Key: key, Debug: debug}
}

func noteLaunch(c tvConf, app, before string) { c.previous().Note(app, before) }

func takePrevious(c tvConf, app string) string { return c.previous().Take(app) }

// Identity is the MAC address of the TV at the address set up, from this computer's neighbour
// table, as remember saves it (device.Identifier): it asks the TV nothing.
func (d *Driver) Identity(context.Context) string {
	if d.conf.host == "" {
		return ""
	}
	return macOf(d.conf.host)
}
