package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// User skill locations checked 2026-12-24 against the Codex, Gemini CLI
// and OpenCode skills guides. All three read ~/.agents/skills. Claude Code
// reads ~/.claude/skills. Do not put a second copy in a tool's private tree.
const Shared = "codex, gemini, opencode"

type Target struct {
	Name, Folder string
	// For an MCP app this is the destination to tell the user about, never opened.
	MCP   string
	Local []string
}

func folderExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Targets validates the whole request before creating anything. Detection
// uses the agent's own directory; explicitly naming one opts in to creating it.
func Targets(names []string) ([]Target, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, fmt.Errorf("set HOME to an absolute path")
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	apps := config
	if runtime.GOOS == "darwin" {
		apps = filepath.Join(home, "Library", "Application Support")
	}
	claude := filepath.Join(home, ".claude")
	shared := filepath.Join(home, ".agents", "skills")
	desktop, cursor, code := filepath.Join(apps, "Claude"), filepath.Join(home, ".cursor"), filepath.Join(apps, "Code")
	targets := []Target{
		{"claude", filepath.Join(claude, "skills"), "", nil},
		{Shared, shared, "", []string{filepath.Join(home, ".codex"), filepath.Join(home, ".gemini"), filepath.Join(config, "opencode")}},
		{"claude-desktop", desktop, "Claude Desktop's claude_desktop_config.json", nil},
		{"cursor", cursor, filepath.Join(cursor, "mcp.json"), nil},
		{"vscode", code, "your project's .vscode/mcp.json", nil},
	}
	var found []Target
	for _, a := range targets {
		wanted := false
		if len(names) > 0 {
			wanted = slices.ContainsFunc(names, a.accepts)
		} else {
			switch a.Name {
			case "claude":
				wanted = folderExists(claude)
			case Shared:
				wanted = folderExists(shared) || slices.ContainsFunc(a.Local, folderExists)
			default:
				wanted = folderExists(a.Folder)
			}
		}
		if wanted {
			found = append(found, a)
		}
	}
	for _, name := range names {
		if !slices.ContainsFunc(found, func(a Target) bool { return a.accepts(name) }) {
			return nil, fmt.Errorf("unknown agent %q", name)
		}
	}
	return found, nil
}

func (a Target) accepts(name string) bool {
	return a.Name == name || a.Name == Shared && (name == "shared" || slices.Contains(strings.Split(Shared, ", "), name))
}

// MCPConfig prints instructions only. Keep a stable, absolute invocation path
// so a graphical app can start the server without the user's shell PATH.
func (a Target) MCPConfig(exe string) (string, error) {
	if !filepath.IsAbs(exe) {
		return "", fmt.Errorf("cannot locate the full path to rimokon")
	}
	key := "mcpServers"
	server := map[string]any{"command": exe, "args": []string{"mcp"}}
	if a.Name == "vscode" {
		key = "servers"
		server["type"] = "stdio"
	}
	data, err := json.MarshalIndent(map[string]any{key: map[string]any{"rimokon": server}}, "", "  ")
	return string(data), err
}

// Visit each physical folder just once. A linked skills parent is common for
// dotfiles, but the skill directory and both files must be ours.
func Skills(targets []Target, action string, report func(string, string, string, error)) {
	resolved := map[string]string{}
	var paths []string
	for _, a := range targets {
		if a.MCP != "" {
			continue
		}
		folder := a.Folder
		if action == "install" {
			if err := os.MkdirAll(folder, 0700); err != nil {
				report(a.Name, folder, "", err)
				continue
			}
		}
		actual, err := filepath.EvalSymlinks(folder)
		if err == nil {
			folder = actual
		} else if !os.IsNotExist(err) {
			report(a.Name, folder, "", err)
			continue
		}
		path := filepath.Join(folder, "rimokon")
		if resolved[path] == "" {
			paths = append(paths, path)
			resolved[path] = a.Name
		} else {
			resolved[path] += ", " + a.Name
		}
	}
	for _, path := range paths {
		var err error
		state := inspect(path)
		msg := state.state
		if action != "status" {
			msg, err = change(path, state, action)
		}
		if oldBeam(path) {
			msg += " (previous skill left at " + filepath.Join(filepath.Dir(path), "beam") + ")"
		}
		report(resolved[path], path, msg, err)
	}
}
