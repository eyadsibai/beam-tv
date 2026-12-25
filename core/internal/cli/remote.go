package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

func remoteTV(tv *config.Dict) bool {
	return tv != nil && route.To(tv.Value("host"), tv.Value("remote")).Remote()
}

// The owner supplies the kind. A successful directed TCP connect is
// enough to start that driver's normal pairing flow, never to guess another host.
func (b *beam) remoteSetup(ctx context.Context, args []string) error {
	if (len(args) != 4 && len(args) != 6) || args[0] != "--remote" || args[2] != "--kind" || (len(args) == 6 && args[4] != "--name") {
		return errors.New("usage: rimokon setup --remote HOST --kind KIND [--name NAME]")
	}
	host, kind := args[1], args[3]
	if !device.Has(kind) || len(device.About(kind).Ports) == 0 {
		return errors.New("choose a network TV kind from: " + strings.Join(device.Kinds(), ", "))
	}
	if !validEndpoint(host) {
		return errors.New("give one TV address or DNS name")
	}
	if config.OtherAddress(kind) != "" || os.Getenv(config.CastAddressVariable) != "" {
		return errors.New("unset the TV host override before directed setup")
	}
	s, err := config.Settings()
	if err != nil {
		return err
	}
	names, all := config.TVs(s)
	name := freshName(kind, "tv", names)
	if len(args) == 4 {
		for _, saved := range names {
			old := all[saved]
			if old.Value("host") == host && old.Value("kind") == kind && old.Value("remote") == "1" {
				name = saved
				break
			}
		}
	}
	if len(args) == 6 {
		name = args[5]
		if name == "" || config.Slug(name, "") != name {
			return errors.New("give a name in lowercase letters, digits and _")
		}
	}
	if old := all[name]; old != nil && (old.Value("kind") != kind || old.Value("host") != host || old.Value("remote") != "1") {
		return errors.New("that name belongs to another device; use --name with a new name")
	}
	probe, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if !directProbe(probe, host, device.About(kind).Ports) {
		return fmt.Errorf("%s didn't answer; check the remote route, TV power and access policy", host)
	}
	fmt.Fprintln(b.stderr, "Contacting only the named TV. Someone there may need to approve pairing.")
	previous := os.Getenv(route.Selected)
	local := os.Getenv(route.Local)
	os.Unsetenv(route.Local)
	defer os.Setenv(route.Local, local)
	os.Setenv(route.Selected, host)
	// Driver pairing may call discovery helpers after the directed probe.
	// Keep that scoped to the handshake, just like the route marker.
	guard := os.Getenv("BEAM_NO_DISCOVERY")
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	defer os.Setenv("BEAM_NO_DISCOVERY", guard)
	defer os.Setenv(route.Selected, previous)
	return b.orPutBack(ctx, name, host, all[name] == nil, func() error { return device.TVSetup().AddRemoteTV(name, kind, host) }, func() error {
		b.current(name)
		d := discover.Device{Kind: kind, Name: name, IP: host}
		if device.About(kind).Remote {
			return b.pairNew(ctx, d, name)
		}
		return b.asksTV(ctx, name, io.Discard)
	})
}

func validEndpoint(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsUnspecified() && !ip.IsMulticast() && !ip.Equal(net.IPv4bcast)
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".local") {
		return false
	}
	// Single-label MagicDNS names work too. Never reinterpret flags, URLs or ports.
	if len(host) > 253 {
		return false
	}
	for _, word := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if word == "" || len(word) > 63 || strings.HasPrefix(word, "-") || strings.HasSuffix(word, "-") {
			return false
		}
		for _, r := range word {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func directProbe(ctx context.Context, host string, ports []int) bool {
	// This is a single directed connection, like pairing an already saved TV.
	// The owner's discovery guard remains in force throughout.
	if discover.Off() && !discover.Allowed(host) {
		return false
	}
	for _, port := range ports {
		c, err := (netdial.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}
