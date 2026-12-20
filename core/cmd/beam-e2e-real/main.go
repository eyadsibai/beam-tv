//go:build beam_e2e_real && (linux || darwin)

// beam-e2e-real is the test-only native directed LG acceptance runner.
// Build explicitly with -tags beam_e2e_real. The ordinary package build excludes it.
package main

import (
	"os"

	"github.com/eyadsibai/beam-tv/core/internal/e2e/real"
)

func main() {
	os.Exit(real.Main(os.Args, os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}
