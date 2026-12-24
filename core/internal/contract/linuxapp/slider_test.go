//go:build linux || darwin

package linuxapp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewSliderKeepsReleasedValueUntilReport(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("RIMOKON_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatal("the Linux app job requires Node for QML handler checks")
		}
		t.Skip("needs node")
	}
	src := readSource(t, "apps", "linux", "Rimokon", "LevelSlider.qml")
	_, release, ok := strings.Cut(src, "onReleased: function(mouse) {")
	if !ok {
		t.Fatal("missing release handler")
	}
	release, _, ok = strings.Cut(release, "\n    }")
	if !ok {
		t.Fatal("missing end of release handler")
	}
	functionBody := func(signature string) string {
		t.Helper()
		_, body, ok := strings.Cut(src, signature+" {")
		if !ok {
			t.Fatalf("missing %s", signature)
		}
		body, _, ok = strings.Cut(body, "\n  }")
		if !ok {
			t.Fatalf("missing end of %s", signature)
		}
		return body
	}
	// Execute the actual QML JavaScript body against a backing value that still
	// reports the pre-seek position. No synthetic mouse event or timer race.
	script := `const Qt={LeftButton:1};
let released;
const reportDeadline={running:false, restart(){this.running=true;}, stop(){this.running=false;}};
const root={dragging:true, liveValue:43, value:9, integer:true, released(v){released=v;},
  matchesReport(){` + functionBody("function matchesReport()") + `},
  releaseValue(next){` + functionBody("function releaseValue(next)") + `}};
(function(mouse){` + release + `})({button:1});
if (root.dragging || released!==43 || root.liveValue!==43 || !reportDeadline.running) throw Error(JSON.stringify({root,released}));`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = []string{"HOME=" + t.TempDir(), "BEAM_NO_DISCOVERY=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("released value snapped back before its report: %v\n%s", err, out)
	}
	for _, snippet := range []string{`onValueChanged: {`, `onCanceled: {`, `root.liveValue = root.value`} {
		if !strings.Contains(src, snippet) {
			t.Errorf("slider still needs report/cancel handling: %q", snippet)
		}
	}
}

