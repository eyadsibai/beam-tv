//go:build !linux

package mpris

import (
	"fmt"
	"io"
)

// Options are what beam mpris is run with.
type Options struct {
	Stdout, Stderr io.Writer
	Beam, Cast     string
	Kind           string
	Speaker        bool
}

// Run says the media keys need Linux: MPRIS is a D-Bus interface. (The cli says so before it
// gets here; this is for anything else that runs it.)
func Run(args []string, o Options) int {
	fmt.Fprintln(o.Stderr, "beam: beam mpris needs Linux (MPRIS is a D-Bus interface)")
	return 1
}
