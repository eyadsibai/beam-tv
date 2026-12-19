//go:build linux || darwin

// cast-sim runs the Google Cast simulator used by Beam's tests. It has the
// command line and readiness line of tests/sim/cast_sim.py.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/sim/cast"
)

func main() {
	var opts cast.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the loopback address to serve on")
	flag.Parse()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	s, err := cast.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cast-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("Cast simulator on %s (Cast %d, eureka %d and %d, /_sim/ on %d)\n", s.Host(), cast.CastPort, cast.HTTPSPort, cast.HTTPPort, cast.HTTPPort)
	<-stop
	s.Close()
}
