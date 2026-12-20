package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/installer"
)

func TestCheckoutInstallerPrivateDispatch(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	settings := filepath.Join(root, "config", "beam", "config.toml")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte("default = [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cast", "dlna", "tv-screen", "beam-core"} {
		if handled, _ := checkoutInstaller(name, []string{installer.ProtocolFlag}); handled {
			t.Errorf("private installer intercepted %s", name)
		}
	}
	if handled, _ := checkoutInstaller("beam", []string{"help"}); handled {
		t.Error("private installer intercepted a public command")
	}
	if handled, code := checkoutInstaller("beam", []string{installer.ProtocolFlag}); !handled || code != 0 {
		t.Fatalf("protocol: %v, %d", handled, code)
	}
	if got, err := os.ReadFile(settings); err != nil || string(got) != "default = [\n" {
		t.Errorf("probe changed settings: %q (%v)", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "state")); !os.IsNotExist(err) {
		t.Errorf("probe touched the normal CLI's state: %v", err)
	}
}

func TestCheckoutInstallerInterruptExitCode(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			interrupts := make(chan os.Signal, 1)
			interrupts <- sig
			got := installerWithInterrupts(interrupts, func(ctx context.Context) int {
				select {
				case <-ctx.Done():
					return 1
				case <-time.After(200 * time.Millisecond):
					return 99
				}
			})
			if want := 128 + int(sig); got != want {
				t.Errorf("signal %v: exit %d, want %d", sig, got, want)
			}
		})
	}
	if got := installerWithInterrupts(make(chan os.Signal), func(context.Context) int { return 7 }); got != 7 {
		t.Errorf("ordinary command status: %d", got)
	}
}

func TestCheckoutInstallerIntegratedDispatch(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, source := filepath.Join(root, "home"), filepath.Join(root, "checkout")
	settings := filepath.Join(home, ".config/beam/config.toml")
	for _, dir := range []string{filepath.Dir(settings), filepath.Join(home, ".local/bin"), filepath.Join(source, ".local/bin")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(settings, []byte("default = [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	beam := filepath.Join(source, ".local/bin/beam")
	if err := os.WriteFile(beam, []byte("synthetic binary\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".local/bin/beam")
	if err := os.Symlink(beam, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("PATH", "") // the native uninstall must not need a compiler
	for _, argv := range [][]string{{"beam", installer.ProtocolFlag}, {"beam-core", "beam", installer.ProtocolFlag}} {
		if code := run(argv); code != 0 {
			t.Errorf("private protocol %v: exit %d", argv, code)
		}
	}
	if code := run([]string{"beam", installer.InstallFlag, source, root, "--uninstall"}); code != 0 {
		t.Errorf("native uninstall: exit %d", code)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("private uninstall left the owned link: %v", err)
	}
	if got, err := os.ReadFile(settings); err != nil || string(got) != "default = [\n" {
		t.Errorf("private dispatch changed settings: %q (%v)", got, err)
	}
	if _, err := os.Stat(filepath.Join(home, "state")); !os.IsNotExist(err) {
		t.Errorf("private dispatch entered the ordinary CLI: %v", err)
	}
}

// Run the native private entry and a dummy compiler in child test executables.
// This exercises actual signal.Notify/cancellation without an installer shell,
// real compiler, user settings or desktop command.
func TestCheckoutInstallerSignalHelper(t *testing.T) {
	switch os.Getenv("BEAM_INSTALLER_SIGNAL_FIXTURE") {
	case "entry":
		_, code := checkoutInstaller("beam", []string{installer.InstallFlag, os.Getenv("BEAM_FIXTURE_SOURCE"), os.Getenv("BEAM_FIXTURE_CALLER"), "--build-only"})
		os.Exit(code)
	case "compiler":
		if err := os.WriteFile(os.Getenv("BEAM_FIXTURE_STAGE"), []byte("partial\n"), 0o755); err != nil {
			os.Exit(64)
		}
		if err := os.WriteFile(os.Getenv("BEAM_FIXTURE_READY"), nil, 0o600); err != nil {
			os.Exit(65)
		}
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(os.Getenv("BEAM_FIXTURE_RELEASE")); err == nil {
				os.Exit(0)
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(66)
	}
}

func TestCheckoutInstallerSignalStopsBuild(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, tools, home := filepath.Join(root, "checkout"), filepath.Join(root, "tools"), filepath.Join(root, "home")
	for _, dir := range []string{filepath.Join(source, "core"), filepath.Join(source, ".local/bin"), tools, home} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	beam := filepath.Join(source, ".local/bin/beam")
	if err := os.WriteFile(beam, []byte("previous binary\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	quoted := "'" + strings.ReplaceAll(self, "'", "'\"'\"'") + "'"
	stub := "#!" + sh + "\nBEAM_INSTALLER_SIGNAL_FIXTURE=compiler exec " + quoted + " -test.run='^TestCheckoutInstallerSignalHelper$'\n"
	if err := os.WriteFile(filepath.Join(tools, "go"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	ready, release := filepath.Join(root, "ready"), filepath.Join(root, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestCheckoutInstallerSignalHelper$")
	cmd.Env = []string{"PATH=" + tools, "HOME=" + home, "BEAM_INSTALLER_SIGNAL_FIXTURE=entry", "BEAM_FIXTURE_SOURCE=" + source,
		"BEAM_FIXTURE_CALLER=" + root, "BEAM_FIXTURE_STAGE=" + beam + ".new", "BEAM_FIXTURE_READY=" + ready, "BEAM_FIXTURE_RELEASE=" + release}
	var out, diagnostic bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostic
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("dummy compiler did not start: %v (%s)", err, diagnostic.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("dummy compiler did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		var exited *exec.ExitError
		if !errors.As(err, &exited) || exited.ExitCode() != 143 {
			t.Fatalf("interrupted native installer: %v (%s)", err, diagnostic.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("native installer did not return after cancellation")
	}
	if data, err := os.ReadFile(beam); err != nil || string(data) != "previous binary\n" {
		t.Errorf("interruption changed binary: %q (%v)", data, err)
	}
	if _, err := os.Stat(beam + ".new"); !os.IsNotExist(err) {
		t.Errorf("interruption left partial build: %v", err)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("interruption changed HOME: %v (%v)", entries, err)
	}
}
