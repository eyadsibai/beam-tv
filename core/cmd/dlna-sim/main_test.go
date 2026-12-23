//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

func TestMain(m *testing.M) {
	if os.Getenv("DLNA_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	os.Exit(m.Run())
}

func command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Env = append(os.Environ(), "DLNA_SIM_RUN_MAIN=1")
	return cmd
}

func TestReadyLineAndShutdown(t *testing.T) {
	simtest.Turn(t)
	for _, test := range []struct {
		name string
		args []string
		sig  os.Signal
	}{
		{"DLNA TV", nil, syscall.SIGINT},
		{"", []string{"--host", "", "--name", ""}, syscall.SIGTERM},
		{"Theatre & <TV>", []string{"--host", "", "--name", "Theatre & <TV>"}, syscall.SIGTERM},
	} {
		cmd := command(t, test.args...)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(simtest.StopIfRunning(cmd))
		ready := make(chan string, 1)
		go func() { line, _ := bufio.NewReader(out).ReadString('\n'); ready <- line }()
		var line string
		select {
		case line = <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("no readiness line")
		}
		m := regexp.MustCompile(`^DLNA renderer simulator on (127\.[0-9.]+): HTTP (\d+), SSDP 1900; state on :(\d+)/_sim/state\n$`).FindStringSubmatch(line)
		if m == nil || m[2] != m[3] || m[2] == "1900" || (len(test.args) == 0 && m[1] != "127.0.0.1") {
			t.Fatalf("invalid readiness line %q", line)
		}
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
		resp, err := client.Get("http://" + net.JoinHostPort(m[1], m[2]) + "/_sim/state")
		if err != nil {
			t.Fatal(err)
		}
		var state dlna.State
		err = json.NewDecoder(resp.Body).Decode(&state)
		resp.Body.Close()
		client.CloseIdleConnections()
		if err != nil || resp.StatusCode != 200 || state.Name != test.name {
			t.Fatalf("state: %v %d %+v", err, resp.StatusCode, state)
		}
		if err := cmd.Process.Signal(test.sig); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		next, err := net.ListenPacket("udp4", net.JoinHostPort(m[1], "1900"))
		if err != nil {
			t.Fatal("SSDP listener survived shutdown:", err)
		}
		next.Close()
	}
}

func TestRefuses(t *testing.T) {
	for _, test := range []struct {
		args []string
		code int
	}{
		{[]string{"--host", "192.0.2.40"}, 1},
		{[]string{"--host", "localhost"}, 1},
		{[]string{"--unknown"}, 2},
	} {
		out, err := command(t, test.args...).CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != test.code || len(out) == 0 {
			t.Errorf("%v: %v %s", test.args, err, out)
		}
	}
}
