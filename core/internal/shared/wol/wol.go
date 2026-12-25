// Package wol wakes a TV with Wake-on-LAN: a magic packet broadcast on the local network.
package wol

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

var notHex = regexp.MustCompile(`[^0-9a-fA-F]`)

// Packet is the magic packet for mac: six 0xff bytes, then the MAC 16 times.
func Packet(mac string) ([]byte, error) {
	raw := notHex.ReplaceAllString(mac, "")
	if len(raw) != 12 {
		return nil, fmt.Errorf("invalid MAC address: %s", py.Repr(mac))
	}
	b, _ := hex.DecodeString(raw)
	p := make([]byte, 0, 102)
	for i := 0; i < 6; i++ {
		p = append(p, 0xff)
	}
	for i := 0; i < 16; i++ {
		p = append(p, b...)
	}
	return p, nil
}

// Targets are where the packet goes for a TV at host: 255.255.255.255, and host's /24
// broadcast address when host is an IPv4 address.
func Targets(host string) []string {
	targets := map[string]bool{"255.255.255.255": true}
	if ip, ok := netdial.Literal(host); ok && ip.Is4() { // a host name has no /24 to derive
		b := ip.As4()
		targets[netip.AddrFrom4([4]byte{b[0], b[1], b[2], 255}).String()] = true
	}
	var sorted []string
	for t := range targets {
		sorted = append(sorted, t)
	}
	sort.Strings(sorted)
	return sorted
}

// ErrSuppressed is Send sending nothing: BEAM_NO_DISCOVERY dropped every target, as all
// were past loopback. Its text is the Python tools' (tvcommon.WOL_SUPPRESSED).
var ErrSuppressed = errors.New("not waking the TV: BEAM_NO_DISCOVERY is set, and the wake packet would leave this machine")

// packetWriter is the socket Send writes to (a fake in the tests).
type packetWriter interface {
	WriteTo(p []byte, addr net.Addr) (int, error)
	Close() error
}

// openSocket opens Send's socket: UDP, allowed to broadcast.
var openSocket = func() (packetWriter, error) {
	lc := net.ListenConfig{Control: func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
		})
		if err != nil {
			return err
		}
		return serr
	}}
	return lc.ListenPacket(context.Background(), "udp4", ":0")
}

// Send broadcasts the magic packet for mac to Targets(host), on ports 9 and 7; with
// BEAM_NO_DISCOVERY set, only to those on loopback (discover.Allowed), and ErrSuppressed
// when that leaves none.
func Send(mac, host string) error {
	if route.Remote(host) {
		return route.ErrWake
	}
	if demomode.Active() != nil {
		return demomode.ErrOutside
	}
	packet, err := Packet(mac)
	if err != nil {
		return err
	}
	if os.Getenv("BEAM_TEST_NO_WOL") == "1" { // the tests' simulators: make it, send nothing
		return nil
	}
	var targets []string
	for _, t := range Targets(host) {
		if discover.Allowed(t) { // BEAM_NO_DISCOVERY: nothing past loopback
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		return ErrSuppressed
	}
	pc, err := openSocket()
	if err != nil {
		return fmt.Errorf("can't send the wake packet: %v", err)
	}
	defer pc.Close()
	for _, t := range targets {
		for _, port := range []int{9, 7} {
			addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(t, fmt.Sprint(port)))
			if err == nil {
				_, err = pc.WriteTo(packet, addr)
			}
			if err != nil {
				msg := err.Error()
				if s, ok := py.OSError(err); ok {
					msg = s
				}
				return fmt.Errorf("can't send the wake packet: %s", msg)
			}
		}
	}
	return nil
}
