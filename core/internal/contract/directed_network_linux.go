package contract

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
)

func directedSyntheticWake() bool {
	return os.Getenv("RIMOKON_E2E_SIM") == "1" && os.Getenv("RIMOKON_E2E_REAL_TEST_SIM") == "1"
}

// checkDirectedE2ENetwork is stricter than the ordinary lab: exactly lo,
// loopback addresses and routes, no gateway, no host resolver. The only
// additional destination is the single local broadcast host route, and
// only after the verified setup child has added it for a directed test.
func checkDirectedE2ENetwork(links []labLink, routes []labRoute, withBroadcast bool, answer func(string) bool) error {
	if len(links) != 1 || links[0].Name != "lo" || links[0].Type != "loopback" {
		return errors.New("directed E2E requires only the loopback interface")
	}
	for _, a := range links[0].Addrs {
		ip, err := netip.ParseAddr(a.Local)
		if err != nil || !ip.IsLoopback() {
			return errors.New("directed E2E has a non-loopback address")
		}
	}
	var local []labRoute
	broadcast := false
	for _, route := range routes {
		if route.Dev != "lo" || route.Gateway != "" {
			return errors.New("directed E2E has a route outside the loopback interface")
		}
		if route.Dst == "255.255.255.255" || route.Dst == "255.255.255.255/32" {
			if !withBroadcast || broadcast || route.Type != "broadcast" {
				return errors.New("directed E2E has an unexpected broadcast route")
			}
			broadcast = true
			continue
		}
		dst, err := netip.ParsePrefix(route.Dst)
		if ip, ipErr := netip.ParseAddr(route.Dst); ipErr == nil {
			dst, err = ip.Prefix(ip.BitLen())
		}
		if err != nil || !dst.Masked().Addr().IsLoopback() {
			return fmt.Errorf("directed E2E has a non-loopback route to %s", route.Dst)
		}
		local = append(local, route)
	}
	if broadcast != withBroadcast {
		return errors.New("directed E2E has no verified local broadcast route")
	}
	return whyNotSealed(links, local, answer)
}

// allowDirectedE2EBroadcast exercises the physical runner's exact global
// WOL broadcast without a network interface through which it could leave.
// Only the already distinct, covered setup namespace can install it, before
// the test's ambient capabilities are dropped. Its parent is never modified.
func allowDirectedE2EBroadcast() error {
	if !directedSyntheticWake() {
		return errors.New("directed E2E broadcast requires the synthetic opt-in")
	}
	// enterNamespace has already verified and closed the inherited
	// parent network descriptor, before any setup or low-port write.
	ip, err := exec.LookPath("ip")
	if err != nil {
		return err
	}
	if err := checkDirectedE2ELayout(false); err != nil {
		return err
	}
	cmd := exec.Command(ip, "route", "add", "broadcast", "255.255.255.255/32", "dev", "lo")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("setting the local directed E2E broadcast route: %w: %s", err, out)
	}
	return checkDirectedE2ELayout(true)
}

func checkDirectedE2ELayout(withBroadcast bool) error {
	ip, err := exec.LookPath("ip")
	if err != nil {
		return err
	}
	links, routes, err := labRead(ip)
	if err != nil {
		return err
	}
	return checkDirectedE2ENetwork(links, routes, withBroadcast, answers)
}
