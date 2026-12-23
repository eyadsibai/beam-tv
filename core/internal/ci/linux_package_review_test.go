package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestLinuxPackageInputsTriggerVerification(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/linux-packages.yml")
	for _, path := range []string{
		"core/**", ".config/fish/completions/**", ".local/share/bash-completion/**",
		".local/share/zsh/**", "examples/systemd/**", "apps/linux/**", "skills/**", "README.md", "LICENSE",
	} {
		ciWorkflowContains(t, "package verification triggers", w.head, "'"+path+"'")
	}
}

func TestLinuxPackageReviewContents(t *testing.T) {
	spec := ciPlanRead(t, "packaging/linux/nfpm.yaml")
	legacy := ciPlanRead(t, "packaging/linux/upgrade-fixture.yaml")
	check := ciPlanRead(t, "packaging/linux/check-installed.sh")
	ciWorkflowContains(t, "legacy marker outside documentation", legacy, "dst: /usr/share/beam-tv/upgrade-fixture")
	ciWorkflowContains(t, "legacy marker check", check, "marker=/usr/share/beam-tv/upgrade-fixture")
	ciWorkflowContains(t, "distro zsh directories", spec,
		"dst: /usr/share/zsh/vendor-completions/_beam\n    packager: deb", "dst: /usr/share/zsh/site-functions/_beam\n    packager: rpm",
		"dst: /usr/share/zsh/vendor-completions/_rimokon", "dst: /usr/share/zsh/site-functions/_rimokon")
	ciWorkflowContains(t, "installed zsh directories", check, "zsh_dir=/usr/share/zsh/vendor-completions", "zsh_dir=/usr/share/zsh/site-functions")
	for _, unit := range []string{"rimokon-mpris.service", "beam-mpris.service", "lgtv-devmode-renew.service", "lgtv-devmode-renew.timer"} {
		ciWorkflowContains(t, "user service", spec, "dst: /usr/lib/systemd/user/"+unit)
	}
	build := ciPlanRead(t, "packaging/linux/build-and-check.sh")
	ciWorkflowContains(t, "stage user services", build, "SYSTEMD_UNITS", "%h/.local/bin/beam", "/usr/bin/rimokon", "examples/systemd/rimokon-mpris.service")
	ciWorkflowContains(t, "verify installed user services", check, "ExecStart=/usr/bin/rimokon mpris", "ExecStart=/usr/bin/rimokon devmode renew --quiet", "Alias=beam-mpris.service", "aren't in the .deb and .rpm packages yet")
	ciWorkflowExcludes(t, "package service lifecycle", build+check, "systemctl --user", "systemctl enable", "systemctl start")
	for _, dir := range []string{
		"/usr/share/beam-tv", "/usr/share/beam-tv/skills", "/usr/share/beam-tv/skills/beam", "/usr/share/doc/rimokon", "/usr/share/licenses/rimokon",
		"/usr/share/rimokon", "/usr/share/rimokon/skills", "/usr/share/rimokon/skills/rimokon",
	} {
		ciWorkflowContains(t, "RPM owns the directories it creates", spec, "dst: "+dir+"\n    type: dir\n    packager: rpm")
	}
}

func TestLinuxInstalledChecksVerifyFreshAndRetainedSettings(t *testing.T) {
	check := ciPlanRead(t, "packaging/linux/check-installed.sh")
	ciWorkflowContains(t, "nonempty shell completion", check, `test -s "/usr/share/bash-completion/completions/$tool"`)
	ciWorkflowContains(t, "fresh and retained settings lifecycle", check,
		"assert_empty_settings", "assert_package_inventory", "settings_snapshot", "before_upgrade", "before_removal", "after_removal", "assert_same_snapshot \"$before_removal\" \"$after_removal\"")
	for _, name := range []string{"config", "keys", "learned", "state"} {
		if !strings.Contains(check, name) {
			t.Errorf("missing retained %s fixture", name)
		}
	}
	// HOME and the discovery boundary must precede either package manager.
	setup := strings.Index(check, "export HOME XDG_CONFIG_HOME=")
	if setup < 0 || setup > strings.Index(check, "dpkg -i") || setup > strings.Index(check, "rpm -U") {
		t.Error("isolate HOME and XDG before the first package installation")
	}
}

func TestLinuxNativePackageUpgradeFromSourceIsDocumented(t *testing.T) {
	doc := ciPlanRead(t, "docs/install.md")
	_, section, _ := strings.Cut(doc, "## Ubuntu, Debian, Fedora")
	section, _, _ = strings.Cut(section, "\n## ")
	ciWorkflowContains(t, "source installation transition", section,
		"install.sh --uninstall", "settings, keys and state", "~/.local/bin", "command -v rimokon", "rimokon-mpris.service", "lgtv-devmode-renew.timer", "disable --now beam-mpris.service", "disable --now lgtv-devmode-renew.timer",
		"rm -f ~/.config/systemd/user/{beam-mpris,rimokon-mpris}.service ~/.config/systemd/user/lgtv-devmode-renew.{service,timer} && systemctl --user daemon-reload")
	if timer := strings.Index(section, "If a sleep timer is set"); timer < 0 || timer > strings.Index(section, "install.sh --uninstall") {
		t.Error("a sleep timer runs the old program: say so before the removal command")
	}
	ciWorkflowContains(t, "since when there are packages", section, "Since v0.13.0")
	ciWorkflowContains(t, "what the packages leave out", section, "`rimokon remote --window`", "issues/773", "`rimokon web`")
}

