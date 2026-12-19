package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the ownership and pruning functions without executing the installer.
// They must work when Python is absent, including after a checkout loses files.
func TestCheckoutLinkOwnership(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "Beam checkout")
	sibling := src + "-sibling"
	home := filepath.Join(dir, "home")
	bin := filepath.Join(home, ".local", "bin")
	for _, path := range []string{filepath.Join(src, ".local/bin"), sibling, bin, filepath.Join(dir, "tools")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(src, ".local/bin/beam"))
	write(filepath.Join(sibling, "beam"))
	write(filepath.Join(bin, "file"))
	link(src, filepath.Join(dir, "checkout-alias"))
	link(sibling, filepath.Join(src, "outside"))
	link("loop2", filepath.Join(bin, "loop1"))
	link("loop1", filepath.Join(bin, "loop2"))
	readlink, err := exec.LookPath("readlink")
	if err != nil {
		t.Fatal(err)
	}
	link(readlink, filepath.Join(dir, "tools/readlink"))

	ours := installerFunction(t, "ours")
	for _, test := range []struct {
		name   string
		target string
		owned  bool
	}{
		{"direct", filepath.Join(src, ".local/bin/beam"), true},
		{"relative", "../../../Beam checkout/.local/bin/beam", true},
		{"through-alias", filepath.Join(dir, "checkout-alias/.local/bin/beam"), true},
		{"stale", filepath.Join(src, ".local/share/beam/tvcommon.py"), true},
		{"stale-through-alias", filepath.Join(dir, "checkout-alias/.local/share/beam/tvcommon.py"), true},
		{"missing-then-back", src + "/missing/../.local/bin/beam", true},
		{"sibling", filepath.Join(sibling, "beam"), false},
		{"outside-via-checkout", filepath.Join(src, "outside/beam"), false},
		{"file", "", false},
		{"loop1", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(bin, test.name)
			if test.target != "" {
				link(test.target, path)
			}
			cmd := exec.Command("bash", "-c", ours+"\nsrc=$1\nif ours \"$2\"; then echo owned; else echo foreign; fi", "test", src, path)
			cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Join(dir, "tools")}
			out, err := cmd.CombinedOutput()
			want := "foreign\n"
			if test.owned {
				want = "owned\n"
			}
			if err != nil || string(out) != want {
				t.Errorf("ownership: %q (%v), want %q", out, err, want)
			}
		})
	}

	// The repository's old shared-module folder no longer appears in the file
	// inventory. Pruning still removes its dead link, leaving a foreign one.
	share := filepath.Join(home, ".local/share/beam")
	if err := os.MkdirAll(share, 0o700); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(src, ".local/share/beam/tvcommon.py"), filepath.Join(share, "tvcommon.py"))
	link(filepath.Join(sibling, "beam"), filepath.Join(share, "foreign"))
	cmd := exec.Command("bash", "-c", "set -euo pipefail\nsrc=$1\n"+ours+"\n"+
		`repo_files() { printf '%s\n' .local/bin/beam; }`+"\n"+
		installerFunction(t, "link_dirs")+"\n"+installerFunction(t, "prune")+"\nprune stale",
		"test", src)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prune: %s (%v)", out, err)
	}
	if _, err := os.Lstat(filepath.Join(share, "tvcommon.py")); !os.IsNotExist(err) {
		t.Errorf("stale link remains: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(share, "foreign")); err != nil || target != filepath.Join(sibling, "beam") {
		t.Errorf("foreign link: %q (%v)", target, err)
	}
}

func installerFunction(t *testing.T, name string) string {
	t.Helper()
	file, err := os.ReadFile("../../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(file), name+"() {")
	if !ok {
		t.Fatalf("installer has no %s function", name)
	}
	body, _, ok := strings.Cut(rest, "\n}\n")
	if !ok {
		t.Fatalf("cannot read %s function", name)
	}
	return name + "() {" + body + "\n}\n"
}
