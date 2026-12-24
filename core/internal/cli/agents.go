package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/agents"
)

func (b *beam) agents(args []string) int {
	b.logAs = "-"
	action := "status"
	if len(args) > 0 {
		action, args = args[0], args[1:]
	}
	if slices.Contains([]string{"--help", "-h", "help"}, action) || helpFlag(args) != "" {
		fmt.Fprint(b.stdout, helpDetails("agents"))
		return 0
	}
	if !slices.Contains([]string{"install", "status", "remove"}, action) || (action == "status" && len(args) != 0) {
		fmt.Fprint(b.stderr, helpDetails("agents"))
		return 2
	}
	targets, err := agents.Targets(args)
	if err != nil {
		fmt.Fprintf(b.stderr, "rimokon agents: %s\n", err)
		return 2
	}
	if len(targets) == 0 {
		fmt.Fprintln(b.stdout, "No supported agents found. Name one with rimokon agents install AGENT.")
		return 0
	}
	code := 0
	agents.Skills(targets, action, func(name, path, msg string, err error) {
		if err != nil {
			fmt.Fprintf(b.stderr, "%s: %s: %v\n", name, path, err)
			code = 1
			return
		}
		if strings.Contains(name, agents.Shared) {
			name += " (shared)"
		}
		fmt.Fprintf(b.stdout, "%s: %s — %s\n", name, msg, path)
	})
	for _, a := range targets {
		if a.MCP != "" {
			if action == "install" {
				exe := cmp.Or(b.startedAs, b.beamPath())
				// A legacy launcher can be a symlink to this same installation.
				if filepath.Base(exe) == "beam" {
					renamed := filepath.Join(filepath.Dir(exe), "rimokon")
					current, e := os.Stat(exe)
					if sibling, err := os.Stat(renamed); err == nil && e == nil && os.SameFile(current, sibling) {
						exe = renamed
					}
				}
				config, err := a.MCPConfig(exe)
				if err != nil {
					fmt.Fprintln(b.stderr, err)
					code = 1
					continue
				}
				fmt.Fprintf(b.stdout, "%s: add this to %s:\n%s\n", a.Name, a.MCP, config)
			} else {
				fmt.Fprintf(b.stdout, "%s: MCP only; rimokon agents install %s prints the config\n", a.Name, a.Name)
			}
			continue
		}
		if len(a.Local) == 0 {
			continue
		}
		shared, _ := os.Stat(filepath.Join(a.Folder, "rimokon", "SKILL.md"))
		for _, root := range a.Local {
			file := filepath.Join(root, "skills", "rimokon", "SKILL.md")
			if local, err := os.Stat(file); err == nil && (shared == nil || !os.SameFile(local, shared)) {
				fmt.Fprintf(b.stdout, "Also found %s; the skill may appear twice. Left it alone.\n", file)
			}
		}
	}
	return code
}
