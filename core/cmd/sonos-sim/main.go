//go:build linux || darwin

// sonos-sim runs a simulated Sonos speaker (core/internal/sim/sonos) for Beam's tests.
// Test-only: it isn't packaged. Its options and the line it prints once it listens are
// tests/sim/sonos_sim.py's, which it stands in for.
//
//	sonos-sim [--host 127.0.0.1] [--port 1400] [--name Den] [--volume 25]
//
// A port of 0 is a free one, which the first line says. It serves until SIGINT or SIGTERM. It
// serves on a loopback address only.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

func main() {
	var opts sonos.Options
	var volume int
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.IntVar(&opts.Port, "port", sonos.DefaultPort, "the UPnP port (0 picks a free one)")
	flag.StringVar(&opts.Name, "name", "Den", "the room name")
	flag.IntVar(&volume, "volume", 25, "the volume it starts at, 0-100")
	flag.Parse()
	opts.Volume = &volume
	if opts.Port == 0 {
		opts.Port = sonos.FreePort
	} else if opts.Port < 0 {
		fmt.Fprintf(os.Stderr, "sonos-sim: %d isn't a port\n", opts.Port)
		os.Exit(2)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := sonos.Start(opts)
	if err == nil && opts.Name == "" { // (Start's "" is Den)
		err = sim.Set(map[string]any{"name": ""})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sonos-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("Sonos simulator on %s:%d (%s); state on :%d/_sim/state\n", sim.Host(), sim.Port(), opts.Name, sim.Port())
	<-stop
	sim.Close()
}
