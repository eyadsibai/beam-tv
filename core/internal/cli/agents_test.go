package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agentFile(t *testing.T, home, name string) string {
	t.Helper()
	return filepath.Join(home, name, "skills", "rimokon", "SKILL.md")
}

func TestAgentsInstallWithoutSettings(t *testing.T) {
	home := sandbox(t, "default = [\n")
	path := agentFile(t, home, ".claude")
	code, out, errs, _ := runBeam(t, "agents", "install", "claude")
	if code != 0 || errs != "" || !strings.Contains(out, "claude: installed") {
		t.Fatalf("agents install: %d, %q, %q", code, out, errs)
	}
	current, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(current), "name: rimokon") {
		t.Fatalf("skill: %q, %v", current, err)
	}
	if _, err := os.Lstat(agentFile(t, home, ".codex")); !os.IsNotExist(err) {
		t.Fatal("explicit installation touched Codex")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if code, out, errs, _ := runBeam(t, "agents", "install", "claude"); code != 0 || errs != "" || !strings.Contains(out, "already current") {
		t.Fatalf("repeat install: %d, %q, %q", code, out, errs)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(info, after) {
		t.Fatal("repeat install replaced a current copy")
	}
	if code, out, errs, _ := runBeam(t, "agents", "status"); code != 0 || errs != "" || !strings.Contains(out, "claude: current") {
		t.Fatalf("status: %d, %q, %q", code, out, errs)
	}
	if err := os.WriteFile(path, []byte("my instructions\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "remove"} {
		if code, _, errs, _ := runBeam(t, "agents", action, "claude"); code != 1 || !strings.Contains(errs, "modified") {
			t.Errorf("%s a modified skill: %d, %q", action, code, errs)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "my instructions\n" {
			t.Fatalf("modified skill changed: %q, %v", got, err)
		}
	}
}

func TestAgentsDiscoveryAndUnknownNames(t *testing.T) {
	home := sandbox(t, "")
	for _, path := range []string{".claude", ".gemini", ".cursor"} {
		if err := os.MkdirAll(filepath.Join(home, path), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cursor := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.WriteFile(cursor, []byte("my config"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs, _ := runBeam(t, "agents", "install", "claude", "unknown"); code != 2 || !strings.Contains(errs, "unknown agent") {
		t.Fatalf("unknown agent: %d %q", code, errs)
	}
	if _, err := os.Lstat(agentFile(t, home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("invalid agent list changed a skill")
	}
	code, out, errs, _ := runBeam(t, "agents", "install")
	if code != 0 || errs != "" || !strings.Contains(out, "mcpServers") || !strings.Contains(out, "cursor") {
		t.Fatalf("discover install: %d %q %q", code, out, errs)
	}
	for _, name := range []string{".claude", ".agents"} {
		if _, err := os.Stat(agentFile(t, home, name)); err != nil {
			t.Errorf("discovered %s: %v", name, err)
		}
	}
	if _, err := os.Lstat(agentFile(t, home, ".codex")); !os.IsNotExist(err) {
		t.Fatal("discovery created absent Codex")
	}
	if got, err := os.ReadFile(cursor); err != nil || string(got) != "my config" {
		t.Errorf("Cursor config changed: %q %v", got, err)
	}
	if code, out, errs, _ := runBeam(t, "agents", "remove"); code != 0 || errs != "" || !strings.Contains(out, "removed") {
		t.Fatalf("remove: %d %q %q", code, out, errs)
	}
	for _, name := range []string{".claude", ".agents"} {
		if _, err := os.Lstat(agentFile(t, home, name)); !os.IsNotExist(err) {
			t.Errorf("removed %s: %v", name, err)
		}
	}
}

func TestAgentsHelp(t *testing.T) {
	sandbox(t, "default = [\n")
	for _, args := range [][]string{{"help", "agents"}, {"agents", "--help"}, {"agents", "install", "--help"}, {"agents", "remove", "--help"}, {"agents", "install", "claude", "--help"}} {
		if code, out, errs, _ := runBeam(t, args...); code != 0 || errs != "" || !strings.Contains(out, "rimokon agents install") {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
	if code, out, errs, _ := runBeam(t, "--complete", "help"); code != 0 || errs != "" || !strings.Contains(out, "agents\n") {
		t.Errorf("help completion: %d %q %q", code, out, errs)
	}
	if code, out, errs, _ := runBeam(t, "help", "all"); code != 0 || errs != "" || !strings.Contains(out, "rimokon agents install") {
		t.Errorf("full help missing agents: %d %q", code, errs)
	}
}

func TestAgentsSharedFoldersAndMCP(t *testing.T) {
	for _, who := range []string{"codex", "opencode", "gemini"} {
		t.Run(who, func(t *testing.T) {
			home := sandbox(t, "")
			root := filepath.Join(home, "."+who)
			if who == "opencode" {
				root = filepath.Join(home, "config/opencode")
			}
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			if code, out, _, _ := runBeam(t, "agents", "install"); code != 0 || strings.Count(out, "installed") != 1 || !strings.Contains(out, "codex, gemini, opencode") {
				t.Fatalf("discovery: %d %q", code, out)
			}
			if _, err := os.Stat(agentFile(t, home, ".agents")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(root, "skills")); !os.IsNotExist(err) {
				t.Fatal("installed twice")
			}
			if code, out, _, _ := runBeam(t, "agents", "remove", who); code != 0 || !strings.Contains(out, "codex, gemini, opencode") {
				t.Fatalf("shared removal: %d %s", code, out)
			}
			if _, err := os.Stat(agentFile(t, home, ".agents")); !os.IsNotExist(err) {
				t.Fatal("left active shared file")
			}
		})
	}
	home := sandbox(t, "")
	for _, cmd := range []string{"status", "install", "remove"} {
		if code, out, _, _ := runBeam(t, "agents", cmd); code != 0 || !strings.Contains(out, "No supported agents") {
			t.Fatalf("empty home: %d %q", code, out)
		}
	}
	if code, out, _, _ := runBeam(t, "agents", "install", "cursor", "claude-desktop", "vscode"); code != 0 || strings.Count(out, "mcpServers") != 2 || !strings.Contains(out, `"servers"`) || !strings.Contains(out, `"stdio"`) {
		t.Fatal("MCP config missing", out)
	}
	for _, root := range []string{".cursor", ".claude", ".agents", ".codex", ".gemini", "config/opencode", "config/Code", "config/Claude"} {
		if _, err := os.Stat(filepath.Join(home, root)); !os.IsNotExist(err) {
			t.Errorf("created %s", root)
		}
	}
}

func TestAgentsLinkedParentAndExistingLocalCopies(t *testing.T) {
	home := sandbox(t, "")
	real := filepath.Join(home, "dotfiles", "skills")
	for _, dir := range []string{real, filepath.Join(home, ".claude"), filepath.Join(home, ".codex", "skills", "rimokon")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	path := agentFile(t, home, ".codex")
	if err := os.WriteFile(path, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, errs, _ := runBeam(t, "agents", "install")
	if code != 0 || !strings.Contains(out, real) || !strings.Contains(out, ".codex") || !strings.Contains(out, "twice") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(real, "rimokon", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "mine" {
		t.Fatal("touched a local copy")
	}
}

func TestAgentsContinueWhenOneFolderFails(t *testing.T) {
	home := sandbox(t, "")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "missing"), filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	code, out, errs, _ := runBeam(t, "agents", "install", "claude", "codex", "gemini", "opencode")
	if code != 1 || !strings.Contains(errs, "claude") || strings.Count(out, "installed") != 1 {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	if _, err := os.Stat(agentFile(t, home, ".agents")); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsLegacyAndLocalSkillsAreOnlyMentioned(t *testing.T) {
	home := sandbox(t, "")
	for _, root := range []string{".claude", ".codex", ".gemini", "config/opencode"} {
		skill := agentFile(t, home, root)
		if root == ".claude" {
			skill = filepath.Join(home, root, "skills", "beam", "SKILL.md")
		}
		if err := os.MkdirAll(filepath.Dir(skill), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(skill, []byte("mine"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, action := range []string{"install", "status", "remove"} {
		code, out, errs, _ := runBeam(t, "agents", action)
		if code != 0 || strings.Contains(out, "skills/beam") || strings.Count(out, "twice") != 3 {
			t.Errorf("%s: %d %q %q", action, code, out, errs)
		}
	}
	for _, root := range []string{".codex", ".gemini", "config/opencode"} {
		if got, err := os.ReadFile(agentFile(t, home, root)); err != nil || string(got) != "mine" {
			t.Fatalf("touched local skill: %v", err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(home, ".claude", "skills", "beam", "SKILL.md")); err != nil || string(got) != "mine" {
		t.Fatal("touched previous skill")
	}
}

func TestAgentsSharedParentsAreVisitedOnce(t *testing.T) {
	home := sandbox(t, "")
	path := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".agents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "status", "remove"} {
		code, out, errs, _ := runBeam(t, "agents", action)
		if code != 0 || strings.Count(out, path) != 1 || !strings.Contains(out, "claude") || !strings.Contains(out, "opencode") {
			t.Fatalf("shared target, %s: %d %q %q", action, code, out, errs)
		}
	}
}

func TestAgentsNoOtherWrites(t *testing.T) {
	home := sandbox(t, "")
	for _, args := range [][]string{{"agents", "install", "cursor"}, {"agents", "status"}, {"agents", "remove", "gemini"}} {
		if code, _, _, _ := runBeam(t, args...); code != 0 {
			t.Fatal(args)
		}
	}
	for _, name := range []string{".agents", ".gemini", "state/beam/beam.log", "state/rimokon/rimokon.log"} {
		if _, err := os.Lstat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("wrote %s", name)
		}
	}
}

func TestAgentsReadOnlyResolvedParent(t *testing.T) {
	home := sandbox(t, "")
	parent := filepath.Join(home, "store", "skills")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parent, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0700) })
	code, out, errs, _ := runBeam(t, "agents", "install", "claude", "codex")
	if code != 1 || !strings.Contains(errs, parent) || !strings.Contains(out, "codex") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("read-only target: %s %v", entries, err)
	}
}

func TestAgentsSharedAndPrintOnce(t *testing.T) {
	home := sandbox(t, "")
	if code, out, errs, _ := runBeam(t, "agents", "install", "shared", "codex", "opencode"); code != 0 || strings.Count(out, "installed") != 1 {
		t.Fatalf("shared alias %d: %s %s", code, out, errs)
	}
	if _, err := os.Stat(agentFile(t, home, ".agents")); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsDetectFoldersOnly(t *testing.T) {
	home := sandbox(t, "")
	for _, entry := range []string{".claude", ".codex", ".cursor", ".gemini", "config/opencode"} {
		if err := os.WriteFile(filepath.Join(home, entry), []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errs, _ := runBeam(t, "agents", "install")
	if code != 0 || errs != "" || !strings.Contains(out, "No supported agents") {
		t.Fatalf("file is not a config folder: %d %s %s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Fatal("created a skill folder")
	}
}

func TestAgentsAliasIsNotAnotherCopy(t *testing.T) {
	home := sandbox(t, "")
	shared := filepath.Join(home, ".agents", "skills")
	for _, p := range []string{shared, filepath.Join(home, ".codex")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(shared, filepath.Join(home, ".codex", "skills")); err != nil {
		t.Fatal(err)
	}
	if code, out, errs, _ := runBeam(t, "agents", "install", "codex"); code != 0 || strings.Contains(out, "twice") {
		t.Fatalf("one copy reached two ways: %d %q %q", code, out, errs)
	}
}
