//go:build linux

package status

import (
	"os"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// A Samsung that keeps its prompt open and says nothing may only be slow (#893). An app's rimokon apps --json
// waits before it asks again, a key doesn't, and nothing says that the TV isn't paired.
func TestASamsungThatSaysNothing(t *testing.T) {
	t.Parallel()
	f := forgotten{Home: contract.New(t), t: t, kind: "samsung"}
	f.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...), PromptTime: 5 * time.Minute})
	})
	f.host = f.sim.Host()
	f.at(f.host)
	must(t, os.MkdirAll(f.Path("config/beam/keys"), 0o700))
	f.File("config/beam/keys/living.samsung-token", "11112222", 0o600)
	if n, _ := f.run(0, "apps", "--json"); n != 1 {
		t.Errorf("the first look: the TV asked %d times", n)
	}
	for _, words := range [][]string{{"apps", "--json"}, {"apps", "--json", "--refresh"}} {
		if n, _ := f.run(0, words...); n != 0 {
			t.Errorf("%v after it: the TV asked %d times", words, n)
		}
	}
	if is := f.paired(); is != nil {
		t.Errorf("status says paired: %v", is)
	}
	if ok, n := f.page(); ok || n != 1 {
		t.Errorf("a key from the phone's page got through: %t; the TV asked %d times", ok, n)
	}
	f.sim.Set(to{"power": "standby"})
	f.run(-1, "status", "--json")
	f.sim.Set(to{"power": "on"})
	if n, _ := f.run(0, "apps", "--json"); n != 1 {
		t.Errorf("once it has been off: the TV asked %d times", n)
	}
	f.run(0, "forget", "living")
	if left, _ := os.ReadDir(f.Path("config/beam/keys")); len(left) != 0 {
		t.Errorf("left once it's forgotten: %v", left)
	}
}
