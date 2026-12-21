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

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

// The test binary runs main itself when asked to: sonos-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("SONOS_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "SONOS_SIM_RUN_MAIN=1")
	return cmd
}

// state is its /_sim/state.
func state(t *testing.T, port string) string {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%s/_sim/state", port))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// Its options and its first line are the Python simulator's, which
// the test harness used to wait for: with a free port, the line says which.
func TestAsThePythonOne(t *testing.T) {
	for _, c := range []struct {
		args               []string
		name, volume, want string
	}{
		{[]string{"--name", "Kitchen", "--volume", "40"}, "Kitchen", "40", `"name": "Kitchen", "host": "127.0.0.1"`},
		{[]string{"--name=", "--volume=0"}, "", "0", `"name": "", "host": "127.0.0.1"`},
	} {
		cmd := command(append([]string{"--host", "127.0.0.1", "--port", "0"}, c.args...)...)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(simtest.StopIfRunning(cmd))
		line, _ := bufio.NewReader(out).ReadString('\n')
		m := regexp.MustCompile(`^Sonos simulator on 127\.0\.0\.1:(\d+) \((.*)\); state on :(\d+)/_sim/state\n$`).FindStringSubmatch(line)
		if m == nil || m[1] != m[3] || m[1] == "1400" || m[2] != c.name {
			t.Fatalf("first line %q", line)
		}
		st := state(t, m[1])
		for _, want := range []string{c.want, `"volume": ` + c.volume + `,`} {
			if !strings.Contains(st, want) {
				t.Errorf("no %s in %s", want, st)
			}
		}
		cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("after SIGTERM: %v", err)
		}
	}
}

// Sonos's port by default, Den at 25, on an address of its own.
func TestDefaults(t *testing.T) {
	simtest.Alone(t)
	s, err := sonos.Start(sonos.Options{}) // for an address whose port is free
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
	if want := "Sonos simulator on " + host + ":1400 (Den); state on :1400/_sim/state\n"; line != want {
		t.Errorf("first line %q, want %q", line, want)
	}
	cmd.Process.Signal(syscall.SIGINT)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGINT: %v", err)
	}
}

func TestRefuses(t *testing.T) {
	for _, args := range [][]string{{"--host", "192.0.2.40"}, {"--host", "localhost"}, {"--port", "-1"}, {"--port", "70000"},
		{"--port", "x"}, {"--volume", "101"}, {"--volume", "-1"}, {"--volume", "x"}, {"--no-such"}} {
		if out, err := command(args...).CombinedOutput(); err == nil || len(out) == 0 {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
}
