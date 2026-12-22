//go:build darwin

package frontend

import (
	"context"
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
	h.Within(15*time.Second, "Mac pipe ready", func() bool { return strings.Contains(p.Out(), "READY\n") || p.Ended() })
	if p.Ended() {
		t.Fatalf("Mac pipe ended before simulator change: %s %s", p.Out(), p.Err())
	}
	sim.Set(map[string]any{"volume": 32, "muted": true})
	result := p.Wait()
	if result.Code != 0 || !strings.Contains(result.Out, "PASS volume and mute from pipe") {
		t.Fatalf("Mac volume pipe: exit %d\n%s\n%s", result.Code, result.Out, result.Err)
	}
}
