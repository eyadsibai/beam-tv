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
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "LG_SIM_RUN_MAIN=1")
	return cmd
}

// The explicit host, options and readiness line of the original simulator remain supported.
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

// The subprocess harness asks for a host of the simulator's own, so it can
// read the allocated loopback address only after every required port is bound.
func TestChoosesItsOwnLoopbackHost(t *testing.T) {
	simtest.Alone(t)
	count := 1
	if runtime.GOOS == "linux" {
		count = 2 // another test can start a second TV while the first is running
	}
	ports := []string{"3000", "3001", "36866", "1817"}
	started := make(map[string]*exec.Cmd, count)
	for range count {
		cmd := command("--host", "")
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(simtest.StopIfRunning(cmd))
		deadline := time.AfterFunc(15*time.Second, func() { cmd.Process.Kill() })
		line, err := bufio.NewReader(out).ReadString('\n')
		deadline.Stop()
		if err != nil {
			t.Fatalf("simulator didn't start: %v (%q)", err, line)
		}
		const suffix = ": SSAP 3000/3001, pointer socket, DIAL 36866, SSDP; state on :1817/_sim/state\n"
		rest, prefixOK := strings.CutPrefix(line, "LG webOS simulator on ")
		host, suffixOK := strings.CutSuffix(rest, suffix)
		ip := net.ParseIP(host)
		if !prefixOK || !suffixOK || ip.To4() == nil || !ip.IsLoopback() {
			t.Fatalf("unexpected simulator address or readiness: %q", line)
		}
		if started[host] != nil {
			t.Fatalf("second simulator reused %q", host)
		}
		started[host] = cmd
		for _, port := range ports {
			conn, err := net.DialTimeout("tcp4", net.JoinHostPort(host, port), time.Second)
			if err != nil {
				t.Fatalf("port %s isn't ready: %v", port, err)
			}
			conn.Close()
		}
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Get("http://" + host + ":1817/_sim/state")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), `"power": "Active"`) {
			t.Errorf("state after readiness: HTTP %d, %q, %v", resp.StatusCode, body, err)
		}
	}
	for host, cmd := range started {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("stop the ready simulator: %v", err)
		}
		deadline := time.AfterFunc(15*time.Second, func() { cmd.Process.Kill() })
		err := cmd.Wait()
		deadline.Stop()
		if err != nil {
			t.Fatalf("after SIGTERM: %v", err)
		}
		for _, port := range ports {
			listener, err := net.Listen("tcp4", net.JoinHostPort(host, port))
			if err != nil {
				t.Fatalf("port %s remained bound: %v", port, err)
			}
			listener.Close()
		}
		ssdp, err := net.ListenPacket("udp4", net.JoinHostPort(host, "1900"))
		if err != nil {
			t.Fatalf("SSDP port remained bound: %v", err)
		}
		ssdp.Close()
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
