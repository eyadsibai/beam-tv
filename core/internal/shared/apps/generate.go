//go:build ignore

// Run explicitly for development: go run ./internal/shared/apps/generate.go.
// It is excluded from ordinary builds and installs.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/eyadsibai/beam-tv/core/internal/shared/apps/ucdgen"
)

func main() {
	if err := ucdgen.Run(os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "ucdgen:", err)
		os.Exit(1)
	}
}
