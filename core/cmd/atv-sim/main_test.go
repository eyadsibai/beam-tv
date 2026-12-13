package main

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

// The test binary runs main itself when asked to: atv-sim as a test can start it.
func TestMain(m *testing.M) {
	if os.Getenv("ATV_SIM_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// Its ready line says the name and MAC the certificate has: an empty --name= or --mac= is the
// default there, so it's the default here too.
func TestTheReadyLineSaysTheCertificatesNameAndMAC(t *testing.T) {
	for _, tc := range []struct {
		args      []string
		name, mac string
	}{
		{[]string{"--name=", "--mac="}, atvremote.DefaultName, atvremote.DefaultMAC},
		{[]string{"--name=Den", "--mac=02:00:00:00:00:99"}, "Den", "02:00:00:00:00:99"},
	} {
		cmd := exec.Command(os.Args[0], append([]string{"--stdin"}, tc.args...)...)
		cmd.Env = append(os.Environ(), "ATV_SIM_RUN_MAIN=1")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(out).ReadBytes('\n')
		in.Close() // --stdin: it stops
		cmd.Wait()
		if err != nil {
			t.Fatalf("%v: no ready line: %v", tc.args, err)
		}
		var ready struct{ Name, MAC string }
		if err := json.Unmarshal(line, &ready); err != nil {
			t.Fatalf("%v: %s: %v", tc.args, line, err)
		}
		if ready.Name != tc.name || ready.MAC != tc.mac {
			t.Errorf("%v: name %q mac %q, want %q %q", tc.args, ready.Name, ready.MAC, tc.name, tc.mac)
		}
	}
}
