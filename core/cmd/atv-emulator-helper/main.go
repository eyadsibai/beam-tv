//go:build ignore

// The development launcher explicitly builds this file. The ordinary Go
// package discovery used to ship Beam does not install this command.
package main

import (
	"os"

	"github.com/eyadsibai/beam-tv/core/internal/atvemulatorhelper"
)

func main() {
	os.Exit(atvemulatorhelper.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
