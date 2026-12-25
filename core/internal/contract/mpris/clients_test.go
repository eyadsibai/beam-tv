//go:build linux

package mpris

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The links that every client is given, as a desktop's player gives them. What's taken is one word of rimokon
// cast's command line, whatever is in it; the log has none of it.
func TestOpenUri_TheLinksThatEveryClientIsGiven(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.stubCast()
	d.startCaster(casting("playing"))
	d.start()
	d.waitShown("Playing")
	var want []string
	for _, l := range contract.ClientLinks {
		d.press("OpenUri", "s", l.Link)
		if !l.MPRIS {
			continue
		}
		target := l.Link
		if file, ok := strings.CutPrefix(target, "file://"); ok {
			target, _ = url.PathUnescape(file)
		}
		want = append(want, strings.Split("play\t"+target, "\n")...)
	}
	slices.Sort(want)
	for end := time.Now().Add(20 * time.Second); len(d.castRuns()) < len(want) && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	quiet(time.Second)
	if got := d.castRuns(); !slices.Equal(got, want) {
		t.Errorf("cast was run with\n%q\nwant\n%q", got, want)
	}
	if strings.Contains(d.logged(), contract.Private) {
		t.Error("something private reached the log")
	}
}
