//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/cast"
)

func TestMain(m *testing.M) {
	if os.Getenv("CAST_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	contract.Main(m, nil)
}

func TestSimulatorCommand(t *testing.T) {
	host := contract.Loopback(t, cast.CastPort, cast.HTTPPort, cast.HTTPSPort)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "--host", host)
	cmd.Env = append(os.Environ(), "CAST_SIM_RUN_MAIN=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	lineCh := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(out).ReadString('\n'); lineCh <- line }()
	want := fmt.Sprintf("Cast simulator on %s (Cast 8009, eureka 8443 and 8008, /_sim/ on 8008)\n", host)
	select {
	case line := <-lineCh:
		if line != want {
			t.Fatalf("first line %q, want %q", line, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cast-sim did not start")
	}
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	r, err := client.Get("http://" + host + ":8008/_sim/state")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var state struct {
		Name   string
		Volume int
	}
	if err := json.NewDecoder(r.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 200 || state.Name != "Kitchen TV" || state.Volume != 30 {
		t.Errorf("cast-sim status %d, state %+v", r.StatusCode, state)
	}
	r.Body.Close()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal("stopping cast-sim:", err)
	}
}
