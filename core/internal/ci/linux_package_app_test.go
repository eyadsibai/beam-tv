package ci

import (
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// The .deb and .rpm have the remote and caster windows (#773): each file of the app, and for RPM,
// which leaves the folders it isn't told about, each folder.
func TestLinuxPackagesHaveTheWindows(t *testing.T) {
	const installed = "/usr/share/rimokon/apps/linux"
	spec := ciPlanRead(t, "packaging/linux/nfpm.yaml")
	app := filepath.Join(packagingRoot(t), "apps/linux")
	err := filepath.WalkDir(app, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(app, file)
		if err != nil {
			return err
		}
		to := path.Join(installed, filepath.ToSlash(rel))
		switch {
		case entry.IsDir():
			ciWorkflowContains(t, "RPM owns the app's folders", spec, "dst: "+to+"\n    type: dir\n    packager: rpm")
		case entry.Type()&fs.ModeSymlink != 0:
			// open-window is for key bindings from before `rimokon remote --window`: no package had it here
			ciWorkflowExcludes(t, "the checkout's own link", spec, rel)
		default:
			from := path.Join("apps/linux", path.Dir(filepath.ToSlash(rel)), "*"+path.Ext(rel))
			ciWorkflowContains(t, "the app's files", spec, "src: "+from+"\n    dst: "+path.Dir(to)+"\n    file_info:\n      mode: 0644")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ciWorkflowContains(t, "RPM owns the folder above", spec, "dst: /usr/share/rimokon/apps\n    type: dir\n    packager: rpm")
	ciWorkflowContains(t, "the desktop entry", spec, "src: .local/share/applications/rimokon.desktop\n    dst: /usr/share/applications/rimokon.desktop")
	// Quickshell isn't in every distribution: the packages install without it
	ciWorkflowExcludes(t, "package relations", spec, "quickshell")
	ciWorkflowContains(t, "the entry's changes are checked", ciWorkflowRead(t, ".github/workflows/linux-packages.yml").head, "'.local/share/applications/**'")
}

// A desktop hides an entry whose TryExec it can't find: without Quickshell, a click would do nothing.
func TestDesktopEntryWaitsForQuickshell(t *testing.T) {
	entry := ciPlanRead(t, ".local/share/applications/rimokon.desktop")
	main, _, _ := strings.Cut(entry, "[Desktop Action")
	ciWorkflowContains(t, "desktop entry", main, "\nTryExec=qs\n", "\nExec=rimokon remote --window\n")
}

func TestInstalledPackageCheckCoversTheWindows(t *testing.T) {
	build := ciPlanRead(t, "packaging/linux/build-and-check.sh")
	check := ciPlanRead(t, "packaging/linux/check-installed.sh")
	ciWorkflowContains(t, "the app's checksums", build, `"$scratch/verify/APP_SHA256SUMS"`)
	ciWorkflowContains(t, "the installed windows", check,
		"cd /usr/share/rimokon/apps/linux && sha256sum --quiet -c /verify/APP_SHA256SUMS",
		"test -s /usr/share/applications/rimokon.desktop",
		"needs Quickshell", "the $window window opens with")
	removed := check[strings.LastIndex(check, "dpkg -r rimokon"):]
	ciWorkflowContains(t, "nothing is left", removed, "/usr/share/rimokon /usr/share/beam-tv /usr/share/applications/rimokon.desktop")
	ciWorkflowExcludes(t, "the windows are there", check, "aren't in the .deb and .rpm packages")
}

func TestDocumentsSayThePackagesHaveTheWindows(t *testing.T) {
	for file, text := range oldNameDocs(t) {
		if strings.HasPrefix(file, "docs/release-notes/") {
			continue
		}
		if strings.Contains(text, "issues/773") || strings.Contains(text, "aren't in these packages") {
			t.Errorf("%s still says the .deb and .rpm have no windows", file)
		}
	}
	guide := ciPlanRead(t, "docs/install.md")
	ciWorkflowContains(t, "Quickshell for each system", guide,
		"sudo dnf install quickshell cascadia-mono-nf-fonts",
		"sudo apt install -t trixie-backports quickshell qml6-module-qtquick-controls qml6-module-qtquick-layouts",
		"ppa:avengemedia/danklinux", "sudo apt install quickshell qml6-module-qtquick-controls qml6-module-qtquick-layouts",
		"Ubuntu 24.04", "NerdFontsSymbolsOnly.tar.xz")
	// The program sends people to that heading
	ciWorkflowContains(t, "the heading in the program's hint", guide, "\n## Ubuntu, Debian, Fedora\n")
}
