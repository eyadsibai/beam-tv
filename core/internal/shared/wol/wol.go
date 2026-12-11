// Package wol wakes a TV with Wake-on-LAN: a magic packet broadcast on the local network.
package wol

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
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
	if strings.Count(host, ".") == 3 {
		targets[host[:strings.LastIndexByte(host, '.')]+".255"] = true
	}
	var sorted []string
	for t := range targets {
		sorted = append(sorted, t)
	}
	sort.Strings(sorted)
	return sorted
}

// Send broadcasts the magic packet for mac to Targets(host), on ports 9 and 7; with
// BEAM_NO_DISCOVERY set, only to those on loopback (discover.Allowed).
func Send(mac, host string) error {
	packet, err := Packet(mac)
	if err != nil {
		return err
	}
	if os.Getenv("BEAM_TEST_NO_WOL") == "1" { // the tests' simulators: make it, send nothing
		return nil
	}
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
	pc, err := lc.ListenPacket(context.Background(), "udp4", ":0")
	if err != nil {
		return fmt.Errorf("can't send the wake packet: %v", err)
	}
	defer pc.Close()
	for _, t := range Targets(host) {
		if !discover.Allowed(t) { // BEAM_NO_DISCOVERY: nothing past loopback
			continue
		}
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
