package discover

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKnock(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(l.Addr().String())
	if !Knock(host, port, time.Second) {
		t.Error("a listening port doesn't answer")
	}
	l.Close()
	if Knock(host, port, time.Second) {
		t.Error("a closed port answers")
	}
}

// stub puts a script called name on a PATH of its own.
func stub(t *testing.T, name, script string) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestMACFromTheNeighbourTable(t *testing.T) {
	stub(t, "ip", "echo '127.0.0.2 dev lo lladdr AA:bb:cc:dd:ee:0f REACHABLE'\n")
	if got := MAC("127.0.0.2"); got != "aa:bb:cc:dd:ee:0f" {
		t.Errorf("ip neigh: %q", got)
	}
	stub(t, "arp", "echo '? (127.0.0.2) at a:b:c:d:e:f on lo ifscope [ethernet]'\n")
	if got := MAC("127.0.0.2"); got != "0a:0b:0c:0d:0e:0f" {
		t.Errorf("arp -n: %q", got)
	}
	stub(t, "ip", "exit 1\n")
	if got := MAC("127.0.0.2"); got != "" {
		t.Errorf("nothing known: %q", got)
	}
}

func TestMACFromExternalNeighbourRows(t *testing.T) {
	for _, c := range []struct {
		name, row, want string
	}{
		{"reachable", "lladdr 02:00:0A:1B:FF:03 REACHABLE", "02:00:0a:1b:ff:03"},
		{"stale", "lladdr 02:00:0a:1b:ff:03 STALE", "02:00:0a:1b:ff:03"},
		{"failed", "lladdr 02:00:0a:1b:ff:03 FAILED", ""},
		{"incomplete", "lladdr 02:00:0a:1b:ff:03 INCOMPLETE", ""},
		{"none", "lladdr 02:00:0a:1b:ff:03 NONE", ""},
		{"missing", "INCOMPLETE", ""},
		{"malformed", "lladdr 02::00::0a:1b:ff:03 REACHABLE", ""},
		{"extra octets", "lladdr 02:00:0a:1b:ff:03:04:05 REACHABLE", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub(t, "ip", "echo '127.0.0.2 dev lo "+c.row+"'\n")
			if got := MAC("127.0.0.2"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestMDNSThroughAvahi(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "0") // avahi-resolve is the stub below: nothing goes out
	stub(t, "avahi-resolve", "echo 'LGwebOSTV.local\t192.168.1.20'\n")
	if got := MDNS("LGwebOSTV.local"); got != "192.168.1.20" {
		t.Errorf("found %q", got)
	}
	stub(t, "avahi-resolve", "exit 1\n")
	if got := MDNS("LGwebOSTV.local"); got != "" {
		t.Errorf("found %q in nothing", got)
	}
}

func TestSameMAC(t *testing.T) {
	if !SameMAC("AA-BB-CC-DD-EE-0F", "aa:bb:cc:dd:ee:0f") || SameMAC("", "") || SameMAC("aa", "ab") {
		t.Error("SameMAC")
	}
}

func TestOffByDefaultInTests(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "") // so it's put back after the test
	os.Unsetenv("BEAM_NO_DISCOVERY")
	if !Off() {
		t.Error("a go test binary without BEAM_NO_DISCOVERY must have discovery off")
	}
	// In a test binary only an explicit "0" turns discovery back on: an empty value doesn't
	for v, want := range map[string]bool{"1": true, "yes": true, "": true, "0": false} {
		t.Setenv("BEAM_NO_DISCOVERY", v)
		if Off() != want {
			t.Errorf("BEAM_NO_DISCOVERY=%q: Off() = %v", v, !want)
		}
	}
}

func TestAllowedOnlyLoopbackWhenOff(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	for addr, want := range map[string]bool{"127.0.0.1": true, "127.4.5.255": true, "::1": true,
		"255.255.255.255": false, "192.168.1.255": false, "10.0.0.2": false, "tv.local": false, "": false} {
		if Allowed(addr) != want {
			t.Errorf("Allowed(%q) = %v", addr, !want)
		}
	}
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	if !Allowed("255.255.255.255") {
		t.Error("with discovery on, a broadcast is allowed")
	}
}

func TestMDNSAsksNothingWhenOff(t *testing.T) {
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	marker := filepath.Join(t.TempDir(), "asked")
	t.Setenv("MARKER", marker) // a builtin writes it: the stub's PATH has nothing else
	stub(t, "avahi-resolve", ": > \"$MARKER\"; echo 'LGwebOSTV.local\t192.0.2.20'\n")
	if got := MDNS("LGwebOSTV.local"); got != "" {
		t.Errorf("found %q with discovery off", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("avahi-resolve ran with discovery off")
	}
	// The stub does leave its mark when it runs, so the check above can't pass vacuously
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	if got := MDNS("LGwebOSTV.local"); got != "192.0.2.20" {
		t.Errorf("with discovery on: %q", got)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the stub left no mark when it ran")
	}
}
