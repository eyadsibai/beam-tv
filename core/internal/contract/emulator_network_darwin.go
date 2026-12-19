package contract

import "errors"

// CheckEmulatorNetwork is only supported in the Linux emulator launcher.
func CheckEmulatorNetwork() error {
	return errors.New("scripts/tv-emulator requires Linux network namespaces")
}
