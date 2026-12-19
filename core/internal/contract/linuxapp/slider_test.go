//go:build linux || darwin

package linuxapp

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestReviewSliderKeepsReleasedValueUntilReport(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("BEAM_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatal("the Linux app job requires Node for QML handler checks")
		}
		t.Skip("needs node")
	}
	src := readSource(t, "apps", "linux", "Beam", "LevelSlider.qml")
	_, release, ok := strings.Cut(src, "onReleased: function(mouse) {")
	if !ok {
		t.Fatal("missing release handler")
	}
	release, _, ok = strings.Cut(release, "\n    }")
	if !ok {
		t.Fatal("missing end of release handler")
	}
	// Execute the actual QML JavaScript body against a backing value that still
	// reports the pre-seek position. No synthetic mouse event or timer race.
	script := `const Qt={LeftButton:1};
let released;
const root={dragging:true, liveValue:43, value:9, released(v){released=v;}};
(function(mouse){` + release + `})({button:1});
if (root.dragging || released!==43 || root.liveValue!==43) throw Error(JSON.stringify({root,released}));`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = []string{"HOME=" + t.TempDir(), "BEAM_NO_DISCOVERY=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("released value snapped back before its report: %v\n%s", err, out)
	}
	for _, snippet := range []string{`onValueChanged: if (!dragging) liveValue = value`, `onCanceled: {`, `root.liveValue = root.value`} {
		if !strings.Contains(src, snippet) {
			t.Errorf("slider still needs report/cancel handling: %q", snippet)
		}
	}
}
