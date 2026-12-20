//go:build linux || darwin

package contract

// E2ENetwork reports that this run owns a verified loopback-only namespace.
// The end-to-end simulator journeys require it before opening a wake packet
// listener or running the real media tools on their generated local clips.
func E2ENetwork() bool {
	return run.ownNetwork && resolverNetwork() == nil
}
