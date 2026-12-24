//go:build linux || darwin

package linuxapp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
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
	return readSource(t, ".config", "omarchy", "plugins", "eyad.rimokon", "Panel.qml")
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
  "help all") echo 'usage: rimokon remote --window --check' ;;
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
	h.Stub("beam", `if [ "$1" = help ]; then echo 'usage: rimokon remote   a remote in this terminal'; else echo called > "$HOME/asked"; exit 1; fi`)
	h.Run("sh", "-c", panelCheck(t), "sh", "").WantMatch(3, `stamp [^\n]+\n`, "")
	if _, err := os.Stat(h.Path("asked")); !os.IsNotExist(err) {
		t.Errorf("an older rimokon was asked to open the window: %v", err)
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

func TestReviewPanelWaitsForCapabilityBeforeOpening(t *testing.T) {
	// Exercise the actual QML handler body, with the check still pending and no
	// successful stamp. An older Beam must never receive a --window request yet.
	src := panelSource(t)
	_, body, ok := strings.Cut(src, "function openWindow(window, toggle) {")
	if !ok {
		t.Fatal("missing panel openWindow")
	}
	body, _, ok = strings.Cut(body, "\n  }")
	if !ok {
		t.Fatal("missing end of openWindow")
	}
	_, complete, ok := strings.Cut(src, "function openCheckedWindow() {")
	if !ok {
		t.Fatal("missing checked window completion")
	}
	complete, _, ok = strings.Cut(complete, "\n  }")
	if !ok {
		t.Fatal("missing end of checked window completion")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("RIMOKON_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatal("the Linux app job needs Node for the panel handler")
		}
		t.Skip("needs node")
	}
	script := `const media={missingCli:false,canControlTV:true,target:"",targeted(args){return this.target?["-t","="+this.target].concat(args):args}};
const windowOpen={running:false}; const windowCheck={running:true};
let checks=0, opened=0, closed=0;
const root={windowProblem:"",beamStamp:"",openingWindow:false,requestedWindow:"",requestedToggle:false,
open(){opened++},close(){closed++},checkWindows(){checks++}};
function openWindow(window,toggle){` + body + `}
function complete(){` + complete + `}
openWindow("remote",true);
if (windowOpen.running || windowOpen.command) throw Error("window request escaped before capability was confirmed");
if (checks !== 1) throw Error("window request did not arrange a capability check");
root.windowProblem="older Rimokon"; complete();
if (windowOpen.running || windowOpen.command || opened!==1 || root.requestedWindow!=="") throw Error("failed check opened the app");
root.windowProblem=""; root.beamStamp="successful stamp";
openWindow("cast",false); if (windowOpen.running || checks!==2) throw Error("cached stamp skipped the actual capability check");
complete();
if (!windowOpen.running || JSON.stringify(windowOpen.command)!=='["beam","cast","--window"]' || closed!==1) throw Error("successful check lost the requested window");
windowOpen.running=false; root.openingWindow=false; media.target="bedroom";
openWindow("remote",true); complete();
if (JSON.stringify(windowOpen.command)!=='["beam","-t","=bedroom","remote","--window","--toggle"]') throw Error("the window doesn't open on the TV the panel controls: "+JSON.stringify(windowOpen.command));`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "-")
	cmd.Env = []string{"HOME=" + t.TempDir(), "BEAM_NO_DISCOVERY=1"}
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("panel capability ordering: %v\n%s", err, out)
	}
}
