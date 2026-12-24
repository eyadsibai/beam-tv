package ci

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// A real checkout must use its tracked inventory. A broken index or unavailable
// git must fail the check, rather than silently falling back to a filesystem
// scan. Nix's cleaned package source has no .git and can be walked directly.
func noPythonPaths(root string) ([]string, error) {
	_, err := os.Lstat(filepath.Join(root, ".git"))
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		data, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("tracked repository inventory: %w", err)
		}
		if len(data) == 0 || data[len(data)-1] != 0 {
			return nil, errors.New("tracked repository inventory is empty or incomplete")
		}
		return strings.Split(string(data[:len(data)-1]), "\x00"), nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	var paths []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		paths = append(paths, filepath.ToSlash(rel))
		return nil
	})
	return paths, err
}

func pythonPathProblems(paths []string) []string {
	var problems []string
	for _, path := range paths {
		if strings.HasSuffix(strings.ToLower(path), ".py.lock") {
			problems = append(problems, path)
			continue
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".py", ".pyw", ".pyi", ".pyc", ".pyo":
			problems = append(problems, path)
			continue
		}
		switch path {
		case "requirements-dev.txt", "requirements.txt", "ruff.toml", "pyproject.toml", "uv.lock", ".python-version", ".github/stage-test-simulators.sh":
			problems = append(problems, path)
		}
	}
	return problems
}

// Check only the active workflow, package, and entry point sources below, not
// historical documentation, archived protocol records or compatibility data.
// Match command/dependency tokens (including quoted package names), and the
// retired tooling paths. Package release dependency discovery from a selected
// historical tag is still allowed; it must not install Python unconditionally.
// Plain unset and env -u continuation arguments scrub legacy variables
// before a child starts. Do not exempt compound commands or assignments.
var envUnsetOnly = regexp.MustCompile(`^(?:unset(?:[[:blank:]]+[A-Z_][A-Z_0-9]*)+|(?:-u[[:blank:]]+[A-Z_][A-Z_0-9]*[[:blank:]]*)+)$`)

// Shell operators can abut commands, and env -S accepts an attached argument.
var oldPythonToken = regexp.MustCompile(`(?:^|[[:space:]"'=(:/\[,.!;&|<>])(?:-S)?` +
	`(?:python(?:[0-9]+(?:\.[0-9]+)?)?(?:Packages\.[A-Za-z0-9_.+-]+|[-_][A-Za-z0-9_.+-]+)?` +
	`|pypy[0-9]*|uvx?|pytest(?:[-_][A-Za-z0-9_.+-]+)?|py\.test|ruff|pip(?:[0-9]+(?:\.[0-9]+)?|x|env)?|virtualenv|poetry)` +
	`(?:[[:space:]"';&|)\],:=<>]|$)`)

func pythonSourceProblems(source string) []int {
	var lines []int
	for i, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(line)
		// Heredocs can generate executable scripts, so interior shebangs
		// are command sources too. Ordinary comments remain ignored.
		if line == "" || (strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#!")) {
			continue
		}
		if oldPythonToken.MatchString(line) || strings.Contains(line, "astral-sh/setup-uv") ||
			strings.Contains(line, "actions/setup-python") ||
			strings.Contains(line, "requirements-dev.txt") || strings.Contains(line, "test-shards.py") ||
			strings.Contains(line, "shellcheck-py") || strings.Contains(line, "stage-test-simulators.sh") ||
			((strings.Contains(line, "RIMOKON_PYTHON_SIM") || strings.Contains(line, "RIMOKON_SIM_DIR")) && !envUnsetOnly.MatchString(line)) {
			lines = append(lines, i+1)
		}
	}
	return lines
}

// Select active source from the tracked inventory, including new workflows,
// helpers and recipes. Files with shebangs elsewhere are checked separately.
// Historical prose and protocol data are not command sources.
func pythonSourcePath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".sh", ".bash", ".zsh", ".fish", ".ksh", ".nix":
		return true
	case ".yml", ".yaml":
		return (strings.HasPrefix(path, ".github/") && !strings.HasPrefix(path, ".github/ISSUE_TEMPLATE/")) || strings.HasPrefix(path, "packaging/")
	case ".rb", ".install":
		return strings.HasPrefix(path, "packaging/")
	}
	switch filepath.Base(path) {
	case "PKGBUILD", "Makefile", "Dockerfile":
		return true
	}
	if ext != "" {
		return false
	}
	return strings.HasPrefix(path, ".github/") || strings.HasPrefix(path, "scripts/") ||
		strings.HasPrefix(path, "packaging/") || strings.HasPrefix(path, ".local/bin/") ||
		strings.HasPrefix(path, ".local/share/bash-completion/completions/") || strings.HasPrefix(path, ".local/share/zsh/site-functions/") ||
		(strings.HasPrefix(path, "tests/") && !strings.HasPrefix(path, "tests/fixtures/") && !strings.Contains(path, "/testdata/"))
}

