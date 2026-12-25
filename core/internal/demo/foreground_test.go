//go:build linux || darwin

package demo

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

const foregroundTestRun = "-test.run=^TestForegroundHelper$"
const foregroundExecTestRun = "-test.run=^TestForegroundExecHelper$"

func TestForegroundHelper(t *testing.T) {
	if !slices.Contains(os.Args, foregroundTestRun) {
		t.Skip("foreground process helper")
	}
	code := runForeground(t.Context(), nil, foregroundOptions{base: "/tmp", executable: os.Args[0], entry: []string{foregroundExecTestRun}, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr})
	if code == 0 {
		if _, err := os.Lstat(filepath.Dir(os.Getenv("HOME"))); !os.IsNotExist(err) {
			t.Fatal("demo profile survived foreground exit")
		}
	}
	os.Exit(code)
}

func TestForegroundExecHelper(t *testing.T) {
	if !slices.Contains(os.Args, foregroundExecTestRun) {
		t.Skip("foreground child helper")
	}
	os.Exit(RunChild(func(ctx context.Context, tool string, args []string, input string) int {
		if demomode.Active() == nil || os.Getenv("LGTV_HOST") != "" || os.Getenv("HTTP_PROXY") != "" || os.Getenv("BEAM_NO_DISCOVERY") != "1" {
			return 40
		}
		if tool == "cast" && slices.Equal(args, []string{"daemon"}) {
			dir := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "cast")
			if err := os.Mkdir(dir, 0700); err != nil {
				return 41
			}
			l, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
			if err != nil {
				return 42
			}
			defer l.Close()
			if err := os.Chmod(l.Addr().String(), 0600); err != nil {
				return 43
			}
			go func() { <-ctx.Done(); l.Close() }()
			for {
				c, err := l.Accept()
				if err != nil {
					if ctx.Err() != nil {
						return 0
					}
					return 44
				}
				c.SetDeadline(time.Now().Add(time.Second))
				line, err := bufio.NewReader(c).ReadString('\n')
				if err == nil && strings.Contains(line, "status") {
					io.WriteString(c, "{\"ok\":true,\"state\":{\"state\":\"idle\"}}\n")
				}
				c.Close()
			}
		}
		if tool == "rimokon" && slices.Equal(args, []string{"type", "--stdin"}) {
			fmt.Println(input)
			return 0
		}
		return 45
	}))
}

func TestForegroundAllComponentsUsePrivateProfileAndCleanUp(t *testing.T) {
	sentinel := t.TempDir()
	configDir := filepath.Join(sentinel, "rimokon")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(configDir, "config.toml")
	if err := os.WriteFile(path, []byte("invalid sentinel settings"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], foregroundTestRun)
	cmd.Env = append(os.Environ(), "HOME="+sentinel, "XDG_CONFIG_HOME="+sentinel, "XDG_STATE_HOME="+sentinel, "LGTV_HOST=192.0.2.1", "HTTP_PROXY=http://192.0.2.1", "BEAM_NO_DISCOVERY=1")
	cmd.Stdin = strings.NewReader("rimokon type 'private example'\nexit\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("foreground failed: %v", err)
	}
	if !strings.Contains(string(out), "Rimokon demo") || !strings.Contains(string(out), "http://127.0.0.1:") || !strings.Contains(string(out), "private example") {
		t.Fatal("foreground did not finish the demo tour")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "invalid sentinel settings" {
		t.Fatal("foreground changed live sentinel settings")
	}
	if entries, err := os.ReadDir(sentinel); err != nil || len(entries) != 1 {
		t.Fatal("foreground wrote to caller's environment")
	}
}
