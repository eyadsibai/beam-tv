package discover

import (
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"syscall"
)

// Linux's struct ndmsg, attributes and neighbour states (linux/neighbour.h).
const (
	neighbourHeaderSize  = 12
	neighbourDestination = 1                                       // NDA_DST
	neighbourLinkAddress = 2                                       // NDA_LLADDR
	neighbourValid       = 0x02 | 0x04 | 0x08 | 0x10 | 0x40 | 0x80 // REACHABLE, STALE, DELAY, PROBE, NOARP, PERMANENT
	neighbourDead        = 0x01 | 0x20                             // INCOMPLETE or FAILED
)

// RTM_GETNEIGH dumps an address family's kernel cache over local netlink only.
// There is no active ARP or NDP request.
var readNeighbourMessages = func(family int) ([]syscall.NetlinkMessage, error) {
	data, err := syscall.NetlinkRIB(syscall.RTM_GETNEIGH, family)
	if err != nil {
		return nil, err
	}
	return syscall.ParseNetlinkMessage(data)
}

var neighbourInterfaceByName = net.InterfaceByName

func nativeMAC(host string) (string, bool) {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", false // keep the command fallback for names
	}
	var index int32
	if zone := addr.Zone(); zone != "" {
		// Like the network stack, prefer an interface's name even when it
		// looks numeric, then fall back to an explicit interface index.
		if iface, err := neighbourInterfaceByName(zone); err == nil {
			index = int32(iface.Index)
		} else if n, err := strconv.ParseUint(zone, 10, 31); err == nil && n != 0 {
			index = int32(n)
		} else {
			return "", false
		}
		addr = addr.WithZone("")
	}
	addr = addr.Unmap()
	messages, err := readNeighbourMessages(neighbourFamily(addr))
	if err != nil {
		return "", false
	}
	return macFromNeighbourMessages(addr, index, messages)
}

func neighbourFamily(addr netip.Addr) int {
	if addr.Is4() {
		return syscall.AF_INET
	}
	return syscall.AF_INET6
}

// A known but unusable entry is reported separately from an absent entry.
// Keep searching other interfaces for a valid entry at the requested address.
func macFromNeighbourMessages(addr netip.Addr, ifIndex int32, messages []syscall.NetlinkMessage) (string, bool) {
	found := false
	for _, msg := range messages {
		data := msg.Data
		if msg.Header.Type != syscall.RTM_NEWNEIGH || len(data) < neighbourHeaderSize ||
			int(data[0]) != neighbourFamily(addr) {
			continue
		}
		index := int32(binary.NativeEndian.Uint32(data[4:8]))
		if index <= 0 || ifIndex != 0 && index != ifIndex {
			continue
		}
		destination, mac, ok := neighbourAttributes(data[neighbourHeaderSize:])
		if !ok || destination != addr {
			continue
		}
		found = true
		state := binary.NativeEndian.Uint16(data[8:10])
		if state&neighbourValid != 0 && state&neighbourDead == 0 && len(mac) == 6 {
			return net.HardwareAddr(mac).String(), true
		}
	}
	return "", found
}

func neighbourAttributes(data []byte) (netip.Addr, []byte, bool) {
	var addr netip.Addr
	var mac []byte
	for len(data) != 0 {
		if len(data) < syscall.SizeofRtAttr {
			return netip.Addr{}, nil, false
		}
		n := int(binary.NativeEndian.Uint16(data[:2]))
		padded := (n + 3) &^ 3
		if n < syscall.SizeofRtAttr || padded > len(data) {
			return netip.Addr{}, nil, false
		}
		value := data[syscall.SizeofRtAttr:n]
		switch binary.NativeEndian.Uint16(data[2:4]) {
		case neighbourDestination:
			var ok bool
			addr, ok = netip.AddrFromSlice(value)
			if !ok {
				return netip.Addr{}, nil, false
			}
		case neighbourLinkAddress:
			mac = value
		}
		data = data[padded:]
	}
	return addr, mac, true
}
