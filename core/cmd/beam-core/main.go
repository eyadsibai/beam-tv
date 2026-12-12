// beam-core is Beam's Go program, BusyBox style: installed as (or linked to by) a tool's
// name, it runs that tool. `beam-core <tool> ...` works too.
//
// It has beam (the Go beam, which the bash beam runs for the commands it has: see
// internal/cli), dlna and tvcommon's read-only settings commands; the other tools are
// still the Python ones. Once Go does all of beam, this program is beam.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/cli"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

var tools = map[string]func(args []string) int{
	"dlna":     dlna.Main,
	"beam":     cli.Main,
	"tv":       cli.TV, // the bash beam's: beam tv <command> for the TV it has worked out
	"tvcommon": func(args []string) int { return config.Main(args, os.Stdout, os.Stderr) },
}

// notYet are Beam's tools that are still Python (or bash).
var notYet = []string{"lgtv", "samsungtv", "androidtv", "cectv", "cast", "tv-screen"}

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
	os.Exit(run(os.Args))
}