// These are the shipped native binary aliases, completion aliases and shared
// AUR install message. The tracked script targets are scanned in their own
// right. Never dereference an unexpected link to read its content.
func nativeSourceAlias(path, target string) bool {
	switch path {
	case ".local/bin/cast", ".local/bin/dlna", ".local/bin/tv-screen",
		".local/share/bash-completion/completions/rimokon", ".local/share/bash-completion/completions/cast", ".local/share/bash-completion/completions/dlna", ".local/share/bash-completion/completions/tv-screen":
		return target == "beam"
	case ".local/share/zsh/site-functions/_rimokon":
		return target == "_beam"
	case ".config/fish/completions/rimokon.fish":
		return target == "beam.fish"
	case "packaging/aur/beam-tv/beam-tv.install", "packaging/aur/beam-tv-bin/beam-tv.install":
		return target == "../beam-tv.install"
	case "packaging/aur/rimokon/rimokon.install", "packaging/aur/rimokon-bin/rimokon.install":
		return target == "../rimokon.install"
	}
	return false
}

// A native package build can leave an executable in an extracted source
// archive. Only an actual script's shebang makes an otherwise unselected
// file a command source, regardless of permission bits: a shell can read
// non-executable scripts. Do not treat native binary strings as code.
func sourceHasShebang(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var header [2]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, err
	}
	return n == len(header) && header == [2]byte{'#', '!'}, nil
}

