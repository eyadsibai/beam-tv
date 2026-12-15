//go:build linux || darwin

// lg-sim runs a simulated LG webOS TV (core/internal/sim/lg) for Beam's tests.
// Test-only: it isn't packaged. Its options and the line it prints once it listens are
// tests/sim/lgtv_sim.py's, which it stands in for.
//
//	lg-sim [--host 127.0.0.1] [--join ADDR] [--mac MAC] [--wol] [--pairing accept|deny]
//	       [--name NAME] [--model MODEL] [--dlna] [--moonlight]
//
// --moonlight is tests/sim/lgtv_moonlight_sim.py: the same TV with Moonlight sideloaded on it.
// It serves until SIGINT or SIGTERM. An address past this machine needs --join or --wol.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func main() {
	var opts lg.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.StringVar(&opts.Join, "join", "", "the interface address to hear SSDP multicast on")
	flag.StringVar(&opts.MAC, "mac", lg.DefaultMAC, "the MAC Wake-on-LAN wakes")
	flag.BoolVar(&opts.WOL, "wol", false, "listen for Wake-on-LAN on UDP 9 and 7 on every address (tv-emulator's network only)")
	flag.StringVar(&opts.Pairing, "pairing", "accept", "what the person at the TV does with the pairing prompt: accept or deny")
	flag.StringVar(&opts.Name, "name", lg.DefaultName, "the TV's name")
	flag.StringVar(&opts.Model, "model", lg.DefaultModel, "the TV's model")
	flag.BoolVar(&opts.DLNA, "dlna", false, "also be the TV's DLNA MediaRenderer, which beam cast sends videos to")
	flag.BoolVar(&opts.Moonlight, "moonlight", false, "Moonlight is sideloaded on the TV (com.limelight.webos), as the wireless screen needs it")
	flag.Parse()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := lg.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "lg-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("LG webOS simulator on %s: SSAP 3000/3001, pointer socket, DIAL 36866, SSDP; state on :1817/_sim/state\n", sim.Host())
	<-stop
	sim.Close()
}
