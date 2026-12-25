//go:build linux || darwin

package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestDemoStartsOnlyItself watches all Go process launches, including those
// made by the caster and by the real command implementations. A PATH full
// of stubs would miss an absolute path such as a system-installed ffprobe.
func TestDemoStartsOnlyItself(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "rimokon")
	events := filepath.Join(root, "starts")
	// Instrument just this build. Record a byte before each launch, even when
	// the caller ignores a failed start. No argument, URL or input is logged.
	source := filepath.Join(runtime.GOROOT(), "src", "os", "exec.go")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	signature := []byte("func StartProcess(name string, argv []string, attr *ProcAttr) (*Process, error) {")
	if bytes.Count(original, signature) != 1 {
		t.Fatal("Go's process entry changed; update the demo launch check")
	}
	hook := `
  exe,_:=Executable()
  own,_:=Stat(exe)
  target,_:=Stat(name)
  event:="x"
  if own!=nil && target!=nil && SameFile(own,target){event="r"}
  audit,err:=OpenFile(` + strconv.Quote(events) + `,O_APPEND|O_CREATE|O_WRONLY,0600)
  if err!=nil {panic(err)}
  _,err=audit.WriteString(event)
  if err!=nil{panic(err)}
  if err:=audit.Close();err!=nil{panic(err)}
  if event=="x" {return nil,ErrPermission}
 `
	replacement := filepath.Join(root, "exec.go")
	if err := os.WriteFile(replacement, bytes.Replace(original, signature, append(bytes.Clone(signature), hook...), 1), 0600); err != nil {
		t.Fatal(err)
	}
	mapping, err := json.Marshal(map[string]any{"Replace": map[string]string{source: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(root, "overlay.json")
	if err := os.WriteFile(overlay, mapping, 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, "-o", bin, "./cmd/rimokon")
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOPROXY=off", "GOFLAGS=-mod=vendor")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("instrumented command: %v %s", err, output)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "demo")
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + root, "TMPDIR=" + root, "PATH=" + root, "BEAM_NO_DISCOVERY=1"}
	cmd.Stdin = strings.NewReader("rimokon status\nrimokon tv vol up\nrimokon key left\nrimokon sonos volume\nrimokon cast sample.mp4\nrimokon cast status\nexit\n")
	out, err := cmd.CombinedOutput()
	if err != nil || bytes.Contains(out, []byte("exit 1")) {
		t.Errorf("instrumented tour failed: %v", err)
	}
	got, err := os.ReadFile(events)
	if err != nil || len(got) < 7 || bytes.ContainsRune(got, 'x') {
		t.Fatalf("expected only Rimokon subprocesses, saw %q (r=self, x=other), err %v", got, err)
	}
}
