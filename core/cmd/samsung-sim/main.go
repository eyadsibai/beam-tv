//go:build linux || darwin

// samsung-sim runs a simulated Samsung Tizen TV (core/internal/sim/samsung) for Beam's tests.
// Test-only: it isn't packaged. Its options and the line it prints once it listens
// preserve those of the retired Python simulator (samsungtv_sim.py).
//
//	samsung-sim [--host 127.0.0.1] [--join ADDR] [--mac MAC] [--wol] [--pairing accept|deny|timeout]
//	            [--no-token] [--name NAME] [--model MODEL]
//
// It serves until SIGINT or SIGTERM. An address past this machine needs --join or --wol.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

func main() {
	var opts samsung.Options
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the address to serve on")
	flag.StringVar(&opts.Join, "join", "", "the interface address to hear SSDP multicast on")
	flag.StringVar(&opts.MAC, "mac", samsung.DefaultMAC, "the MAC Wake-on-LAN wakes (the device info's wifiMac)")
	flag.BoolVar(&opts.WOL, "wol", false, "listen for Wake-on-LAN on UDP 9 and 7 on every address (tv-emulator's network only)")
	flag.StringVar(&opts.Pairing, "pairing", "accept", "what the person at the TV does with the 'Allow?' prompt: accept, deny or timeout (nothing)")
	flag.BoolVar(&opts.NoToken, "no-token", false, "an older TV: it lets a client in once the prompt is accepted, but issues no token")
	flag.StringVar(&opts.Name, "name", samsung.DefaultName, "the TV's name")
	flag.StringVar(&opts.Model, "model", samsung.DefaultModel, "the TV's model")
	flag.Parse()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	sim, err := samsung.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "samsung-sim:", err)
		os.Exit(1)
	}
	fmt.Printf("Samsung Tizen simulator on %s: remote API 8001/8002, DLNA 9197, SSDP; state on :9197/_sim/state\n", sim.Host())
	<-stop
	sim.Close()
}
