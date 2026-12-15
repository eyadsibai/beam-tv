// beam-core is Beam's Go program, BusyBox style: installed as (or linked to by) a tool's
// name, it runs that tool. `beam-core <tool> ...` works too.
//
// It has beam (the Go beam, which the bash beam runs for the commands it has: see
// internal/cli), dlna, cast (the caster, and its background service), what reaches a Google
// Cast device for the Python cast (chromecast-pipe) and tvcommon's read-only settings commands.
// Once Go does all of beam, this program is beam.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/caster"
	"github.com/eyadsibai/beam-tv/core/internal/cli"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/chromecast"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/sleeptimer"
)

var tools = map[string]func(args []string) int{
	"dlna":    dlna.Main,
	"cast":    castMain,
	"beam":    cli.Main,
	"tv":      cli.TV,      // the bash beam's: beam tv <command> for the TV it has worked out
	"speaker": cli.Speaker, // the bash beam's: one command for the speaker it has worked out
	// the wireless screen under its own name, until a release after the bar and the menu ask beam
	"tv-screen": cli.Screen,
	// what cast drives a Google Cast device through, in a process of its own
	"chromecast-pipe": chromecast.PipeMain,
	"tvcommon":        func(args []string) int { return config.Main(args, os.Stdout, os.Stderr) },
	"discover":        cli.Discover, // the bash beam's, and beam setup's: what's on the network
}

// api is what this beam-core offers the bash beam, which says which it needs in
// BEAM_CORE_API and asks with beam-core --api. It goes up only when the bash beam, or a tool
// beside it that runs beam-core (cast, tv-screen), starts needing something an older beam-core doesn't
// have (a new command, a new flag), not with every change: a beam-core and a beam with the
// same number work together. The two are held equal by tests/test_beam.py.
const api = 14

// notYet are Beam's tools that are still Python.
var notYet []string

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

func run(argv []string) int {
	name := strings.TrimSuffix(filepath.Base(argv[0]), ".exe")
	args := argv[1:]
	if name == "beam-core" {
		if len(args) == 1 && args[0] == "--api" { // the bash beam asks before each use: nothing else runs
			fmt.Println(api)
			return 0
		}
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
	if tool, ok := tools[name]; ok {
		return tool(args)
	}
	for _, n := range notYet {
		if n == name {
			fmt.Fprintf(os.Stderr, "beam-core: %s is not in beam-core yet; run Beam's own %s\n", name, name)
			return 127
		}
	}
	fmt.Fprintf(os.Stderr, "beam-core: no tool called %s (it has: %s)\n", name, names())
	return 127
}

func main() {
	cli.API = api
	if exe, err := os.Executable(); err == nil {
		sleeptimer.Self = []string{exe, "beam"}
	}
	os.Exit(run(os.Args))
}
