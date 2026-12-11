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
	stub(t, "ip", "echo '192.168.1.20 dev wlan0 lladdr AA:bb:cc:dd:ee:0f REACHABLE'\n")
	if got := MAC("192.168.1.20"); got != "aa:bb:cc:dd:ee:0f" {
		t.Errorf("ip neigh: %q", got)
	}
	stub(t, "arp", "echo '? (192.168.1.20) at a:b:c:d:e:f on en0 ifscope [ethernet]'\n")
	if got := MAC("192.168.1.20"); got != "0a:0b:0c:0d:0e:0f" {
		t.Errorf("arp -n: %q", got)
	}
	stub(t, "ip", "exit 1\n")
	if got := MAC("192.168.1.20"); got != "" {
		t.Errorf("nothing known: %q", got)
	}
}

func TestMDNSThroughAvahi(t *testing.T) {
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
