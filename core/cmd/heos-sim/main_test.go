//go:build linux || darwin

package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/heos"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// The test binary runs main itself when asked to: heos-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("HEOS_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "HEOS_SIM_RUN_MAIN=1")
	return cmd
}

// Its options and its first line are the Python simulator's, which
// the test harness used to wait for: free ports by default, which the line says.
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
	m := regexp.MustCompile(`^HEOS simulator on 127\.0\.0\.1: CLI (\d+), /_sim/ (\d+)\n$`).FindStringSubmatch(line)
	if m == nil || m[1] == "1255" || m[2] == "1256" || m[1] == m[2] {
		t.Fatalf("first line %q", line)
	}
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+m[1], 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, "heos://player/get_volume?pid=-1234\r\n")
	answer, _ := bufio.NewReader(c).ReadString('\n')
	c.Close()
	if !strings.Contains(answer, `"message": "pid=-1234&level=30"`) {
		t.Errorf("%q", answer)
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%s/_sim/state", m[2]))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"calls": ["heos://player/get_volume?pid=-1234"]`) {
		t.Errorf("%s", b)
	}
	cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGTERM: %v", err)
	}
}

// Ports given, on an address of its own.
func TestPorts(t *testing.T) {
	simtest.Alone(t)
	s, err := heos.Start(heos.Options{}) // for an address whose ports are free
	if err != nil {
		t.Fatal(err)
	}
	host := s.Host()
	s.Close()
	cmd := command("--host", host, "--port", "1255", "--sim-port=1256")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	if want := "HEOS simulator on " + host + ": CLI 1255, /_sim/ 1256\n"; line != want {
		t.Errorf("first line %q, want %q", line, want)
	}
	cmd.Process.Signal(syscall.SIGINT)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGINT: %v", err)
	}
}

func TestRefuses(t *testing.T) {
	for _, args := range [][]string{{"--host", "192.0.2.40"}, {"--host", "localhost"}, {"--port", "-1"}, {"--sim-port", "70000"},
		{"--port", "x"}, {"--no-such"}} {
		if out, err := command(args...).CombinedOutput(); err == nil || len(out) == 0 {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
}