func pythonTrackedSourceProblems(root string, paths []string) ([]string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	// Nix's wrapper check creates this one untracked artifact link in its
	// cleaned source archive. A real checkout's tracked inventory must never
	// contain that link, and the archive exception is bound to the exact
	// packaged artifact selected by checkPhase.
	generatedArtifact := ""
	if _, err := os.Lstat(filepath.Join(realRoot, ".git")); os.IsNotExist(err) {
		artifact := os.Getenv("RIMOKON_BIN")
		if strings.HasPrefix(artifact, "/nix/store/") && strings.HasSuffix(artifact, "/bin/beam") && filepath.Clean(artifact) == artifact {
			generatedArtifact = artifact
		}
	} else if err != nil {
		return nil, err
	}
	var problems []string
	for _, path := range paths {
		full := filepath.Join(realRoot, filepath.FromSlash(path))
		info, err := os.Lstat(full)
		if err != nil {
			return nil, fmt.Errorf("tracked source %s: %w", path, err)
		}
		active := pythonSourcePath(path)
		if info.Mode()&os.ModeSymlink != 0 {
			if active {
				target, err := os.Readlink(full)
				if err != nil {
					return nil, err
				}
				generated := path == ".local/bin/beam" && generatedArtifact != "" && target == generatedArtifact
				if !nativeSourceAlias(path, target) && !generated {
					problems = append(problems, path+" has an unexpected active source symlink")
				}
			}
			continue
		}
		if !info.Mode().IsRegular() {
			if active {
				problems = append(problems, path+" has an unexpected active source file type")
			}
			continue
		}
		resolved, err := filepath.EvalSymlinks(full)
		if err != nil || resolved != full {
			return nil, fmt.Errorf("cannot read tracked source %s through a symlink", path)
		}
		if !active {
			script, err := sourceHasShebang(full)
			if err != nil {
				return nil, err
			}
			if !script {
				continue
			}
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		source := string(data)
		// The former screen implementation is a frozen differential fixture.
		// Its Python commands run only against native test stand-ins. Keep its
		// shell shebang checked, while leaving the recorded body unchanged.
		if path == "tests/fixtures/screen/tv-screen-0.7.bash" &&
			fmt.Sprintf("%x", sha256.Sum256(data)) == "3c15bf961c0e952c8422b7c0cdfd28d7126f2de22d4dbf8606964482ebf45a4c" {
			source, _, _ = strings.Cut(source, "\n")
		}
		if lines := pythonSourceProblems(source); len(lines) != 0 {
			problems = append(problems, fmt.Sprintf("%s has retired Python commands or dependencies on lines %v", path, lines))
		}
	}
	return problems, nil
}

func TestRepositoryHasNoPython(t *testing.T) {
	root := packagingRoot(t)
	paths, err := noPythonPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(paths, "core/go.mod") {
		t.Fatal("repository inventory must include core/go.mod")
	}
	if found := pythonPathProblems(paths); len(found) != 0 {
		t.Errorf("retired Python paths remain: %v", found)
	}
	problems, err := pythonTrackedSourceProblems(root, paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
	// These are explicit former ordinary harness mechanisms, not a search
	// through Go compatibility tests for historical Python vocabulary.
	for _, check := range []struct{ path, token string }{
		{"core/internal/contract/home.go", `"python3"`},
		{"core/internal/contract/home.go", `"PYTHONDONTWRITEBYTECODE"`},
		{"core/internal/sim/simtest/simtest.go", "RIMOKON_PYTHON_SIM"},
		{"core/internal/sim/cast/parity_test.go", "RIMOKON_PYTHON_CAST_SIM"},
		{"core/internal/dlna/dlna_test.go", "RIMOKON_TEST_MIME_ORACLE"},
	} {
		if strings.Contains(packagingRead(t, filepath.Join(root, check.path)), check.token) {
			t.Errorf("%s retains retired interpreter mechanism %q", check.path, check.token)
		}
	}
}

func TestNoPythonGuardFixtures(t *testing.T) {
	t.Run("paths", func(t *testing.T) {
		paths := []string{"core/go.mod", "tests/frozen/python-words.json", "docs/history.md", "demo.PY", "old/tool.pyw", ".github/test-shards.py", "ruff.toml", "uv.lock", "requirements-dev.txt", ".github/stage-test-simulators.sh", "demo.py.lock"}
		if got := pythonPathProblems(paths); !slices.Equal(got, paths[3:]) {
			t.Errorf("forbidden paths = %v, want %v", got, paths[3:])
		}
	})
	t.Run("active sources", func(t *testing.T) {
		source := `# old Python examples: uvx ruff and python3
run: go test ./...
run: python3 -B -m unittest discover -s tests
- uses: astral-sh/setup-uv@v6
checkdepends=('python' 'jq')
nativeCheckInputs = [ python3 jq ];
run: uvx ruff check tests
run: test ! -e "$home/.local/share/beam/chromecast.py"
optdepends=('yt-dlp: optional extractor' 'soco-cli: optional speaker tool')
run: sh .github/stage-test-simulators.sh "$RIMOKON_SIM_DIR"
run: pacman -S --needed -- "${deps[@]}"
run: test -n "$RIMOKON_PYTHON_SIM"
unset RIMOKON_TEST_ONE_LOOPBACK RIMOKON_SIM_DIR RIMOKON_PYTHON_SIM
unset RIMOKON_SIM_DIR; export RIMOKON_PYTHON_SIM=1
-u RIMOKON_E2E_REAL_TEST_SIM -u RIMOKON_TEST_ONE_LOOPBACK -u RIMOKON_SIM_DIR
-u RIMOKON_SIM_DIR; export RIMOKON_SIM_DIR=/tmp/staged
`
		if got, want := pythonSourceProblems(source), []int{3, 4, 5, 6, 7, 10, 12, 14, 16}; !slices.Equal(got, want) {
			t.Errorf("source lines = %v, want %v", got, want)
		}
	})
	t.Run("ordinary Python tokens", func(t *testing.T) {
		for _, source := range []string{
			"nativeCheckInputs=[ python3Packages.pytest ];",
			"nativeCheckInputs=[pkgs.python312];",
			"nativeCheckInputs=[ pkgs.python311Packages.setuptools ];",
			"pacman -S python-pytest",
			".github/apt-install.sh python3-pip",
			"pip3 install pytest-cov",
			"pip3.12 install some-tool",
			"pip install some-tool",
			"pipx install some-tool",
			"pypy3 old-script",
			"uses: actions/setup-python@v5",
			"#!/usr/bin/env -S python3 -I",
			"#!/usr/bin/env -Spython3 -I",
			"#!/usr/bin/env -i -Spython3",
			"#!/usr/bin/python3.12",
			"run: true; python3 -V",
			"run: true;python3 -V",
			"run: true&&python3 -V",
			"run: false||python3 -V",
			"run: echo hello|python3 -V",
			"run: true&python3 -V",
		} {
			if got := pythonSourceProblems(source); !slices.Equal(got, []int{1}) {
				t.Errorf("Python token not detected in %q: %v", source, got)
			}
		}
		for _, source := range []string{
			"set -euo pipefail",
			"# use python only in the archived oracle",
			"test ! -e $home/.local/share/beam/chromecast.py",
			"run: true;python3ish -V",
			"#!/usr/bin/env -Sbash",
			"optdepends=('yt-dlp: optional extractor' 'soco-cli: optional speaker')",
			`pacman -S --needed -- "${deps[@]}"`,
		} {
			if got := pythonSourceProblems(source); len(got) != 0 {
				t.Errorf("native source incorrectly rejected in %q: %v", source, got)
			}
		}
	})
	t.Run("tracked active sources", func(t *testing.T) {
		root, home := t.TempDir(), t.TempDir()
		ciWorkflowGit(t, home, root, "init", "-q", "-b", "main")
		fixture := "tests/fixtures/screen/tv-screen-0.7.bash"
		frozen := packagingRead(t, filepath.Join(packagingRoot(t), fixture))
		for _, tc := range []struct {
			path, contents string
			mode           os.FileMode
		}{
			{".github/workflows/pages.yml", "run: pipx install tool\n", 0600},
			{".github/workflows/no-space.yml", "run: true;python3 -V\n", 0600},
			{".github/workflows/plugin-mirror.yml", "uses: actions/setup-python@v5\n", 0600},
			{".github/workflows/macos-nightly-notice.yml", "run: python3 old-script\n", 0600},
			{".github/workflows/new.yaml", "run: python312 old-script\n", 0600},
			{".github/workflows/generated-helper.yml", "run: |\n  cat > helper <<'EOF'\n  #!/usr/bin/env python3\n  print('hello')\n  EOF\n  chmod +x helper\n  ./helper\n", 0600},
			{".github/actions/new/action.yml", "run: pip install tool\n", 0600},
			{".github/new-helper", "python3 old-script\n", 0600},
			{"packaging/aur/check-files.sh", "pacman -S python-pytest\n", 0600},
			{"packaging/aur/install-files.sh", "python3 old-script\n", 0600},
			{"packaging/aur/beam-tv.install", "# native install\n", 0600},
			{"nix/new.nix", "nativeCheckInputs=[pkgs.python3Packages.pytest];\n", 0600},
			{"scripts/generated-helper", "#!/bin/sh\ncat > helper <<'EOF'\n#!/usr/bin/python3\nprint('hello')\nEOF\nchmod +x helper\n./helper\n", 0700},
			{"tests/new-helper", "pip3 install tool\n", 0600},
			{"tools/extensionless", "#!/usr/bin/env -S python3 -I\n", 0700},
			{"tools/attached-env", "#!/usr/bin/env -Spython3\n", 0700},
			{"tools/nonexec", "#!/bin/sh\npython3 old-script\n", 0600},
			{"docs/history.md", "run: python3 old-script\n", 0600},
			{"tests/frozen/python-words.json", "run: python3 old-script\n", 0600},
			{fixture, frozen, 0700},
		} {
			full := filepath.Join(root, tc.path)
			if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(tc.contents), tc.mode); err != nil {
				t.Fatal(err)
			}
		}
		alias := "packaging/aur/beam-tv/beam-tv.install"
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, alias)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../beam-tv.install", filepath.Join(root, alias)); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(home, "outside.sh")
		if err := os.WriteFile(outside, []byte("python3 old-script\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, ".github/unexpected.sh")); err != nil {
			t.Fatal(err)
		}
		ciWorkflowGit(t, home, root, "add", ".")
		if err := os.WriteFile(filepath.Join(root, ".github/workflows/untracked.yml"), []byte("run: python3 old-script\n"), 0600); err != nil {
			t.Fatal(err)
		}
		paths, err := noPythonPaths(root)
		if err != nil {
			t.Fatal(err)
		}
		problems, err := pythonTrackedSourceProblems(root, paths)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, problem := range problems {
			path, _, _ := strings.Cut(problem, " has ")
			got = append(got, path)
		}
		want := []string{
			".github/actions/new/action.yml", ".github/new-helper", ".github/unexpected.sh",
			".github/workflows/generated-helper.yml", ".github/workflows/macos-nightly-notice.yml", ".github/workflows/new.yaml", ".github/workflows/no-space.yml", ".github/workflows/pages.yml", ".github/workflows/plugin-mirror.yml",
			"nix/new.nix", "packaging/aur/check-files.sh", "packaging/aur/install-files.sh", "scripts/generated-helper", "tests/new-helper", "tools/attached-env", "tools/extensionless", "tools/nonexec",
		}
		if !slices.Equal(got, want) || !slices.Contains(problems, ".github/unexpected.sh has an unexpected active source symlink") {
			t.Errorf("active source problems = %v, want paths %v and a symlink refusal", problems, want)
		}
		for _, path := range []string{".github/workflows/generated-helper.yml", "scripts/generated-helper"} {
			if !slices.Contains(problems, path+" has retired Python commands or dependencies on lines [3]") {
				t.Errorf("generated helper's Python shebang was not detected: %s, %v", path, problems)
			}
		}
		if !slices.Contains(problems, "tools/nonexec has retired Python commands or dependencies on lines [2]") {
			t.Errorf("non-executable script's Python command was not detected: %v", problems)
		}
		if err := os.WriteFile(filepath.Join(root, fixture), []byte(frozen+"\npython3 new-script\n"), 0700); err != nil {
			t.Fatal(err)
		}
		changed, err := pythonTrackedSourceProblems(root, []string{fixture})
		if err != nil || len(changed) != 1 || !strings.Contains(changed[0], "retired Python commands") {
			t.Errorf("altered frozen script = %v, %v", changed, err)
		}
	})
	t.Run("untrusted ancestor symlink", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "helper.sh"), []byte("python3 outside\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "scripts")); err != nil {
			t.Fatal(err)
		}
		if problems, err := pythonTrackedSourceProblems(root, []string{"scripts/helper.sh"}); err == nil || len(problems) != 0 {
			t.Errorf("ancestor symlink was read: %v, %v", problems, err)
		}
	})
	t.Run("tracked not untracked", func(t *testing.T) {
		root, home := t.TempDir(), t.TempDir()
		ciWorkflowGit(t, home, root, "init", "-q", "-b", "main")
		for _, name := range []string{"native.go", "tracked.py", "scratch.py"} {
			if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		ciWorkflowGit(t, home, root, "add", "native.go", "tracked.py")
		paths, err := noPythonPaths(root)
		if err != nil || !slices.Equal(pythonPathProblems(paths), []string{"tracked.py"}) || slices.Contains(paths, "scratch.py") {
			t.Fatalf("tracked inventory %v: %v", paths, err)
		}
	})
	t.Run("broken Git inventory", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: missing-index\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := noPythonPaths(root); err == nil {
			t.Fatal("broken checkout inventory silently fell back to a filesystem walk")
		}
	})
	t.Run("Nix source fallback", func(t *testing.T) {
		root := t.TempDir()
		for _, name := range []string{"fixture.json", "reintroduced.py"} {
			if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		paths, err := noPythonPaths(root)
		if err != nil || !slices.Equal(pythonPathProblems(paths), []string{"reintroduced.py"}) {
			t.Fatalf("fallback inventory %v: %v", paths, err)
		}
	})
	t.Run("generated Nix package alias", func(t *testing.T) {
		root := t.TempDir()
		path := ".local/bin/beam"
		artifact := "/nix/store/fixture-native-package/bin/beam"
		t.Setenv("RIMOKON_BIN", artifact)
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(artifact, filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
		paths, err := noPythonPaths(root)
		if err != nil || !slices.Equal(paths, []string{path}) {
			t.Fatalf("archive artifact inventory %v: %v", paths, err)
		}
		if problems, err := pythonTrackedSourceProblems(root, paths); err != nil || len(problems) != 0 {
			t.Errorf("generated archive artifact alias was rejected: %v, %v", problems, err)
		}
		t.Setenv("RIMOKON_BIN", "/nix/store/other-native-package/bin/beam")
		if problems, err := pythonTrackedSourceProblems(root, paths); err != nil || len(problems) != 1 {
			t.Errorf("different archive artifact alias was accepted: %v, %v", problems, err)
		}
		t.Setenv("RIMOKON_BIN", artifact)
		if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: fixture\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if problems, err := pythonTrackedSourceProblems(root, []string{path}); err != nil || len(problems) != 1 {
			t.Errorf("checked-in artifact alias was accepted: %v, %v", problems, err)
		}
	})
	t.Run("generated native package executable", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "core"), 0700); err != nil {
			t.Fatal(err)
		}
		// AUR builds core/beam in its extracted source archive before the Go
		// checks. Executable bytes can contain historical diagnostic strings.
		if err := os.WriteFile(filepath.Join(root, "core/beam"), []byte("\x7fELF\x00\npython3 old diagnostic\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "new-helper"), []byte("#!/usr/bin/env python3\n"), 0700); err != nil {
			t.Fatal(err)
		}
		paths, err := noPythonPaths(root)
		if err != nil {
			t.Fatal(err)
		}
		problems, err := pythonTrackedSourceProblems(root, paths)
		want := []string{"new-helper has retired Python commands or dependencies on lines [1]"}
		if err != nil || !slices.Equal(problems, want) {
			t.Errorf("native artifact and executable script scan = %v, %v, want %v", problems, err, want)
		}
	})
}
