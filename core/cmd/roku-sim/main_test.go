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

	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// The test binary runs main itself when asked to: roku-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("ROKU_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "ROKU_SIM_RUN_MAIN=1")
	return cmd
}

// Its options and its first line preserve the retired Python simulator's startup contract.
// With free ports, the line says which.
func TestAsThePythonOne(t *testing.T) {
	cmd := command("--host", "127.0.0.1", "--port", "0", "--ssdp-port=0", "--kind", "stick", "--control", "limited")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	m := regexp.MustCompile(`^Roku simulator \(stick\) on 127\.0\.0\.1: ECP (\d+), SSDP (\d+); state on :(\d+)/_sim/state\n$`).FindStringSubmatch(line)
	if m == nil || m[1] != m[3] || m[1] == "8060" || m[2] == "1900" {
		t.Fatalf("first line %q", line)
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%s/_sim/state", m[1]))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`"kind": "stick"`, `"control": "limited"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
	cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGTERM: %v", err)
	}
}

// Its own ports by default, on an address of its own.
func TestDefaultPorts(t *testing.T) {
	simtest.Alone(t)
	s, err := roku.Start(roku.Options{}) // for an address whose ports are free
	if err != nil {
		t.Fatal(err)
	}
	host := s.Host()
	s.Close()
	cmd := command("--host", host)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	if want := "Roku simulator (tv) on " + host + ": ECP 8060, SSDP 1900; state on :8060/_sim/state\n"; line != want {
		t.Errorf("first line %q, want %q", line, want)
	}
	cmd.Process.Signal(syscall.SIGINT)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGINT: %v", err)
	}
}

func TestRefuses(t *testing.T) {
	for _, args := range [][]string{{"--host", "192.0.2.40"}, {"--kind", "box"}, {"--control", "off"}, {"--port", "-1"},
		{"--ssdp-port", "70000"}, {"--port", "x"}, {"--no-such"}} {
		if out, err := command(args...).CombinedOutput(); err == nil || len(out) == 0 {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
}

// A program a test started ends with the test, even one that failed before it stopped it.
func TestStopIfRunning(t *testing.T) {
	cmd := command("--host", "127.0.0.1", "--port", "0", "--ssdp-port", "0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(out).ReadString('\n') // it's listening
	simtest.StopIfRunning(cmd)()
	if cmd.ProcessState == nil || cmd.ProcessState.Exited() {
		t.Errorf("not killed: %v", cmd.ProcessState)
	}
	simtest.StopIfRunning(cmd)() // and once it has ended, nothing more
}
