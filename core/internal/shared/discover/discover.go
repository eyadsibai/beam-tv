// Package discover finds TVs on the local network: by an mDNS name, by knocking on a
// port, and by the MAC address the neighbour (ARP) table holds for an address.
package discover

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// output runs a command for its output, as subprocess.run(capture_output=True, timeout):
// false when it can't start or takes too long (a non-zero exit still gives its output).
func output(timeout time.Duration, name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Args[0] = name
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", false
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return "", false
	}
	return string(out), true
}

// Off is BEAM_NO_DISCOVERY: Beam looks for no device it wasn't given the address of, and
// broadcasts nothing past loopback (no mDNS, and Wake-on-LAN only to loopback). Any value
// but empty or "0" turns it on. Every test run sets it; in a Go test binary it's on unless
// a test sets BEAM_NO_DISCOVERY=0 itself (unset or empty keep it on), so no go test can
// reach the network by mistake.
func Off() bool {
	if demomode.Active() != nil {
		return true
	}
	v := os.Getenv("BEAM_NO_DISCOVERY")
	if testing.Testing() {
		return v != "0"
	}
	return v != "" && v != "0"
}

// Allowed says whether a packet may go to addr: always, unless Off, and then only to a
// loopback address, which never leaves this machine.
func Allowed(addr string) bool {
	if demomode.Active() != nil {
		return false
	}
	if !Off() {
		return true
	}
	ip := net.ParseIP(addr)
	return ip != nil && ip.IsLoopback()
}

// MDNS is name's IPv4 address (LGwebOSTV.local, say), or "": avahi-resolve where it's
// installed, else the system resolver (Bonjour answers .local names on macOS). "" without
// asking when Off.
func MDNS(name string) string {
	if Off() {
		return ""
	}
	if _, err := exec.LookPath("avahi-resolve"); err == nil {
		out, ok := output(5*time.Second, "avahi-resolve", "-4", "-n", name)
		if !ok {
			return ""
		}
		if f := py.Fields(out); len(f) > 1 {
			return f[1]
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a, err := netdial.ResolveUDP4(ctx, net.JoinHostPort(name, "0"))
	if err != nil {
		return ""
	}
	return a.IP.String()
}

// Knock connects to host's port and lets go: whether it answered within wait.
func Knock(host, port string, wait time.Duration) bool {
	c, err := netdial.Dialer{Timeout: wait}.DialContext(context.Background(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

var (
	ipNeigh  = regexp.MustCompile(`lladdr ([0-9a-f]{2}(?::[0-9a-f]{2}){5})(?:\s|$)`)
	arpN     = regexp.MustCompile(` at ([0-9a-f]{1,2}(?::[0-9a-f]{1,2}){5})(?:\s|$)`)
	notDigit = regexp.MustCompile(`[^0-9a-f]`)
)

// MAC is the MAC address of a host just talked to, from the neighbour table.
// Linux reads the cache directly, with ip and arp as a fallback. On macOS and
// BSD, arp may drop leading zeros. "" if unknown.
func MAC(host string) string {
	if demomode.Active() != nil {
		return ""
	}
	return neighbour(host, time.Time{})
}

// MACWithin limits the combined time spent on external neighbour tools.
// Only inspect the cached entry for this already connected peer.
func MACWithin(host string, budget time.Duration) string {
	if demomode.Active() != nil {
		return ""
	}
	return neighbour(host, time.Now().Add(budget))
}

func neighbour(host string, deadline time.Time) string {
	if route.Marked(host) {
		return ""
	}
	if mac, found := nativeMAC(host); found {
		return mac
	}
	for _, c := range []struct {
		cmd []string
		pat *regexp.Regexp
	}{{[]string{"ip", "neigh", "show", host}, ipNeigh}, {[]string{"arp", "-n", host}, arpN}} {
		timeout := 5 * time.Second
		if !deadline.IsZero() {
			timeout = time.Until(deadline)
			if timeout <= 0 {
				return ""
			}
		}
		out, ok := output(timeout, c.cmd[0], c.cmd[1:]...)
		if !ok {
			continue
		}
		for line := range strings.Lines(py.Lower(out)) {
			if c.cmd[0] == "ip" {
				fields := strings.Fields(line)
				if len(fields) > 0 {
					switch fields[len(fields)-1] {
					case "none", "incomplete", "failed":
						continue
					}
				}
			}
			if m := c.pat.FindStringSubmatch(line); m != nil {
				parts := strings.Split(m[1], ":")
				for i, p := range parts {
					if len(p) < 2 {
						parts[i] = "0" + p
					}
				}
				return strings.Join(parts, ":")
			}
		}
	}
	return ""
}

// SameMAC says whether two MAC addresses are the same, however each is written; never
// for an unknown ("") one.
func SameMAC(a, b string) bool {
	a, b = notDigit.ReplaceAllString(py.Lower(a), ""), notDigit.ReplaceAllString(py.Lower(b), "")
	return a != "" && a == b
}
