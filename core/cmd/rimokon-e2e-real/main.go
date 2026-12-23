//go:build rimokon_e2e_real && (linux || darwin)

// rimokon-e2e-real is the test-only native directed LG acceptance runner.
// Build explicitly with -tags rimokon_e2e_real. The ordinary package build excludes it.
package main

import (
	"os"

	"github.com/eyadsibai/rimokon/core/internal/e2e/real"
)

func main() {
	os.Exit(real.Main(os.Args, os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}
