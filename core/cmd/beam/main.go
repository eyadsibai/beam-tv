// Beam is one Go program. It also runs the compatibility commands when invoked by
// their linked names, or as beam-core <tool> ... through the old entry point.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/caster"
	"github.com/eyadsibai/beam-tv/core/internal/cli"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/sleeptimer"
)

var tools = map[string]func(args []string) int{
	"dlna": dlna.Main,
	"cast": castMain,
	"beam": cli.Main,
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
			beamlog.LogSafe("beam-core", "ERROR", message, "")
			fmt.Fprintln(os.Stderr, "beam: unexpected internal error; see beam logs")
			code = 1
		}
	}()
	name := strings.TrimSuffix(filepath.Base(argv[0]), ".exe")
	args := argv[1:]
	if name == "beam-core" {
		if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
			fmt.Printf("beam-core: Beam's tools in one program. Run it as a tool's name (a link named dlna),\n"+
				"or as: beam-core <tool> [args...]\nTools: %s\n", names())
			if len(args) == 0 {
				return 2
			}
			return 0
		}
		name, args = args[0], args[1:]
	}
	if handled, code := checkoutInstaller(name, args); handled {
		return code
	}
	if tool, ok := tools[name]; ok {
		return tool(args)
	}
	fmt.Fprintf(os.Stderr, "beam-core: no tool called %s (it has: %s)\n", name, names())
	return 127
}

// self is how a sleep timer runs this program again as beam, with beam before beam's arguments
// only when it's called beam-core (run as beam it is beam, and beam beam is no command). Run as
// beam or beam-core it keeps the path it was started by: under Homebrew that's the link in bin,
// which outlives a brew upgrade, where the Cellar path it points to doesn't. Run by another
// tool's name (on macOS os.Executable is the link it was run by, dlna say, which would run that
// tool), the link is resolved to learn which program it is.
func self(exe string) []string {
	name := func(p string) string { return strings.TrimSuffix(filepath.Base(p), ".exe") }
	if n := name(exe); n != "beam" && n != "beam-core" {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	if name(exe) == "beam" {
		return []string{exe}
	}
	return []string{exe, "beam"}
}

func main() {
	if exe, err := os.Executable(); err == nil {
		if me := self(exe); len(me) > 0 {
			sleeptimer.Self, caster.Self = me, me[0]
		}
	}
	os.Exit(run(os.Args))
}
