package lg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pair"
	"github.com/eyadsibai/beam-tv/core/internal/shared/previous"
)

const mdnsName = "LGwebOSTV.local"

// die prints "lgtv: msg" and exits 1, as the Python lgtv's sys.exit(f"lgtv: {msg}"). Only
// the commands that aren't in beam yet use it; the driver returns errors.
func die(msg string) {
	os.Stdout.Sync()
	fmt.Fprintf(os.Stderr, "lgtv: %s\n", msg)
	os.Exit(1)
}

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

// loadConf is the current TV when it's an LG (tvcommon.tv_conf("lg")), else empty: for
// the commands that aren't in beam yet, which still find the TV themselves.
func loadConf() tvConf {
	s, err := config.Settings()
	if err != nil {
		die(err.Error())
	}
	tv, err := config.ResolveTV("", s)
	if err != nil || tv == nil || tv.Value("kind") != "lg" {
		return tvConf{}
	}
	return tvConf{tv.Value("name"), tv.Value("host"), tv.Value("mac")}
}

// secret is the file of one of the current LG TV's keys (tvcommon.tv_secret("lg", name)).
func secret(name string) string { return pair.Path("lg", loadConf().name, name) }

// override is LGTV_HOST: an LG TV given by address, for this command.
func override() string { return os.Getenv("LGTV_HOST") }

// elsewhere says whether LGTV_HOST points at another TV than the one set up.
func (c tvConf) elsewhere() bool { return override() != "" && override() != c.host }

var notAddrChars = regexp.MustCompile(`[^A-Za-z0-9.-]`)

// keyFile is the client key to pair with. An LGTV_HOST at another address than the
// configured TV's is another TV, with a key file of its own named from the address.
func (c tvConf) keyFile() (string, error) {
	keyfile := pair.Path("lg", c.name, "client-key")
	own := func(addr string) string {
		addr = strings.Trim(notAddrChars.ReplaceAllString(addr, "_"), ".")
		if addr == "" {
			addr = "_"
		}
		return filepath.Join(filepath.Dir(keyfile), "override-"+addr+".lg-client-key")
	}
	if c.elsewhere() {
		return own(override()), nil
	}
	// A TV paired through LGTV_HOST and set up since keeps that pairing (moved, not copied)
	if c.host != "" {
		if _, err := os.Stat(keyfile); errors.Is(err, os.ErrNotExist) {
			if _, err := os.Stat(own(c.host)); err == nil {
				if err := config.CopyPrivate(own(c.host), keyfile); err != nil {
					return "", fmt.Errorf("can't move the pairing key: %v", err)
				}
				os.Remove(own(c.host))
			}
		}
	}
	return keyfile, nil
}

// knock connects to the TV's port 3001 and lets go: whether it answered.
func knock(host string) bool { return discover.Knock(host, "3001", 700*time.Millisecond) }

// sameTV says whether the TV at host has this MAC. Knocking first puts it in the ARP table.
func sameTV(host, mac string) bool {
	knock(host)
	return discover.SameMAC(discover.MAC(host), mac)
}

// errNoTV is no LG TV set up, none given by LGTV_HOST, and none found by mDNS.
var errNoTV = device.Errorf(device.ErrUnreachable, "can't find the TV ("+mdnsName+"); set LGTV_HOST")

// findHost is the TV's address: LGTV_HOST, else the saved one while it answers, else
// LGwebOSTV.local when it's this TV (by its MAC), else the saved one (maybe in standby).
func (c tvConf) findHost() (string, error) {
	if override() != "" {
		return override(), nil
	}
	if c.host != "" && knock(c.host) {
		return c.host, nil
	}
	found := discover.MDNS(mdnsName)
	if found != "" && (c.host == "" || c.mac != "" && sameTV(found, c.mac)) {
		return found, nil
	}
	if c.host == "" {
		return "", errNoTV
	}
	return c.host, nil
}

// tvHost is findHost for the commands not in beam yet: it exits when there's no TV.
func tvHost() string {
	h, err := loadConf().findHost()
	if err != nil {
		die(err.Error())
	}
	return h
}

// remember stores the TV's address and MAC after a successful connection, unless
// LGTV_HOST is in use.
func remember(host string) {
	if override() != "" {
		return
	}
	if err := config.SaveTVConf("lg", host, discover.MAC(host)); err != nil {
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