// Execute the exact small, read-only lifecycle checks from the real container
// script. No package manager or installed program runs in these unit tests.
func installedCheckFunction(t *testing.T, name string) string {
	t.Helper()
	source := ciPlanRead(t, "packaging/linux/check-installed.sh")
	_, body, found := strings.Cut(source, name+"() {\n")
	if !found {
		t.Fatal("installed check is absent: " + name)
	}
	body, _, found = strings.Cut(body, "\n}\n")
	if !found {
		t.Fatal("installed check has no end: " + name)
	}
	return name + "() {\n" + body + "\n}\n"
}

func TestLinuxPackageInventoryRejectsUserSettings(t *testing.T) {
	fn := installedCheckFunction(t, "assert_package_inventory")
	for _, tc := range []struct {
		name, paths string
		wantFailure bool
	}{
		{"native", "/.\n/usr\n/usr/bin/rimokon\n/usr/share/rimokon/skills\n", false},
		{"skeleton", "/usr/bin/rimokon\n/etc/skel/.config/rimokon\n", true},
		{"root settings", "/root/.config/rimokon\n", true},
		{"home settings", "/home/fixture/.config/rimokon\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := ciWorkflowRunScript(t, t.TempDir(), fn+`printf '%s' "$PACKAGE_PATHS" | assert_package_inventory`, append(os.Environ(), "PACKAGE_PATHS="+tc.paths))
			if (code != 0) != tc.wantFailure || tc.wantFailure && !strings.Contains(errOut, "package owns an unexpected path") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
		})
	}
}

func TestLinuxPackageFreshSettingsMustBeAbsent(t *testing.T) {
	fn := installedCheckFunction(t, "assert_empty_settings")
	for _, name := range []string{"clean", "beam", "rimokon", "dangling"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			switch name {
			case "clean":
			case "dangling":
				if err := os.Symlink("missing", filepath.Join(root, "rimokon")); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
					t.Fatal(err)
				}
			}
			code, out, errOut := ciWorkflowRunScript(t, root, fn+"assert_empty_settings", append(os.Environ(), "XDG_CONFIG_HOME="+root))
			if (code != 0) != (name != "clean") || name != "clean" && !strings.Contains(errOut, "fresh installation created") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
		})
	}
}

func TestLinuxPackageRemovalSnapshotDetectsChanges(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux package checker uses GNU find")
	}
	fn := installedCheckFunction(t, "settings_snapshot") + installedCheckFunction(t, "assert_same_snapshot")
	for _, change := range []string{"none", "delete", "change", "permission", "empty directory"} {
		t.Run(change, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"config/beam/keys", "data", "cache", "state"} {
				if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			testFile(t, filepath.Join(root, "config/beam/keys/fixture"), "key fixture", 0600)
			operation := map[string]string{"none": ":", "delete": "rm config/beam/keys/fixture", "change": "printf changed > config/beam/keys/fixture", "permission": "chmod 644 config/beam/keys/fixture", "empty directory": "mkdir config/rimokon"}[change]
			script := "set -o pipefail\n" + fn + "settings_snapshot > before\n" + operation + "\nsettings_snapshot > after\nassert_same_snapshot before after"
			code, out, errOut := ciWorkflowRunScript(t, root, script, append(os.Environ(), "HOME="+root))
			if (code != 0) != (change != "none") || change != "none" && !strings.Contains(errOut, "package operation changed user settings, keys or state") {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
		})
	}
}

// Without a mode, nfpm takes a link's from its target on the computer that builds: with Rimokon
// installed there, the .deb got an empty folder for skills/beam instead of the link.
func TestLinuxPackageLinksDontDependOnTheBuilder(t *testing.T) {
	for _, name := range []string{"nfpm.yaml", "upgrade-fixture.yaml"} {
		links := 0
		for _, entry := range regexp.MustCompile(`(?m)^  - `).Split(ciPlanRead(t, "packaging/linux/"+name), -1) {
			entry = "\n    " + entry // its first key looks like the others
			if !strings.Contains(entry, "\n    type: symlink\n") {
				continue
			}
			links++
			if !strings.Contains(entry, "\n    file_info:\n      mode: 0777\n") {
				t.Errorf("%s: this link has no mode of its own:%s", name, entry)
			}
		}
		if links == 0 {
			t.Errorf("%s: found no links, so this checked nothing", name)
		}
	}
}
