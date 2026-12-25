//go:build linux || darwin

package frontend

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// macFake is the rimokon that the Mac app's tests run (macos/Tests/AppTests): it writes down each
// command, and answers with what the files in its home say.
func macFake(t *testing.T) *contract.Home {
	t.Helper()
	h := contract.New(t)
	h.Stub("rimokon", `printf '%s\n' "$*" >> "$HOME/calls"
case "$*" in
  *'status --json --target')
    code=$(cat "$HOME/status-code")
    [ "$code" != 0 ] || cat "$HOME/status.json"
    exit "$code"
    ;;
  'speakers --json') cat "$HOME/speakers.json" ;;
  'tvs --json') cat "$HOME/tvs.json" ;;
  *' move ='*) cat "$HOME/move-says"; exit "$(cat "$HOME/move-code")" ;;
  *'apps --json') echo '{"checked": true, "apps": []}' ;;
  *'tv pipe'*)
    echo '{"target": {"id": "living", "endpoint": "receiver-a:3001"}}'
    echo '{"ready": true}'
    echo '{"volume": 32, "muted": true}'
    echo $$ > "$HOME/pipe.pid"
    exec cat > /dev/null
    ;;
esac`)
	h.Stub("cast", "exit 0")
	return h
}

// The stand-in's own test, as the Mac app's run on a Mac only.
func TestMacFake(t *testing.T) {
	h := macFake(t)
	h.File("status-code", "0", 0o600)
	h.File("status.json", `{"tv": {}}`, 0o600)
	h.Run("rimokon", "-s", "=kitchen", "status", "--json", "--target").Want(0, `{"tv": {}}`, "")
	h.File("status-code", "2", 0o600)
	h.Run("rimokon", "status", "--json", "--target").Want(2, "", "")
	h.Run("rimokon", "-t", "=living", "mute").Want(0, "", "")
	h.File("move-says", "moved\n", 0o600)
	h.File("move-code", "1", 0o600)
	h.Run("rimokon", "-t", "=living", "move", "=den").Want(1, "moved\n", "")
	p := h.Run("rimokon", "-t", "=living", "tv", "pipe", "--target") // its stdin has ended
	if p.Code != 0 || strings.Count(p.Out, "\n") != 3 {
		t.Errorf("the pipe: exit %d, %q", p.Code, p.Out)
	}
	pid, err := os.ReadFile(h.Path("pipe.pid"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.Atoi(strings.TrimSpace(string(pid))); err != nil {
		t.Error(err)
	}
	const want = "-s =kitchen status --json --target\nstatus --json --target\n-t =living mute\n-t =living move =den\n-t =living tv pipe --target\n"
	if got := written(t, h.Path("calls")); got != want {
		t.Errorf("it wrote down %q", got)
	}
}

func written(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
