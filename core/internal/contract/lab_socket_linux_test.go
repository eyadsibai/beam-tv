package contract

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The checker must detect an actual answering Unix socket. A network namespace
// cannot isolate filesystem sockets, so a live host resolver must keep discovery off.
func TestTheLabsCheck_AnsweringUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp(run.root, "socket-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	links, routes := readLab(t, labLinks, labRoutes)
	const resolver = "/run/avahi-daemon/socket"
	// Probe only the test-owned socket, never an actual host resolver.
	check := func() error {
		return whyNotSealed(links, routes, func(path string) bool {
			return path == resolver && answers(socket)
		})
	}
	if err := check(); err != nil {
		t.Fatalf("absent socket: %v", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.SetUnlinkOnClose(false)
	if err := check(); err == nil || !strings.Contains(err.Error(), resolver+" answers") {
		t.Fatalf("answering socket: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(socket); err != nil {
		t.Fatalf("stale socket path: %v", err)
	}
	if err := check(); err != nil {
		t.Fatalf("closed socket: %v", err)
	}
}
