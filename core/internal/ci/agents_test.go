package ci

import (
	"path/filepath"
	"testing"
)

// Catch a stale embedded skill before building the CLI. The installed-binary
// contract also checks what actually reaches an agent's folder.
func TestEmbeddedSkillMatchesSource(t *testing.T) {
	root := packagingRoot(t)
	source := packagingRead(t, filepath.Join(root, "skills/rimokon/SKILL.md"))
	bundled := packagingRead(t, filepath.Join(root, "core/internal/agents/rimokon.skill"))
	if source != bundled {
		t.Fatal("the bundled skill differs from skills/rimokon/SKILL.md. In core, run go generate ./internal/agents and commit core/internal/agents/rimokon.skill")
	}
}
