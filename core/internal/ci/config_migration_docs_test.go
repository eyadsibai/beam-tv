package ci

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRetiredConverterDocsDescribeUpgradePath(t *testing.T) {
	root := packagingRoot(t)
	for _, path := range []string{"README.md", "docs/configuration.md", "docs/install.md", "docs/using-beam.md", "docs/troubleshooting.md", "skills/beam/SKILL.md", "site/index.html", "docs/release-notes/v0.12.0.md"} {
		t.Run(path, func(t *testing.T) {
			text := packagingRead(t, filepath.Join(root, path))
			if !strings.Contains(text, "0.11.x") || strings.Contains(text, "beam settings migrate") {
				t.Errorf("%s must describe the intermediate release without a removed command", path)
			}
		})
	}
}

func TestMigrationReleaseNotesDescribeWorkerAndOldLayout(t *testing.T) {
	text := packagingRead(t, filepath.Join(packagingRoot(t), "docs/release-notes/v0.11.0.md"))
	for _, phrase := range []string{"beam-mpris.service", "RestartPreventExitStatus=78", "systemctl --user daemon-reload", "~/.config/media", "lgtv", "samsungtv", "no longer imported"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("missing release guidance %q", phrase)
		}
	}
}

func TestVendorRegenerationDocumentsDevelopmentFiles(t *testing.T) {
	text := packagingRead(t, filepath.Join(packagingRoot(t), "CONTRIBUTING.md"))
	for _, file := range []string{"go -C core mod vendor", ".dockerignore", ".gitattributes", ".gitignore", ".golangci.toml", ".goreleaser.yaml", "AGENTS.md", "CONTRIBUTING.md", "Dockerfile", "README.md", "SECURITY.md", "capability_baseline.txt", "caps.sh", "ci.sh", "test-go-versions.sh"} {
		if !strings.Contains(text, file) {
			t.Errorf("missing vendoring guidance %q", file)
		}
	}
}
