//go:build linux || darwin

// musiccast-sim runs a simulated Yamaha MusicCast speaker (core/internal/sim/musiccast) for
// Beam's tests. Test-only: it isn't packaged. Its options and the line it prints once it
// listens are tests/sim/musiccast_sim.py's, which it stands in for.
//
//	musiccast-sim [--host 127.0.0.1] [--port 0]
//
// A port of 0, the default, is a free one, which the first line says:
//
//	MusicCast simulator on 127.0.0.1:40125
//
// It serves until SIGINT or SIGTERM, on a loopback address only.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/sim/musiccast"
)

func main() {
	var opts musiccast.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.IntVar(&opts.Port, "port", 0, "the port (a real one's is 80; 0 picks one)")
	flag.Parse()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := musiccast.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "musiccast-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("MusicCast simulator on %s:%d\n", sim.Host(), sim.Port())
	<-stop
	sim.Close()
}
