package settings

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// diskTool is util-linux's name, by the path in env when the run gives one (the Nix check: its
// PATH has no util-linux), else from PATH.
func diskTool(t *testing.T, env, name string) string {
	t.Helper()
	if given := os.Getenv(env); given != "" {
		name = given
	}
	path, err := exec.LookPath(name)
	contract.Need(t, err == nil, "needs a disk of its own: no "+name+" here (util-linux; or set "+env+")")
	return path
}

func TestSettingsFileOnAFullDisk(t *testing.T) {
	unshare, mount := diskTool(t, "RIMOKON_TEST_UNSHARE", "unshare"), diskTool(t, "RIMOKON_TEST_MOUNT", "mount")
	h := newHome(t)
	const text = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.loft]\nkind = 'lg'\nhost = '127.0.0.21'\n"
	home := h.With("TEST_UNSHARE="+unshare, "TEST_MOUNT="+mount, "TEST_CONFIG="+text)
	p := home.Script(`exec "$TEST_UNSHARE" -rm sh -c 'exit 0'`)
	p.CloseInput()
	contract.Need(t, p.Wait().Code == 0, "needs a disk of its own: unshare -rm isn't allowed here")
	// A private mount over only this test's scratch directory. Exhaust its 64 KiB,
	// invoke the installed executable, and inspect the old bytes and directory.
	p = home.Script(`exec "$TEST_UNSHARE" -rm sh -c '
set -e
d="$HOME/config/beam"
"$TEST_MOUNT" -t tmpfs -o size=64k tmpfs "$d"
printf %s "$TEST_CONFIG" >"$d/config.toml"
head -c 1048576 /dev/zero >"$d/fill" 2>/dev/null || :
code=0
beam use loft || code=$?
cat "$d/config.toml"
ls -A "$d"
exit "$code"'`)
	p.CloseInput()
	r := p.Wait()
	if r.Code != 1 || r.Out != text+"config.toml\nfill\n" || !strings.Contains(strings.ToLower(r.Err), "no space left on device") {
		t.Errorf("exit %d, output %q, error %q", r.Code, r.Out, r.Err)
	}
}
