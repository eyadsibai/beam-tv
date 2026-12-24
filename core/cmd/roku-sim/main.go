//go:build linux || darwin

// roku-sim runs a simulated Roku (core/internal/sim/roku) for Beam's tests. Test-only: it isn't
// packaged. Its options and the line it prints once it listens preserve those of the
// retired Python simulator (roku_sim.py).
//
//	roku-sim [--host 127.0.0.1] [--port 8060] [--ssdp-port 1900] [--join ADDR]
//	         [--kind tv|stick] [--control enabled|limited|disabled]
//
// A port of 0 is a free one, which the first line says. It serves until SIGINT or SIGTERM. An
// address past this machine needs --join.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

func main() {
	var opts roku.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.IntVar(&opts.Port, "port", roku.DefaultPort, "the ECP port (0 picks a free one)")
	flag.IntVar(&opts.SSDPPort, "ssdp-port", roku.DefaultSSDPPort, "the SSDP port (0 picks a free one)")
	flag.StringVar(&opts.Join, "join", "", "the interface address to hear SSDP multicast on")
	flag.StringVar(&opts.Kind, "kind", "tv", "a Roku TV (tv) or a streaming stick (stick)")
	flag.StringVar(&opts.Control, "control", "enabled", `the "Control by mobile apps" setting: enabled, limited or disabled`)
	flag.Parse()
	for _, p := range []*int{&opts.Port, &opts.SSDPPort} {
		if *p == 0 {
			*p = roku.FreePort
		} else if *p < 0 {
			fmt.Fprintf(os.Stderr, "roku-sim: %d isn't a port\n", *p)
			os.Exit(2)
		}
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := roku.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "roku-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("Roku simulator (%s) on %s: ECP %d, SSDP %d; state on :%d/_sim/state\n",
		opts.Kind, sim.Host(), sim.Port(), sim.SSDPPort(), sim.Port())
	<-stop
	sim.Close()
}
