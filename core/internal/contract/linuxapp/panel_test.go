//go:build linux || darwin

package linuxapp

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func readSource(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(contract.Repo(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func panelSource(t *testing.T) string {
	return readSource(t, ".config", "omarchy", "plugins", "eyad.beam", "Panel.qml")
}

func panelCheck(t *testing.T) string {
	t.Helper()
	_, block, ok := strings.Cut(panelSource(t), "windowCheckScript: ")
	if !ok {
		t.Fatal("panel does not have windowCheckScript")
	}
	block, _, ok = strings.Cut(block, "\n  function")
	if !ok {
		t.Fatal("could not locate the end of windowCheckScript")
	}
	var script strings.Builder
	for _, literal := range regexp.MustCompile(`"(?:[^"\\]|\\.)*"`).FindAllString(block, -1) {
		var part string
		if err := json.Unmarshal([]byte(literal), &part); err != nil {
			t.Fatal(err)
		}
		script.WriteString(part)
	}
	if script.Len() == 0 {
		t.Fatal("empty panel script")
	}
	return script.String()
}

func TestPanelCapabilityStampTracksExecutableAndSuccess(t *testing.T) {
	h := contract.New(t)
	// Capability is independent of the desktop platform: the stand-in answers
	// help and --check, with no possibility of a terminal remote or device call.
	h.Stub("beam", `case "$*" in
  "--help") echo 'usage: beam remote --window --check' ;;
  "remote --window --check") echo 'the remote window opens' ;;
  *) exit 99 ;;
esac`)
	// Nix's normalized mtime is 1, which is the same on both executables.
	if err := os.Chtimes(h.Path("bin/beam"), time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	script := panelCheck(t)
	res := h.Run("sh", "-c", script, "sh", "")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("first check: %+v", res)
	}
	stamp := strings.Split(strings.TrimPrefix(res.Out, "stamp "), "\n")[0]
	if !strings.Contains(stamp, h.Path("bin/beam")) {
		t.Fatalf("stamp lacks executable path: %q", stamp)
	}
	h.Run("sh", "-c", script, "sh", stamp).Want(10, "stamp "+stamp+"\n", "")
	// A Nix update can change the executable path but preserve its mtime.
	old, err := os.Stat(h.Path("bin/beam"))
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(h.Path("bin/beam"))
	if err != nil {
		t.Fatal(err)
	}
	h.File("install/other-beam", string(blob), 0755)
	if err := os.Chtimes(h.Path("install/other-beam"), old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h.Path("bin/beam")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../install/other-beam", h.Path("bin/beam")); err != nil {
		t.Fatal(err)
	}
	res = h.Run("sh", "-c", script, "sh", stamp)
	if res.Code != 0 || !strings.Contains(res.Out, h.Path("install/other-beam")) {
		t.Errorf("updated executable was not checked: %+v", res)
	}
	panel := panelSource(t)
	for _, snippet := range []string{`root.beamStamp = code === 0 && m ? m[1] : ""`, `root.windowProblem ? "" : root.beamStamp`} {
		if !strings.Contains(panel, snippet) {
			t.Errorf("unsuccessful capability cached: missing %q", snippet)
		}
	}
}

func TestPanelRejectsOldBeamWithoutAsking(t *testing.T) {
	h := contract.New(t)
	h.Stub("beam", `if [ "$1" = --help ]; then echo 'usage: beam remote   a remote in this terminal'; else echo called > "$HOME/asked"; exit 1; fi`)
	h.Run("sh", "-c", panelCheck(t), "sh", "").WantMatch(3, `stamp [^\n]+\n`, "")
	if _, err := os.Stat(h.Path("asked")); !os.IsNotExist(err) {
		t.Errorf("an older beam was asked to open the window: %v", err)
	}
}

func TestPanelMissingQuickshellAndApp(t *testing.T) {
	linuxOnly(t)
	h := appHome(t)
	script := panelCheck(t)
	h.Run("sh", "-c", script, "sh", "").WantMatch(4, `stamp [^\n]+\n`, `beam: the remote window needs Quickshell[^\n]+\n`)
	h = contract.New(t)
	h.Run("sh", "-c", script, "sh", "").WantMatch(5, `stamp [^\n]+\n`, `beam: the remote app isn't installed[^\n]+\n`)
}
