package settings

import (
	"os/exec"
	"strings"
	"testing"
)

func TestSettingsFileOnAFullDisk(t *testing.T) {
	unshare, e1 := exec.LookPath("unshare")
	mount, e2 := exec.LookPath("mount")
	if e1 != nil || e2 != nil {
		t.Skip("needs a disk of its own (unshare -rm)")
	}
	h := newHome(t)
	const text = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.loft]\nkind = 'lg'\nhost = '127.0.0.21'\n"
	home := h.With("TEST_UNSHARE="+unshare, "TEST_MOUNT="+mount, "TEST_CONFIG="+text)
	p := home.Script(`exec "$TEST_UNSHARE" -rm sh -c 'exit 0'`)
	p.CloseInput()
	if p.Wait().Code != 0 {
		t.Skip("needs a disk of its own (unshare -rm)")
	}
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
