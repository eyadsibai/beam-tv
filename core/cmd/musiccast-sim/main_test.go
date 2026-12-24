//go:build linux || darwin

package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/musiccast"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// The test binary runs main itself when asked to: musiccast-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("MUSICCAST_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "MUSICCAST_SIM_RUN_MAIN=1")
	return cmd
}

// Its options and its first line are the Python simulator's, which
// the test harness used to wait for: a free port by default, which the line says.
func TestAsThePythonOne(t *testing.T) {
	cmd := command("--host", "127.0.0.1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	m := regexp.MustCompile(`^MusicCast simulator on 127\.0\.0\.1:(\d+)\n$`).FindStringSubmatch(line)
	if m == nil || m[1] == "80" {
		t.Fatalf("first line %q", line)
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%s/YamahaExtendedControl/v1/main/getStatus", m[1]))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"volume": 80`) {
		t.Errorf("%s", b)
	}
	cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGTERM: %v", err)
	}
}

// A port given, on an address of its own.
func TestPort(t *testing.T) {
	simtest.Alone(t)
	s, err := musiccast.Start(musiccast.Options{Port: 8080}) // for an address whose port is free
	if err != nil {
		t.Fatal(err)
	}
	host := s.Host()
	s.Close()
	cmd := command("--host", host, "--port=8080")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	if want := "MusicCast simulator on " + host + ":8080\n"; line != want {
		t.Errorf("first line %q, want %q", line, want)
	}
	cmd.Process.Signal(syscall.SIGINT)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGINT: %v", err)
	}
}

func TestRefuses(t *testing.T) {
	for _, args := range [][]string{{"--host", "192.0.2.40"}, {"--host", "localhost"}, {"--port", "-1"}, {"--port", "70000"},
		{"--port", "x"}, {"--no-such"}} {
		if out, err := command(args...).CombinedOutput(); err == nil || len(out) == 0 {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
}
