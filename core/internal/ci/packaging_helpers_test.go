package ci

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func packagingRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func packagingRead(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// packagingTools exposes only the local file/shell utilities these tests need.
// sudo and the package managers are deliberately absent unless a test adds its
// own stand-in. Tests never execute the installer or a package manager.
func packagingTools(t *testing.T, tools ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range tools {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

type packagingResult struct {
	code int
	out  string
	err  string
}

// runPackaging invokes only bash, with an isolated home and the caller's
// explicitly selected tools and fixture variables.
func runPackaging(t *testing.T, dir, tools string, extraEnv []string, combine bool, args ...string) packagingResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(tools, "bash"), args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append([]string{"PATH=" + tools, "HOME=" + t.TempDir(), "BEAM_NO_DISCOVERY=1"}, extraEnv...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	if combine {
		cmd.Stderr = &out
	} else {
		cmd.Stderr = &stderr
	}
	code := 0
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			t.Fatalf("bash timed out: %s\n%s", out.String(), stderr.String())
		}
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() < 0 {
			t.Fatalf("bash: %v\n%s\n%s", err, out.String(), stderr.String())
		}
		code = exit.ExitCode()
	}
	return packagingResult{code: code, out: out.String(), err: stderr.String()}
}

func packagingMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}