func TestSliderReconcilesReleasedValues(t *testing.T) {
	// Use Qt 6 explicitly; a Qt 5 runner may be on PATH on the same machine.
	const runner = "/usr/lib/qt6/bin/qmltestrunner"
	if _, err := os.Stat(runner); err != nil {
		if os.Getenv("RIMOKON_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatal("the Linux app job requires Qt 6 qmltestrunner")
		}
		t.Skip("needs Qt 6 Quick Test")
	}
	home := t.TempDir()
	for name, contents := range map[string]string{
		"LevelSlider.qml": readSource(t, "apps", "linux", "Rimokon", "LevelSlider.qml"),
		"qmldir":          "singleton Style 1.0 Style.qml\n",
		// The slider uses only these style tokens. Isolate its interaction from
		// Quickshell's theme readers and system preference processes.
		"Style.qml": `pragma Singleton
import QtQuick
QtObject {
  property color foreground: "white"
  property color background: "black"
  property color accent: "orange"
  property var spacing: ({controlHeight: 28, md: 6})
  function selectedFillFor(fg, accent) { return fg }
  function space(n) { return n }
  function duration(ms) { return 0 }
}`,
		"tst_slider.qml": `import QtQuick
import QtTest
import "."
Item {
  id: panel
  width: 300; height: 100
  Component {
    id: component
    LevelSlider { width: 214; height: 40; maximum: 100; integer: true; step: 2; value: 9 }
  }
  TestCase {
    name: "ReleasedSlider"
    when: windowShown
    property var slider
    property var releasedValues
    property int seekPreview
    property int canceledCount
    function init() {
      failOnWarning(/TypeError|ReferenceError/)
      slider = createTemporaryObject(component, panel)
      verify(slider !== null)
      compare(slider.liveValue, 9)
      releasedValues = []
      seekPreview = -1
      canceledCount = 0
      slider.moved.connect(function(v) { seekPreview = v })
      slider.released.connect(function(v) { releasedValues.push(v); seekPreview = -1 })
      if (slider.canceled) slider.canceled.connect(function() { seekPreview = -1; canceledCount++ })
    }
    function xFor(v) { return slider.knobSize/2 + v*(slider.width-slider.knobSize)/100 }
    function clickAt(v) {
      mouseClick(slider, xFor(v), slider.height/2, Qt.LeftButton)
      compare(slider.dragging, false)
      compare(slider.liveValue, v)
      compare(releasedValues[releasedValues.length-1], v)
    }
    function test_staleReportThenAcknowledgment() {
      clickAt(43)
      slider.value = 10
      compare(slider.liveValue, 43, "stale report after seek")
      slider.value = 43
      slider.value = 44
      compare(slider.liveValue, 44, "updates resume after acknowledgment")
      compare(releasedValues.length, 1)
    }
    function test_unchangedFailedSeek() {
      clickAt(43)
      compare(slider.value, 9)
      tryCompare(slider, "liveValue", 9, 4000, "unchanged report after failed seek must restore the thumb")
    }
    function test_timeoutUsesLatestReport() {
      clickAt(43)
      slider.value = 10
      compare(slider.liveValue, 43)
      tryCompare(slider, "liveValue", 10, 4000, "timeout restores latest report")
    }
    function test_roundedAcknowledgment() {
      clickAt(43)
      slider.value = 43.1
      compare(slider.liveValue, 43.1)
      slider.value = 44
      compare(slider.liveValue, 44)
    }
    function test_immediateVolumeAcknowledgment() {
      slider.released.connect(function(v) { slider.value = v })
      clickAt(43)
      slider.value = 44
      compare(slider.liveValue, 44, "synchronous acknowledgment")
      clickAt(44)
      slider.value = 45
      compare(slider.liveValue, 45, "releasing at the reported value does not suppress updates")
    }
    function test_newerReleaseWins() {
      clickAt(43)
      clickAt(60)
      slider.value = 43
      compare(slider.liveValue, 60, "only the latest release can be acknowledged")
      slider.value = 60
      slider.value = 61
      compare(slider.liveValue, 61)
    }
    function test_returnToReportedValueSupersedesPreviousRelease() {
      clickAt(43)
      clickAt(9)
      slider.value = 43
      compare(slider.liveValue, 9, "late acknowledgment of superseded release")
      slider.value = 9
      slider.value = 10
      compare(slider.liveValue, 10)
    }
    function test_wheelBackToReportedValueSupersedesPreviousRelease() {
      mouseWheel(slider, xFor(9), slider.height/2, 0, 120)
      mouseWheel(slider, xFor(11), slider.height/2, 0, -120)
      compare(slider.liveValue, 9)
      slider.value = 11
      compare(slider.liveValue, 9, "late acknowledgment of superseded wheel release")
      slider.value = 9
      slider.value = 10
      compare(slider.liveValue, 10)
    }
    function test_dragAfterPendingRelease() {
      clickAt(43)
      mousePress(slider, xFor(60), slider.height/2, Qt.LeftButton)
      compare(slider.dragging, true)
      slider.value = 11
      compare(slider.liveValue, 60)
      compare(seekPreview, 60)
      slider.enabled = false
      compare(slider.dragging, false)
      compare(slider.liveValue, 11, "cancel restores latest report")
      compare(seekPreview, -1, "cancel clears the caller's seek preview")
      compare(canceledCount, 1, "notify the caller once")
      mouseRelease(slider, xFor(60), slider.height/2, Qt.LeftButton)
      compare(releasedValues.length, 1, "cancel does not send a release")
    }
    function test_wheel() {
      mouseWheel(slider, xFor(9), slider.height/2, 0, 120)
      compare(slider.liveValue, 11)
      compare(releasedValues.length, 1)
      compare(releasedValues[0], 11)
      slider.value = 10
      compare(slider.liveValue, 11, "wheel release retains its request")
      slider.value = 11
      slider.value = 12
      compare(slider.liveValue, 12)
    }
  }
}`,
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runtime := filepath.Join(home, "run")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, runner, "-input", home, "-o", "-,txt")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "XDG_RUNTIME_DIR=" + runtime,
		"QT_QPA_PLATFORM=offscreen", "QT_QUICK_BACKEND=software", "BEAM_NO_DISCOVERY=1",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(runtime, "bus"),
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + filepath.Join(runtime, "bus")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native slider interaction: %v\n%s", err, out)
	}
	for _, name := range []string{"staleReportThenAcknowledgment", "unchangedFailedSeek", "timeoutUsesLatestReport",
		"roundedAcknowledgment", "immediateVolumeAcknowledgment", "newerReleaseWins", "returnToReportedValueSupersedesPreviousRelease",
		"wheelBackToReportedValueSupersedesPreviousRelease", "dragAfterPendingRelease", "wheel"} {
		if !strings.Contains(string(out), "PASS   : qmltestrunner::ReleasedSlider::test_"+name+"()") {
			t.Errorf("missing passing Qt interaction %s:\n%s", name, out)
		}
	}
}

// Both window-level time labels maintain a preview outside the shared slider.
func TestSeekWindowsClearCanceledPreview(t *testing.T) {
	for _, name := range []string{"CastWindow.qml", "RemoteWindow.qml"} {
		t.Run(name, func(t *testing.T) {
			src := readSource(t, "apps", "linux", name)
			_, afterMove, ok := strings.Cut(src, "onMoved: function(v) { win.seekPreview = v }")
			if !ok {
				t.Fatal("missing seek preview handler")
			}
			if next, _, _ := strings.Cut(strings.TrimSpace(afterMove), "\n"); strings.TrimSpace(next) != "onCanceled: win.seekPreview = -1" {
				t.Error("seek cancellation must clear the preview in this slider")
			}
		})
	}
}
