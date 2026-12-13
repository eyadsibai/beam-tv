// atv-sim runs a simulated Android TV (core/internal/sim/atvremote) for Beam's tests: the
// TV's side of Google's TV remote protocol, pairing and the remote, on random ports of the
// address it's given (a loopback one or one of the discovery lab's: anything else is refused),
// and /_sim/state and /_sim/set on a third. Test-only: it isn't packaged.
//
//	atv-sim [--host 127.0.0.1] [--name NAME] [--mac MAC] [--cert nexus|shield] [--stdin]
//
// Once it listens it prints one JSON line, {"host", "api_port", "pair_port",
// "control_port", "name", "mac"}, then serves until SIGINT or SIGTERM, or with --stdin
// until its stdin closes.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

func main() {
	opts := atvremote.Options{}
	flag.StringVar(&opts.Host, "host", "127.0.0.1", "the loopback address to listen on (127.x or ::1, or one of the discovery lab's, 192.0.2.x)")
	flag.IntVar(&opts.APIPort, "api-port", 0, "the remote's port (0: a random one)")
	flag.IntVar(&opts.PairPort, "pair-port", 0, "the pairing port (0: a random one)")
	flag.IntVar(&opts.CtlPort, "control-port", 0, "the /_sim/ port (0: a random one)")
	flag.StringVar(&opts.Name, "name", atvremote.DefaultName, "the TV's name, in its certificate")
	flag.StringVar(&opts.MAC, "mac", atvremote.DefaultMAC, "the TV's MAC address, in its certificate")
	flag.StringVar(&opts.CertStyle, "cert", "nexus", "where the certificate says the name: nexus (dnQualifier) or shield (CN)")
	stdin := flag.Bool("stdin", false, "stop when stdin closes")
	flag.Parse()
	sim, err := atvremote.Start(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "atv-sim:", err)
		os.Exit(1)
	}
	line, _ := json.Marshal(map[string]any{"host": sim.Host(), "api_port": sim.APIPort(), "pair_port": sim.PairPort(),
		"control_port": sim.ControlPort(), "name": sim.Name(), "mac": sim.MAC()}) // what the certificate says: --name= is the default
	fmt.Println(string(line))
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	if *stdin {
		go func() {
			io.Copy(io.Discard, os.Stdin)
			stop <- syscall.SIGTERM
		}()
	}
	<-stop
	sim.Close()
}
