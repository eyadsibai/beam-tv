package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckoutLinkOwnership(t *testing.T) {
	f := newFixture(t)
	root := filepath.Dir(f.src)
	sibling := f.src + "-sibling"
	writeFile(t, f.srcPath(".local/bin/beam"), "beam\n", 0o755)
	writeFile(t, filepath.Join(sibling, "beam"), "foreign\n", 0o600)
	writeFile(t, f.homePath(".local/bin/file"), "mine\n", 0o600)
	symlink(t, f.src, filepath.Join(root, "checkout-alias"))
	symlink(t, sibling, f.srcPath("outside"))
	symlink(t, "loop2", f.homePath(".local/bin/loop1"))
	symlink(t, "loop1", f.homePath(".local/bin/loop2"))
	for _, tc := range []struct {
		name, target string
		owned        bool
	}{
		{"direct", f.srcPath(".local/bin/beam"), true},
		{"relative", "../../../Beam checkout/.local/bin/beam", true},
		{"through-alias", filepath.Join(root, "checkout-alias/.local/bin/beam"), true},
		{"stale", f.srcPath(".local/share/beam/tvcommon.py"), true},
		{"stale-through-alias", filepath.Join(root, "checkout-alias/.local/share/beam/tvcommon.py"), true},
		{"missing-then-back", f.src + "/missing/../.local/bin/beam", true},
		{"sibling", filepath.Join(sibling, "beam"), false},
		{"outside-via-checkout", f.srcPath("outside/beam"), false},
		{"outside-then-back", f.src + "/outside/../foreign", false},
		{"file", "", false},
		{"loop1", "", false},
		{"checkout-root", f.src, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := f.homePath(".local/bin/" + tc.name)
			if tc.target != "" {
				symlink(t, tc.target, path)
			}
			if got := ownsLink(f.src, path); got != tc.owned {
				t.Errorf("ownership of %s: %v, want %v", path, got, tc.owned)
			}
		})
	}
}

func TestPruneDoesNotWalkDirectorySymlink(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.src), "foreign-plugin")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(outside, "stale")
	symlink(t, f.srcPath(".local/share/beam/old"), link)
	symlink(t, outside, f.homePath(".config/omarchy/plugins/foreign"))
	f.wantCode(0, "--uninstall")
	wantLink(t, link, f.srcPath(".local/share/beam/old"))
	wantLink(t, f.homePath(".config/omarchy/plugins/foreign"), outside)
}

func TestPruneDoesNotWalkNestedPluginThroughSymlink(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.src), "other-plugin")
	link := filepath.Join(outside, "tools", "stale")
	symlink(t, f.srcPath("missing"), link)
	symlink(t, outside, f.homePath(plugin))
	f.wantCode(0, "--uninstall")
	wantLink(t, link, f.srcPath("missing"))
	wantLink(t, f.homePath(plugin), outside)
}

func TestHomeAliasOfCheckoutIsRefusedBeforeBuild(t *testing.T) {
	f := newFixture(t)
	old := f.srcPath(".local/bin/beam")
	writeFile(t, old, "old beam\n", 0o755)
	alias := filepath.Join(filepath.Dir(f.src), "home-alias")
	symlink(t, f.src, alias)
	f.env.Home = alias
	f.wantCode(1, "--force")
	if len(f.commands.commands) != 0 || !strings.Contains(f.err.String(), "checkout and the destination home must be distinct") {
		t.Errorf("unsafe home accepted: %v, %q", f.commandNames(), f.err.String())
	}
	wantFile(t, old, "old beam\n")
	wantAbsent(t, old+".bak")
}

func TestInstallDoesNotReplaceCheckoutThroughHomeDirectoryLink(t *testing.T) {
	f := newFixture(t)
	symlink(t, f.srcPath(".local/bin"), f.homePath(".local/bin"))
	f.wantCode(1, "--force")
	wantLink(t, f.srcPath(".local/bin/dlna"), "beam")
	wantFile(t, f.srcPath(beamRel), "new beam\n")
	wantAbsent(t, f.srcPath(beamRel+".bak"))
	wantLink(t, f.homePath(".local/bin"), f.srcPath(".local/bin"))
}

func TestUninstallDoesNotPruneCheckoutThroughHomeParentLink(t *testing.T) {
	f := newFixture(t)
	symlink(t, f.srcPath(".local"), f.homePath(".local"))
	f.wantCode(1, "--uninstall")
	wantLink(t, f.srcPath(".local/bin/dlna"), "beam")
	wantLink(t, f.srcPath(".local/bin/cast"), "beam")
	wantLink(t, f.homePath(".local"), f.srcPath(".local"))
}

func TestForeignLoopingPluginSymlinkIsPreserved(t *testing.T) {
	f := newFixture(t)
	loop := f.homePath(pluginsRoot + "/loop")
	symlink(t, "loop", loop)
	f.wantCode(0)
	wantLink(t, loop, "loop")
	wantLink(t, f.homePath(beamRel), f.srcPath(beamRel))
	f.wantCode(0, "--uninstall")
	wantLink(t, loop, "loop")
	wantAbsent(t, f.homePath(beamRel))
}
