package contract

import (
	"errors"
	"os"
)

// CheckAndroidEmulatorNetwork checks the network already shared with the SDK
// emulator. A caller must start that emulator in its own loopback-only network
// namespace. Unlike Main, this check does not create a new namespace, which
// would hide the emulator from its fixture.
func CheckAndroidEmulatorNetwork() error {
	// Inspect real system network state, never a stand-in on a test's PATH.
	var ip string
	for _, path := range []string{"/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip", "/bin/ip"} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			ip = path
			break
		}
	}
	if ip == "" {
		return errors.New("iproute2 is required for the Android emulator network guard")
	}
	links, routes, err := labRead(ip)
	if err != nil {
		return err
	}
	if len(links) != 1 || links[0].Type != "loopback" {
		return errors.New("the Android emulator test needs a network with only loopback")
	}
	return whyNotSealed(links, routes, answers)
}
