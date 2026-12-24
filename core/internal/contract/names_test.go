//go:build linux || darwin

package contract

import (
	"net/netip"
	"os"
	"testing"
)

// The sentinel cannot be given to ordinary runs, even with a file named getent.
func TestLocalNameFixtureSeal(t *testing.T) {
	h := New(t)
	args := []string{"tv", "host"}
	h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = 'den.local'\n")
	refused := func() {
		t.Helper()
		if err := sealed(h.Dir, args, "", h.env, nil); err == nil {
			t.Fatal("local name was allowed without the exact resolver fixture")
		}
	}
	refused()
	h.File("bin/getent", resolverScript(netip.MustParseAddr("192.0.2.99")), 0o755)
	refused()
	h.File("bin/getent", resolverScript(netip.MustParseAddr("127.0.0.1"))+"echo extra\n", 0o755)
	refused()
	h.File("bin/getent-script", resolverScript(netip.MustParseAddr("127.0.0.1")), 0o755)
	h.must(os.Remove(h.Path("bin/getent")))
	h.must(os.Symlink(h.Path("bin/getent-script"), h.Path("bin/getent")))
	refused()
	h.File("bin/getent", resolverScript(netip.MustParseAddr("127.0.0.1")), 0o755)
	if !run.ownNetwork {
		refused()
		return
	}
	if err := resolverNetwork(); err != nil {
		t.Fatal(err)
	}
	if err := sealed(h.Dir, args, "", h.env, nil); err != nil {
		t.Fatal(err)
	}
	h.must(os.MkdirAll(h.Path("other-bin"), 0700))
	for _, env := range []*Home{h.With("PATH=" + h.Path("other-bin")), h.With("HOME=" + h.Path("tmp"))} {
		if err := sealed(h.Dir, args, "", env.env, nil); err == nil {
			t.Error("local name permitted without the expected environment")
		}
	}
	for _, name := range []string{"gone.local", "DEN.LOCAL", "den.local.", "192.0.2.99", "den.local:0"} {
		h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '" + name + "'\n")
		refused()
	}
}

// A child gets the variables as they are: beam takes the new name's, and a script or an older
// beam the old one's. Neither may lead to a real device.
func TestSealReadsBothNamesOfAVariable(t *testing.T) {
	const out, in, called = "192.0.2.1", "127.0.0.1", "real-tv"
	h := New(t)
	for _, name := range []string{"TV_HOST", "SPEAKER", "TV_den"} {
		value := func(host string) string {
			return map[string]string{"TV_HOST": host, "SPEAKER": "heos:" + host, "TV_den": "lg " + host}[name]
		}
		for _, c := range []struct {
			old, new string
			ok       bool
		}{{in, in, true}, {out, in, false}, {in, out, false}, {called, in, false}, {in, called, false}} {
			env := h.With("BEAM_"+name+"="+value(c.old), "RIMOKON_"+name+"="+value(c.new)).env
			if err := sealed(h.Dir, []string{"tv", "host"}, "", env, nil); (err == nil) != c.ok {
				t.Errorf("%s: %s by the old name, %s by the new: %v", name, c.old, c.new, err)
			}
		}
	}
	env := h.With("BEAM_NO_DISCOVERY=", "RIMOKON_NO_DISCOVERY=1").env
	if err := sealed(h.Dir, []string{"discover"}, "", env, nil); err == nil {
		t.Error("an older rimokon may search the network")
	}
	env = h.Without("BEAM_NO_DISCOVERY").With("RIMOKON_NO_DISCOVERY=1").env
	if err := sealed(h.Dir, []string{"tv", "host"}, "", env, nil); err != nil {
		t.Errorf("by the new name alone: %v", err)
	}
}
