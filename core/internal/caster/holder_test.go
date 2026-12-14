package caster

import (
	"net"
	"os"
	"slices"
	"testing"
)

// The program that's named is the one in the way: another may have the same port elsewhere.
func TestWhoIsInTheWay(t *testing.T) {
	for _, c := range []struct {
		listens, wanted string
		is              bool
	}{
		{"127.0.0.1", "127.0.0.1", true}, {"127.0.0.2", "127.0.0.1", false}, {"127.0.0.2", "", true},
		{"0.0.0.0", "127.0.0.1", true}, {"0.0.0.0", "::1", false}, {"::", "127.0.0.1", true}, {"::", "::1", true},
		{"[::1]", "::1", true}, {"[::1]", "127.0.0.1", false}, {"::ffff:127.0.0.1", "127.0.0.1", true},
		{"*", "127.0.0.1", true}, {"", "127.0.0.1", true},
	} {
		if got := inTheWay(c.listens, c.wanted); got != c.is {
			t.Errorf("%q and %q: %v", c.listens, c.wanted, got)
		}
	}
	const lsof = "p12\nf3\nn127.0.0.2:8765\np15\nf4\nn[::1]:8765\nf5\nn127.0.0.1:8765\nf6\nn127.0.0.1:8765\np16\nf3\nn*:8765\n"
	if got := lsofPIDs(lsof, "127.0.0.1"); !slices.Equal(got, []int{15, 16}) {
		t.Error(got)
	}
	if got := lsofPIDs(lsof, ""); !slices.Equal(got, []int{12, 15, 16}) {
		t.Error(got)
	}
}

func TestTheHolderOfAPort(t *testing.T) {
	for _, at := range []string{"127.0.0.1", "::1"} {
		l, err := net.Listen("tcp", net.JoinHostPort(at, "0"))
		if err != nil {
			t.Log("not tried: ", err)
			continue
		}
		defer l.Close()
		port := l.Addr().(*net.TCPAddr).Port
		for _, wanted := range []string{at, ""} {
			if h := portHolder(wanted, port); h.pid != os.Getpid() {
				t.Errorf("%s, for %q: %v", at, wanted, h)
			}
		}
		if h := portHolder("127.0.0.9", port); h.pid != 0 {
			t.Error("it isn't in the way: ", h)
		}
	}
	if name := programName([]string{""}); name != "" {
		t.Error(name)
	}
}
