// Beam is one Go program. It also runs the compatibility commands when invoked by
// their linked names.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/cli"
	"github.com/eyadsibai/rimokon/core/internal/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

var tools = map[string]func(args []string) int{
	"dlna": dlna.Main,
	"cast": castMain,
	// By either name; as beam it says on a terminal that it has another now (naming.Start)
	naming.New:    cli.Main,
	naming.Old:    cli.Main,
	"open-window": cli.OpenWindow,
	// The wireless screen remains available under its public name.
	"tv-screen": cli.Screen,
}

// castMain is the caster: cast's commands, and its service (cast daemon, which it starts as
// this program under the name cast).
func castMain(args []string) int {
	return caster.Main(args, caster.Libraries{}, caster.NewPlayer(caster.Libraries{}))
}

func names() string {
	var n []string
	for k := range tools {
		n = append(n, k)
	}
	sort.Strings(n)
	return strings.Join(n, ", ")
}

// toolName is the tool that the program is run as.
func toolName(path string) string { return strings.TrimSuffix(filepath.Base(path), ".exe") }

func run(argv []string) (code int) {
	defer func() {
		if failure := recover(); failure != nil {
			// Panic values can contain arbitrary unquoted user input. The
			// panicking Go function is useful evidence without that value.
			message := "panic: unexpected internal error"
			var pcs [1]uintptr
			if n := runtime.Callers(3, pcs[:]); n > 0 {
				frame, _ := runtime.CallersFrames(pcs[:n]).Next()
				if frame.Function != "" {
					message += " in " + frame.Function
				}
			}
			rimokonlog.LogSafe("beam-core", "ERROR", message, "")
			fmt.Fprintln(os.Stderr, naming.Command()+": unexpected internal error; see rimokon logs")
			code = 1
		}
	}()
	name := toolName(argv[0])
	args := argv[1:]
	if handled, code := checkoutInstaller(name, args); handled {
		return code
	}
	if tool, ok := tools[name]; ok {
		return tool(args)
	}
	fmt.Fprintf(os.Stderr, "%s: no tool called %s (it has: %s)\n", naming.Command(), name, names())
	return 127
}

// self is how a sleep timer runs this program again as beam. Run as beam it
// keeps the path it was started by: under Homebrew that's the link in bin,
// which outlives a brew upgrade. Run by another tool's name (on macOS
// os.Executable is the link it was run by, dlna say), resolve the link.
func self(exe string) []string {
	if !naming.IsCommand(toolName(exe)) {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	if naming.IsCommand(toolName(exe)) {
		return []string{exe}
	}
	return nil
}

func main() {
	os.Args = append(os.Args[:1:1], cli.SceneWords(os.Args[1:])...)
	if code, handled := demoEntry(os.Args); handled {
		os.Exit(code)
	}
	naming.Start(toolName(os.Args[0]), os.Args[1:], os.Stderr) // first: it settles the variables
	if exe, err := os.Executable(); err == nil {
		if me := self(exe); len(me) > 0 {
			sleeptimer.Self, caster.Self = me, me[0]
		}
	}
	os.Exit(run(os.Args))
}
