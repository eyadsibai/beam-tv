//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The contract harness copies only the compiled binary into the isolated
// installation. The command must find its skill without a checkout/package
// data directory, and the printed MCP config must name that installed Rimokon.
func TestAgentsFromInstalledBinary(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = [\n")
	result := h.Beam("agents", "install", "claude", "cursor")
	if result.Code != 0 || result.Err != "" {
		t.Fatalf("install: %+v", result)
	}
	path := h.Path(".claude/skills/rimokon/SKILL.md")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(contract.Repo("skills/rimokon/SKILL.md"))
	if err != nil || string(got) != string(source) {
		t.Fatal("installed skill differs from shipped skill")
	}
	start := strings.Index(result.Out, "{")
	if start < 0 {
		t.Fatal("MCP JSON missing")
	}
	var config struct {
		Servers map[string]struct {
			Command string
			Args    []string
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(result.Out[start:]), &config); err != nil {
		t.Fatal(err)
	}
	server := config.Servers["rimokon"]
	if server.Command != h.Path("install/bin/rimokon") || len(server.Args) != 1 || server.Args[0] != "mcp" {
		t.Errorf("MCP server: %+v", server)
	}
	if _, err := os.Lstat(h.Path(".cursor")); !os.IsNotExist(err) {
		t.Fatal("MCP configuration was changed")
	}
	if result := h.Beam("agents", "status"); result.Code != 0 || !strings.Contains(result.Out, "claude: current") {
		t.Fatalf("status: %+v", result)
	}
	if result := h.Beam("agents", "remove", "claude"); result.Code != 0 || !strings.Contains(result.Out, "removed") {
		t.Fatalf("remove: %+v", result)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("skill still active after remove")
	}
}

func TestAgentsShareSkillWithoutAffectingOthers(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	if err := os.MkdirAll(h.Path(".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	h.File(".gemini/settings.json", "unchanged", 0600)
	r := h.Beam("agents", "install", "codex", "opencode", "gemini")
	if r.Code != 0 || !strings.Contains(r.Out, "codex, gemini, opencode") || strings.Count(r.Out, "installed") != 1 {
		t.Fatal(r)
	}
	path := h.Path(".agents/skills/rimokon/SKILL.md")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".claude", ".codex", ".gemini/skills", "config/opencode", "state/beam/beam.log"} {
		if _, err := os.Lstat(h.Path(d)); !os.IsNotExist(err) {
			t.Errorf("unexpected write %s: %v", d, err)
		}
	}
	if args := h.Beam("agents", "remove", "codex"); args.Code != 0 || !strings.Contains(args.Out, "codex, gemini, opencode") {
		t.Fatal(args)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("shared copy should be gone: %v", err)
	}
}

func TestAgentsGuides(t *testing.T) {
	for _, path := range []string{"README.md", "docs/using-beam.md", "skills/rimokon/SKILL.md", "site/index.html"} {
		data, err := os.ReadFile(contract.Repo(path))
		if err != nil || !strings.Contains(string(data), "rimokon agents install") {
			t.Errorf("%s: missing local skill command (%v)", path, err)
		}
	}
}
