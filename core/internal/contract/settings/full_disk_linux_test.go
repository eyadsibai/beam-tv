package settings

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestSettingsFileOnAFullDisk(t *testing.T) {
	unshare, e1 := exec.LookPath("unshare")
	mount, e2 := exec.LookPath("mount")
	contract.Need(t, e1 == nil && e2 == nil, "needs a disk of its own (unshare and mount)")
	h := newHome(t)
	const text = "BEAM_TV=den\nBEAM_TV_den=\"lg 127.0.0.20\"\nBEAM_TV_loft=\"lg 127.0.0.21\"\n"
	home := h.With("TEST_UNSHARE="+unshare, "TEST_MOUNT="+mount, "TEST_CONFIG="+text)
	p := home.Script(`exec "$TEST_UNSHARE" -rm sh -c 'exit 0'`)
	p.CloseInput()
	contract.Need(t, p.Wait().Code == 0, "needs a disk of its own (unshare -rm)")
	// A private mount over only this test's scratch directory. Exhaust its 64 KiB,
	// invoke the installed executable, and inspect the old bytes and directory.
	p = home.Script(`exec "$TEST_UNSHARE" -rm sh -c '
set -e
d="$HOME/config/beam"
"$TEST_MOUNT" -t tmpfs -o size=64k tmpfs "$d"
printf %s "$TEST_CONFIG" >"$d/config"
head -c 1048576 /dev/zero >"$d/fill" 2>/dev/null || :
code=0
beam use loft || code=$?
cat "$d/config"
ls -A "$d"
exit "$code"'`)
	p.CloseInput()
	r := p.Wait()
	if r.Code != 1 || r.Out != text+"config\nfill\n" || !strings.Contains(strings.ToLower(r.Err), "no space left on device") {
		t.Errorf("exit %d, output %q, error %q", r.Code, r.Out, r.Err)
	}
}
