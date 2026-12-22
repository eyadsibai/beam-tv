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
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

// macos/test-shell.sh always runs this test on the hosted native Mac. Other
// Go-only Darwin builds (including Nix) do not require the Swift compiler.
func TestMacPipeVolumeSimulator(t *testing.T) {
	if os.Getenv("BEAM_MAC_SWIFT_VOLUME") != "1" {
		t.Skip("run through macos/test-shell.sh with the Swift toolchain")
	}
	h := contract.New(t).With("BEAM_TEST_NO_WOL=1")
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	speaker, err := sonos.Start(sonos.Options{Host: contract.Loopback(t, sonos.DefaultPort)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { speaker.Close() })
	h.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = %s\n[speaker.arc]\nkind = 'sonos'\nhost = %s\n", contract.TOMLString(sim.Host()), contract.TOMLString(speaker.Host())))
	h.Beam("-t", "living", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	// Hold an actual sampled status result, and the mute commands until the
	// Swift test has observed the competing volume event. Every write then
	// reaches the simulator through the installed beam.
	h.Stub("beam", `wait_for() {
  i=0
  while [ ! -f "$1" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done
  [ -f "$1" ]
}
case "$*" in
  *'status --json --target')
    if [ -f "$HOME/alternate-status" ] || [ -f "$HOME/hold-alternate-remote" ]; then
      rm -f "$HOME/alternate-status"
      "$HOME/install/bin/beam" "$@" | sed -E 's/"endpoint": "[^"]+"/"endpoint": "receiver-b:3001"/; s/"volume": [0-9]+/"volume": 88/; s/"muted": true/"muted": false/'
      exit $?
    fi
    if [ -f "$HOME/legacy-status" ]; then
      rm "$HOME/legacy-status"
      exec "$HOME/install/bin/beam" status --json
    fi
    if [ -f "$HOME/hold-reconcile" ]; then
      rm "$HOME/hold-reconcile"
      "$HOME/install/bin/beam" "$@" > "$HOME/reconcile-snapshot" || exit $?
      touch "$HOME/reconcile-sampled"
      wait_for "$HOME/release-reconcile" || exit 124
      cat "$HOME/reconcile-snapshot"
      exit $?
    fi
    if [ -f "$HOME/release-reconcile" ]; then touch "$HOME/reconcile-ran"; fi
    ;;
  '-t =living mute')
    if [ -f "$HOME/fail-old-mute" ]; then
      rm "$HOME/fail-old-mute"
      touch "$HOME/old-mute-waiting"
      wait_for "$HOME/release-old-mute" || exit 124
      echo "old mute failed" >&2
      exit 1
    fi
    ;;
  '-t =living unmute')
    if [ -f "$HOME/hold-selection-unmute" ]; then
      rm "$HOME/hold-selection-unmute"
      touch "$HOME/selection-unmute-waiting"
      wait_for "$HOME/release-selection-unmute" || exit 124
    fi
    if [ -f "$HOME/watch-new-unmute" ]; then
      rm "$HOME/watch-new-unmute"
      "$HOME/install/bin/beam" "$@" || exit $?
      touch "$HOME/new-unmute-done"
      exit 0
    fi
    ;;
esac
if [ "$*" = 'status --json --target' ] && [ -f "$HOME/hold-status" ]; then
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
	await("ALTERNATE_MENU")
	h.File("alternate-status", "ready", 0o600)
	h.File("alternate-menu-ready", "ready", 0o600)
	await("ALTERNATE_MENU_SAMPLED")
	sim.Set(map[string]any{"volume": 52})
	await("ALTERNATE_MENU_REJECTED")
	await("ALTERNATE_REMOTE")
	h.File("hold-alternate-remote", "hold", 0o600)
	h.File("alternate-remote-ready", "ready", 0o600)
	await("ALTERNATE_REMOTE_SAMPLED")
	sim.Set(map[string]any{"volume": 53})
	await("ALTERNATE_REMOTE_REJECTED")
	await("MISMATCH_WRITES")
	// Keep the mismatch in force long enough for a planted unconditional key,
	// click, text write or queued pointer flush to reach the old receiver.
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		state := lgSim.State()
		if len(state.Keys) != 0 || len(state.Pointer) != 0 || state.Text != "" {
			t.Fatal("an unverified pipe received controls")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.Remove(h.Path("hold-alternate-remote")); err != nil {
		t.Fatal(err)
	}
	h.File("match-ready", "ready", 0o600)
	await("MATCHED_KEY")
	h.Until("matched key to reach the simulator", func() bool { return len(lgSim.State().Keys) == 1 && lgSim.State().Keys[0] == "UP" })
	await("PARTIAL_STATUS")
	sim.Set(map[string]any{"errors": map[string]any{"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 denied"}})
	h.File("partial-ready", "ready", 0o600)
	await("PARTIAL_SAMPLED")
	sim.Set(map[string]any{"volume": 54})
	await("REBOUND")
	sim.Set(map[string]any{"errors": map[string]any{}})
	h.Until("the re-bound volume subscription", func() bool { return lgSim.Subscribed("ssap://audio/getVolume") })
	await("SELECTION_UNMUTE")
	h.File("hold-selection-unmute", "hold", 0o600)
	h.File("selection-ready", "ready", 0o600)
	awaitFile("selection-unmute-waiting")
	await("SELECTION_RESTORED")
	h.File("release-selection-unmute", "release", 0o600)
	await("OLD_MUTE")
	h.File("fail-old-mute", "fail", 0o600)
	h.File("watch-new-unmute", "watch", 0o600)
	h.File("old-mute-ready", "ready", 0o600)
	awaitFile("old-mute-waiting")
	h.File("old-mute-held", "held", 0o600)
	awaitFile("new-unmute-done")
	h.File("release-old-mute", "release", 0o600)
	await("RECONCILE")
	h.File("hold-reconcile", "hold", 0o600)
	h.File("reconcile-ready", "ready", 0o600)
	awaitFile("reconcile-sampled")
	await("RECONCILE_WRITTEN")
	h.File("release-reconcile", "release", 0o600)
	await("LEGACY")
	h.File("legacy-status", "ready", 0o600)
	h.File("legacy-ready", "ready", 0o600)
	result := p.Wait()
	if result.Code != 0 || !strings.Contains(result.Out, "PASS volume and mute from pipe") {
		t.Fatalf("Mac volume pipe: exit %d\n%s\n%s", result.Code, result.Out, result.Err)
	}
	state := lgSim.State()
	if len(state.Keys) != 1 || state.Keys[0] != "UP" || len(state.Pointer) != 0 || state.Text != "" {
		t.Fatal("an unverified command was replayed after matching the receiver")
	}

}
