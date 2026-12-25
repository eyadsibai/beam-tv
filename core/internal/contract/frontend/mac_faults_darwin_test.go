//go:build darwin

package frontend

import (
	"os"
	"regexp"
	"testing"
	"time"
)

func TestMacFaultsAreCaught(t *testing.T) {
	if os.Getenv("RIMOKON_MAC_FAULTS") != "1" {
		t.Skip("one run on a Mac, for #864")
	}
	for i, f := range macFaults {
		t.Run(f.what, func(t *testing.T) {
			h := macFake(t)
			macAppTests(t, h, faulty(t, i))
			p := h.Program("app-tests")
			h.Within(150*time.Second, "the Mac app's tests", p.Ended)
			r := p.Wait()
			if f.caught == "" {
				if r.Code != 0 {
					t.Errorf("a harmless change fails: exit %d\n%s\n%s", r.Code, r.Out, r.Err)
				}
				return
			}
			if r.Code == 0 || !regexp.MustCompile(`(?m)^FAIL `+regexp.QuoteMeta(f.caught)+`: `).MatchString(r.Out) {
				t.Errorf("%q didn't catch it: exit %d\n%s\n%s", f.caught, r.Code, r.Out, r.Err)
			}
		})
	}
}
