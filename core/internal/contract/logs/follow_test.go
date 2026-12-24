//go:build linux || darwin

package logs

// beam logs -f: new lines as they come.

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// follow starts beam logs -f with these arguments, its stdin closed; it's stopped as the test
// ends, as Ctrl-C would.
func (h *home) follow(args ...string) *contract.Process {
	h.t.Helper()
	p := h.Start(append([]string{"logs", "-f"}, args...)...)
	p.CloseInput()
	h.t.Cleanup(func() {
		if !p.Ended() {
			p.CtrlC()
		}
		p.Wait()
	})
	return p
}

// shown is what p has printed since shown was last asked about (from), once it has want.
func (h *home) shown(p *contract.Process, from *int, want string) string {
	h.t.Helper()
	h.Until("beam logs -f to show "+strings.TrimSpace(want), func() bool { return strings.Contains(p.Out()[*from:], want) })
	out := p.Out()
	got := out[*from:]
	*from = len(out)
	return got
}

func (h *home) append(lines ...string) {
	h.t.Helper()
	f, err := os.OpenFile(h.Path(log), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	must(h.t, err)
	defer f.Close()
	_, err = f.WriteString(strings.Join(lines, ""))
	must(h.t, err)
}

func TestFollow_NewLinesAsTheyCome(t *testing.T) {
	h := newHome(t)
	h.put([]string{entry(1, "", "", ""), entry(2, "", "", ""), entry(3, "", "", "")})
	p := h.follow("-n", "2")
	at := 0
	if got := h.shown(p, &at, entry(3, "", "", "")); got != entry(2, "", "", "")+entry(3, "", "", "") {
		t.Errorf("beam logs -f -n 2 began with %q, want the last 2 lines", got)
	}
	h.append(entry(4, "", "", ""))
	if got := h.shown(p, &at, entry(4, "", "", "")); got != entry(4, "", "", "") {
		t.Errorf("then showed %q, want the new line", got)
	}
	// The log moves aside when it's full, and it goes on with the new one
	must(t, os.Rename(h.Path(log), h.Path(older)))
	h.append(entry(5, "", "", ""))
	if got := h.shown(p, &at, entry(5, "", "", "")); got != entry(5, "", "", "") {
		t.Errorf("after the log moved aside, showed %q, want the new log's line", got)
	}
	if p.Ended() {
		t.Errorf("beam logs -f ended: stderr %q", p.Err())
	}
}

func TestFollow_OnePartsNewLinesOnly(t *testing.T) {
	h := newHome(t)
	h.put([]string{entry(1, "plugin", "", ""), entry(2, "cast", "", "")})
	p := h.follow("--component", "plugin")
	at := 0
	if got := h.shown(p, &at, entry(1, "plugin", "", "")); got != entry(1, "plugin", "", "") {
		t.Errorf("beam logs -f --component plugin began with %q, want plugin's line", got)
	}
	// It says nothing when it's listening, so ours go on until one shows. They're all plugin's
	// but the first of each pair
	shown, n := "", 10
	for end := time.Now().Add(20 * time.Second); shown == "" && time.Now().Before(end); n += 2 {
		h.append(entry(n, "cast", "", ""), entry(n+1, "plugin", "", ""))
		time.Sleep(200 * time.Millisecond)
		shown = p.Out()[at:]
	}
	if shown == "" {
		t.Fatal("beam logs -f didn't show a new line")
	}
	for _, l := range strings.Split(strings.TrimSuffix(shown, "\n"), "\n") {
		if f := strings.Fields(l); len(f) < 2 || f[1] != "plugin" {
			t.Errorf("showed %q, which isn't plugin's", l)
		}
	}
}

func TestFollow_BeforeAnythingIsLogged(t *testing.T) {
	h := newHome(t)
	p := h.follow()
	h.Until("the log to be made", func() bool { return h.exists(log) })
	if m := h.mode(log); m != 0o600 {
		t.Errorf("the log it made has mode %o, want 600", m)
	}
	h.append(entry(1, "", "", ""))
	at := 0
	if got := h.shown(p, &at, entry(1, "", "", "")); got != entry(1, "", "", "") {
		t.Errorf("beam logs -f showed %q, want the first line", got)
	}
}
