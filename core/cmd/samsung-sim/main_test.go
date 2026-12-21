//go:build linux || darwin

package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// The test binary runs main itself when asked to: samsung-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("SAMSUNG_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "SAMSUNG_SIM_RUN_MAIN=1")
	return cmd
}

// Its options and its first line preserve the retired Python simulator's startup contract.
func TestAsThePythonOne(t *testing.T) {
	simtest.Alone(t)
	s, err := samsung.Start(samsung.Options{}) // for an address whose ports are free
	if err != nil {
		t.Fatal(err)
	}
	host := s.Host()
	s.Close()
	cmd := command("--host", host, "--mac=02:00:00:00:00:99", "--pairing", "deny", "--no-token", "--name", "Den", "--model", "X1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	if want := fmt.Sprintf("Samsung Tizen simulator on %s: remote API 8001/8002, DLNA 9197, SSDP; state on :9197/_sim/state\n", host); line != want {
		t.Errorf("first line %q, want %q", line, want)
	}
	for path, wants := range map[string][]string{
		":9197/_sim/state": {`"pairing": "deny"`, `"issue_token": false`, `"mac": "02:00:00:00:00:99"`},
		":8001/api/v2/":    {`"name": "Den"`, `"modelName": "X1"`},
	} {
		resp, err := http.Get("http://" + host + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s: no %s in %s", path, want, b)
			}
		}
	}
	cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Errorf("after SIGTERM: %v", err)
	}
}

func TestRefuses(t *testing.T) {
	for _, args := range [][]string{{"--host", "192.0.2.30"}, {"--pairing", "later"}, {"--no-such"}} {
		if out, err := command(args...).CombinedOutput(); err == nil || len(out) == 0 {
			t.Errorf("%v: %v %s", args, err, out)
		}
	}
	if runtime.GOOS == "linux" {
		out, err := command("--host", "192.0.2.30", "--join", "127.0.0.1").CombinedOutput() // not this machine's
		if err == nil || strings.Contains(string(out), "loopback") {
			t.Errorf("--join: %v %s", err, out)
		}
	}
}
