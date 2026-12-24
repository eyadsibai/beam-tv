//go:build linux || darwin

package main

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/cli"
	"github.com/eyadsibai/rimokon/core/internal/demo"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// demoEntry is intentionally outside the normal command dispatcher and logger.
// An unauthenticated child or a demo help request must never touch live config.
func demoEntry(argv []string) (int, bool) {
	if len(argv) == 0 || !naming.IsCommand(toolName(argv[0])) {
		return 0, false
	}
	args := argv[1:]
	if len(args) == 0 {
		return 0, false
	}
	switch {
	case args[0] == demo.ChildArgument:
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "invalid demo child entry")
			return 2, true
		}
		return demo.RunChild(dispatchDemo), true
	case args[0] == "demo":
		return demo.Main(args[1:]), true
	case slices.Equal(args, []string{"help", "demo"}):
		return demo.Main([]string{"--help"}), true
	}
	return 0, false
}

// dispatchDemo runs the same command implementations in the authenticated child
// process. Cast is dispatched in-process: the normal rimokon cast wrapper starts a
// compatibility executable, which would lose the authenticated policy.
func dispatchDemo(ctx context.Context, tool string, args []string, input string) int {
	if input != "" {
		file, err := os.CreateTemp("", "demo-stdin-*")
		if err != nil {
			return 1
		}
		defer os.Remove(file.Name())
		defer file.Close()
		if _, err := file.WriteString(input + "\n"); err != nil {
			return 1
		}
		if _, err := file.Seek(0, 0); err != nil {
			return 1
		}
		os.Stdin = file
	}
	if tool == "rimokon" && len(args) != 0 && args[0] == "cast" {
		tool, args = "cast", args[1:]
	}
	switch tool {
	case "rimokon":
		return cli.MainContext(ctx, args)
	case "cast":
		return caster.MainContext(ctx, args, caster.Libraries{}, caster.NewPlayer(caster.Libraries{}))
	}
	return 2
}
