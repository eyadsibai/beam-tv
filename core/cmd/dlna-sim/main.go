//go:build linux || darwin

// dlna-sim runs a generic DLNA MediaRenderer for Beam's tests. Its options and
// readiness line match tests/sim/dlna_sim.py, which it replaces. Test-only.
//
//	dlna-sim [--host 127.0.0.1] [--name "DLNA TV"]
//
// It listens on SSDP port 1900 and a free HTTP port, until SIGINT or SIGTERM.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/sim/dlna"
)

func main() {
	var opts dlna.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.StringVar(&opts.Name, "name", "DLNA TV", "the renderer's friendly name")
	flag.Parse()
	opts.NameSet = true
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := dlna.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dlna-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("DLNA renderer simulator on %s: HTTP %d, SSDP 1900; state on :%d/_sim/state\n", sim.Host(), sim.Port(), sim.ControlPort())
	<-stop
	sim.Close()
}
