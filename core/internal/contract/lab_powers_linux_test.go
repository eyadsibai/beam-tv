package contract

import (
	"slices"
	"strings"
	"testing"
)

// What runs in a lab has no powers, and can't get any: the ones that made the network aren't
// kept past the lab's own exec (no CAP_SYS_ADMIN to unmount what covers the host's sockets),
// whichever thread it ran on.
func TestLab_ARunHasNoPowers(t *testing.T) {
	t.Parallel()
	n := Lab(t)
	h := New(t)
	r := n.Run(h, nil, "grep", "-E", "^(CapInh|CapPrm|CapEff|CapAmb|NoNewPrivs):", "/proc/self/status")
	want := "CapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\n" +
		"CapAmb:\t0000000000000000\nNoNewPrivs:\t1\n"
	if r.Code != 0 || r.Out != want {
		t.Errorf("a run in the lab: exit %d, %q; want %q", r.Code, r.Out, want)
	}
}

// The lab's last stage refuses to start with powers left, as it would be if the one before
// dropped them on another thread than the one that exec'd.
func TestPowersLeft(t *testing.T) {
	none := "Name:\tbeam-contract-lab\nCapInh:\t0000000000000000\nCapPrm:\t0000000000000000\n" +
		"CapEff:\t0000000000000000\nCapBnd:\t000001ffffffffff\nCapAmb:\t0000000000000000\nNoNewPrivs:\t1\n"
	if err := powersLeft(none); err != nil {
		t.Errorf("none left: %v", err)
	}
	for _, c := range []struct{ name, status, says string }{
		{"effective", strings.Replace(none, "CapEff:\t0000000000000000", "CapEff:\t0000000000201000", 1), "CapEff"},
		{"permitted", strings.Replace(none, "CapPrm:\t0000000000000000", "CapPrm:\t0000000000200000", 1), "CapPrm"},
		{"inheritable", strings.Replace(none, "CapInh:\t0000000000000000", "CapInh:\t0000000000201000", 1), "CapInh"},
		{"ambient", strings.Replace(none, "CapAmb:\t0000000000000000", "CapAmb:\t0000000000201000", 1), "CapAmb"},
		{"no_new_privs off", strings.Replace(none, "NoNewPrivs:\t1", "NoNewPrivs:\t0", 1), "NoNewPrivs"},
		{"no_new_privs not said", strings.Replace(none, "NoNewPrivs:\t1\n", "", 1), "NoNewPrivs"},
		{"effective not said", strings.Replace(none, "CapEff:\t0000000000000000\n", "", 1), "CapEff"},
		{"nothing", "", "CapEff"},
	} {
		if err := powersLeft(c.status); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want an error about %s", c.name, err, c.says)
		}
	}
}

// winbind looks names up for the host too (nss_winbind, and NetBIOS on its network).
func TestCoveredHasWinbind(t *testing.T) {
	if !slices.Contains(covered(), "/run/samba/winbindd") {
		t.Errorf("covered: %q", covered())
	}
	for _, socket := range []string{"/run/samba/winbindd/pipe", "/var/run/samba/winbindd/pipe"} {
		if !slices.Contains(hostSockets, socket) {
			t.Errorf("hostSockets has no %s", socket)
		}
	}
}
