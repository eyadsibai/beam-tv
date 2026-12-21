//go:build linux || darwin

package simkit

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

const ssdpGroup, ssdpPort = "239.255.255.250", 1900

// SSDPAnswer is one thing a UPnP device says it is.
type SSDPAnswer struct{ ST, Location, USN string }

// SSDP answers M-SEARCH as a UPnP device does. A search for one of its answers, or for
// ssdp:all, gets those that match; upnp:rootdevice gets the first.
type SSDP struct {
	// BareUSN, set before Serve, has each answer's USN as given, as Roku's is
	// ("uuid:roku:ecp:<serial>"); a UPnP device's is "<USN>::<ST>".
	BareUSN bool
	// AllowAnswer, when set before Serve, filters individual advertised services.
	AllowAnswer func(SSDPAnswer) bool

	off     atomic.Bool
	conns   []net.PacketConn
	server  string
	answers []SSDPAnswer
	wg      sync.WaitGroup
}

// ListenSSDP takes UDP 1900 on host, and the multicast group on the interface with the address
// join if it isn't "". The port is shared, as every UPnP program shares it: a media server on
// this machine may have 1900 on every address. So it doesn't keep two simulators off one
// address; their TCP ports do.
func ListenSSDP(host, join string) (*SSDP, error) { return ListenSSDPOn(host, ssdpPort, join) }

// ListenSSDPOn is ListenSSDP on another port (0: a free one, which Port then says), for a
// simulator that runs beside others on 127.0.0.1. The multicast group is heard on it too.
func ListenSSDPOn(host string, port int, join string) (*SSDP, error) {
	s := &SSDP{}
	uni, err := listenUDP(host, port)
	if err != nil {
		return nil, err
	}
	s.conns = append(s.conns, uni)
	if join != "" {
		// On any other interface it would answer everyone on this machine's network
		err := CheckHost(join, true)
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("joining the multicast group: %w", err)
		}
		multi, err := listenGroup([4]byte(net.ParseIP(join).To4()), s.Port())
		if err != nil {
			s.Close()
			return nil, err
		}
		s.conns = append(s.conns, multi)
	}
	return s, nil
}

// listenUDP takes a UDP port, which others may have too. A free one (0) is its own: with
// SO_REUSEADDR the kernel can give two listeners the same one.
func listenUDP(host string, port int) (net.PacketConn, error) {
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) (err error) {
		if port == 0 {
			return nil
		}
		if cerr := c.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		}); cerr != nil {
			return cerr
		}
		return err
	}}
	return lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort(host, strconv.Itoa(port)))
}

// listenGroup joins SSDP's multicast group on the interface with this address. The socket is
// the group's alone: package net would bind one to every address, and take searches sent to
// another simulator on this machine.
func listenGroup(on [4]byte, port int) (net.PacketConn, error) {
	group := [4]byte(net.ParseIP(ssdpGroup).To4())
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "ssdp")
	defer f.Close() // FilePacketConn has a copy
	if err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err == nil {
		if err = syscall.Bind(fd, &syscall.SockaddrInet4{Port: port, Addr: group}); err == nil {
			err = syscall.SetsockoptIPMreq(fd, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP,
				&syscall.IPMreq{Multiaddr: group, Interface: on})
		}
	}
	if err != nil {
		return nil, fmt.Errorf("joining %s: %w", ssdpGroup, err)
	}
	return net.FilePacketConn(f)
}

// Port is the UDP port it hears searches on.
func (s *SSDP) Port() int { return s.conns[0].LocalAddr().(*net.UDPAddr).Port }

// Serve answers searches from now on. server is its SERVER header.
func (s *SSDP) Serve(server string, answers ...SSDPAnswer) {
	s.server, s.answers = server, answers
	for _, c := range s.conns {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			receive(c, s.search)
		}()
	}
}

// Enable has it answer, or keep quiet (a TV that's off).
func (s *SSDP) Enable(on bool) { s.off.Store(!on) }

// Enabled is whether it answers.
func (s *SSDP) Enabled() bool { return !s.off.Load() }

// Close frees the port.
func (s *SSDP) Close() {
	for _, c := range s.conns {
		c.Close()
	}
	s.wg.Wait()
}

func receive(c net.PacketConn, got func(data []byte, from net.Addr)) {
	buf := make([]byte, 65536)
	for {
		n, from, err := c.ReadFrom(buf)
		if n > 0 {
			got(buf[:n], from)
		}
		if err != nil {
			return
		}
	}
}

var searchTarget = regexp.MustCompile(`(?im)^st:\s*(\S+)`)

func (s *SSDP) search(data []byte, from net.Addr) {
	text := py.DecodeIgnore(data)
	if s.off.Load() || !strings.HasPrefix(text, "M-SEARCH") {
		return
	}
	st := ""
	if m := searchTarget.FindStringSubmatch(text); m != nil {
		st = m[1]
	}
	for _, a := range s.answers {
		if st == a.ST || st == "ssdp:all" || st == "upnp:rootdevice" && a.ST == s.answers[0].ST {
			if s.AllowAnswer != nil && !s.AllowAnswer(a) {
				continue
			}
			usn := a.USN + "::" + a.ST
			if s.BareUSN {
				usn = a.USN
			}
			// From the device's own address, multicast search or not: Beam checks it
			s.conns[0].WriteTo(fmt.Appendf(nil, "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n"+
				"LOCATION: %s\r\nSERVER: %s\r\nST: %s\r\nUSN: %s\r\n\r\n", a.Location, s.server, a.ST, usn), from)
		}
	}
}

// WakeOnLAN hears magic packets.
type WakeOnLAN struct {
	conns []net.PacketConn
	wg    sync.WaitGroup
}

// ListenWakeOnLAN calls wake when a magic packet for mac comes to UDP 9 or 7. A port it can't
// have (they need root outside tv-emulator's network) is passed over.
//
// It listens on every address, not the TV's alone: these packets are broadcasts, and a socket
// on one address hears none (Linux gives a broadcast to sockets on that broadcast address, or
// on every address). It answers nothing, and minds only its own MAC.
func ListenWakeOnLAN(mac string, wake func()) (*WakeOnLAN, error) {
	packet, err := magicPacket(mac)
	if err != nil {
		return nil, err
	}
	w := &WakeOnLAN{}
	for _, port := range []int{9, 7} {
		c, err := listenUDP("0.0.0.0", port) // (Go sets SO_BROADCAST itself)
		if err != nil {
			continue
		}
		w.conns = append(w.conns, c)
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			receive(c, func(data []byte, _ net.Addr) {
				if bytes.Contains(data, packet) {
					wake()
				}
			})
		}()
	}
	return w, nil
}

// Close frees the ports.
func (w *WakeOnLAN) Close() {
	for _, c := range w.conns {
		c.Close()
	}
	w.wg.Wait()
}

func magicPacket(mac string) ([]byte, error) {
	b, err := hex.DecodeString(strings.ReplaceAll(mac, ":", ""))
	if err != nil || len(b) != 6 {
		return nil, fmt.Errorf("%q isn't a MAC address", mac)
	}
	return append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(b, 16)...), nil
}
