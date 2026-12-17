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
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

// The test binary runs main itself when asked to: lg-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("LG_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "LG_SIM_RUN_MAIN=1")
	return cmd
}

// Its options and its first line are the Python simulator's, which the Python suites wait for.
func TestAsThePythonOne(t *testing.T) {
	simtest.Alone(t)
	s, err := lg.Start(lg.Options{}) // for an address whose ports are free
	if err != nil {
		t.Fatal(err)
	}
	host := s.Host()
	s.Close()
	cmd := command("--host", host, "--mac=02:00:00:00:00:99", "--pairing", "deny", "--dlna", "--moonlight", "--name", "Den", "--model", "X1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(simtest.StopIfRunning(cmd))
	line, _ := bufio.NewReader(out).ReadString('\n')
	if want := fmt.Sprintf("LG webOS simulator on %s: SSAP 3000/3001, pointer socket, DIAL 36866, SSDP; state on :1817/_sim/state\n", host); line != want {
		t.Errorf("first line %q, want %q", line, want)
	}
	for path, wants := range map[string][]string{
		":1817/_sim/state": {`"pairing": "deny"`, `"dlna": {"state": "NO_MEDIA_PRESENT"`, `"mac": "02:00:00:00:00:99"`},
		":1817/dmr.xml":    {`<friendlyName>Den<`, `<modelName>X1<`},
	} {
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Get("http://" + host + path)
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
	for _, args := range [][]string{{"--host", "192.0.2.30"}, {"--pairing", "later"}, {"--no-token"}} {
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
