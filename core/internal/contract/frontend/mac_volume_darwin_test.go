//go:build darwin

package frontend

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

// macos/test-shell.sh always runs this test on the hosted native Mac. Other
// Go-only Darwin builds (including Nix) do not require the Swift compiler.
func TestMacPipeVolumeSimulator(t *testing.T) {
	if os.Getenv("BEAM_MAC_SWIFT_VOLUME") != "1" {
		t.Skip("run through macos/test-shell.sh with the Swift toolchain")
	}
	h := contract.New(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = %s\n", contract.TOMLString(sim.Host())))
	h.Beam("-t", "living", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	// Hold an actual sampled status result, and the mute commands until the
	// Swift test has observed the competing volume event. Every write then
	// reaches the simulator through the installed beam.
	h.Stub("beam", `wait_for() {
  i=0
  while [ ! -f "$1" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done
  [ -f "$1" ]
}
if [ "$*" = 'status --json' ] && [ -f "$HOME/hold-status" ]; then
  rm "$HOME/hold-status"
  "$HOME/install/bin/beam" "$@" > "$HOME/status-snapshot" || exit $?
  touch "$HOME/status-sampled"
  wait_for "$HOME/release-status" || exit 124
  cat "$HOME/status-snapshot"
else
  case "$*" in
    '-t =living mute'|'-t =living unmute')
      touch "$HOME/$3-waiting"
      wait_for "$HOME/release-$3" || exit 124
      ;;
  esac
  exec "$HOME/install/bin/beam" "$@"
fi`)

	compiler, err := exec.LookPath("swiftc")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-parse-as-library", "-o", h.Path("bin", "volume-pipe-test")}
	for _, file := range []string{"Shell.swift", "Pin.swift", "ActionError.swift", "SpeakerOutput.swift", "Store.swift", "RemoteSession.swift"} {
		args = append(args, contract.Repo("macos", "Sources", "Beam", file))
	}
	args = append(args, contract.Repo("macos", "Tests", "VolumePipeTests", "VolumePipeTests.swift"))
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, compiler, args...)
	cmd.Dir = h.Dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h.Dir, "TMPDIR=" + h.Path("tmp"), "BEAM_NO_DISCOVERY=1"}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Swift compilation: %v\n%s", err, output)
	}
	p := h.Program("volume-pipe-test")
	await := func(marker string) {
		t.Helper()
		h.Within(15*time.Second, "Mac pipe "+marker, func() bool { return strings.Contains("\n"+p.Out(), "\n"+marker+"\n") || p.Ended() })
		if p.Ended() {
			t.Fatalf("Mac pipe ended before %s: %s %s", marker, p.Out(), p.Err())
		}
	}
	awaitFile := func(name string) {
		t.Helper()
		h.Within(10*time.Second, name, func() bool {
			_, err := os.Stat(h.Path(name))
			return err == nil || p.Ended()
		})
		if p.Ended() {
			t.Fatalf("Mac test ended before %s: %s %s", name, p.Out(), p.Err())
		}
	}
	lgSim := sim.Simulator.(*lg.Sim)
	await("READY")
	h.Until("the pipe's initial volume subscription", func() bool { return lgSim.Subscribed("ssap://audio/getVolume") })
	sim.Set(map[string]any{"volume": 32, "muted": true})
	await("STALE_POLL")
	h.File("hold-status", "hold", 0o600)
	h.File("poll-ready", "ready", 0o600)
	awaitFile("status-sampled")
	var snapshot struct {
		TV struct {
			Volume int
			Muted  bool
		}
	}
	data, err := os.ReadFile(h.Path("status-snapshot"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.TV.Volume != 32 || !snapshot.TV.Muted {
		t.Fatalf("stale status witness didn't sample the earlier volume/mute: %+v, %v", snapshot.TV, err)
	}
	sim.Set(map[string]any{"volume": 33})
	await("POLL_SAW_PIPE")
	h.File("release-status", "release", 0o600)
	await("DIFFERENT_TARGET")
	sim.Set(map[string]any{"volume": 34})
	await("LINKED_SPEAKER")
	sim.Set(map[string]any{"volume": 35})
	await("RESTORED")
	sim.Set(map[string]any{"volume": 36, "mute_delay": 2})
	await("UNMUTE_PENDING")
	awaitFile("unmute-waiting")
	if !lgSim.State().Muted {
		t.Fatal("unmute already took effect before the pending-event witness")
	}
	sim.Set(map[string]any{"volume": 37})
	await("UNMUTE_HELD")
	h.File("release-unmute", "release", 0o600)
	await("MUTE_PENDING")
	awaitFile("mute-waiting")
	if lgSim.State().Muted {
		t.Fatal("mute already took effect before the pending-event witness")
	}
	sim.Set(map[string]any{"volume": 38})
	await("MUTE_HELD")
	h.File("release-mute", "release", 0o600)
	await("STOPPED")
	h.Until("the old volume subscription to end", func() bool { return !lgSim.Subscribed("ssap://audio/getVolume") })
	sim.Set(map[string]any{"volume": 50, "muted": false})
	h.File("stopped-event", "done", 0o600)
	await("RECONNECTED")
	h.Until("the replacement volume subscription", func() bool { return lgSim.Subscribed("ssap://audio/getVolume") })
	sim.Set(map[string]any{"volume": 51, "muted": true})
	result := p.Wait()
	if result.Code != 0 || !strings.Contains(result.Out, "PASS volume and mute from pipe") {
		t.Fatalf("Mac volume pipe: exit %d\n%s\n%s", result.Code, result.Out, result.Err)
	}
}
