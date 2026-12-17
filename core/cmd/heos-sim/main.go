//go:build linux || darwin

// heos-sim runs a simulated HEOS speaker (core/internal/sim/heos) for Beam's tests. Test-only:
// it isn't packaged. Its options and the line it prints once it listens are
// tests/sim/heos_sim.py's, which it stands in for.
//
//	heos-sim [--host 127.0.0.1] [--port 0] [--sim-port 0]
//
// A port of 0, the default, is a free one, which the first line says:
//
//	HEOS simulator on 127.0.0.1: CLI 40123, /_sim/ 40124
//
// It serves until SIGINT or SIGTERM, on a loopback address only.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/sim/heos"
)

func main() {
	var opts heos.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.IntVar(&opts.Port, "port", 0, "the CLI's port (a real one's is 1255; 0 picks one)")
	flag.IntVar(&opts.ControlPort, "sim-port", 0, "the /_sim/ endpoints' port (0 picks one)")
	flag.Parse()
	for _, p := range []*int{&opts.Port, &opts.ControlPort} {
		if *p == 0 {
			*p = heos.FreePort
		} else if *p < 0 {
			fmt.Fprintf(os.Stderr, "heos-sim: %d isn't a port\n", *p)
			os.Exit(2)
		}
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := heos.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "heos-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("HEOS simulator on %s: CLI %d, /_sim/ %d\n", sim.Host(), sim.Port(), sim.ControlPort())
	<-stop
	sim.Close()
}
