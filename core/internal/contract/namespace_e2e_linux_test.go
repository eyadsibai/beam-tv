package contract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestE2ENamespaceRejectsUnprovenParentDescriptor(t *testing.T) {
	same, err := os.Open("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	defer same.Close()
	regular, err := os.CreateTemp(t.TempDir(), "not-network-")
	if err != nil {
		t.Fatal(err)
	}
	defer regular.Close()
	// A fabricated environment identity cannot make any invalid descriptor
	// sufficient proof that network-local policy changes are safe.
	t.Setenv("RIMOKON_E2E_PARENT_NETNS", "net:[not-the-real-parent]")
	for _, tc := range []struct {
		name string
		fd   int
	}{
		{"same network", int(same.Fd())},
		{"regular file", int(regular.Fd())},
		{"missing", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := verifyE2ENamespaceParent(tc.fd); err == nil {
				t.Fatal("accepted an unproven parent network descriptor")
			}
		})
	}
}

func TestE2ENamespaceLowPortsOnlyInVerifiedChild(t *testing.T) {
	const child = "RIMOKON_E2E_POLICY_CHILD"
	const witnessVar = "RIMOKON_E2E_POLICY_WITNESS"
	const policy = "/proc/sys/net/ipv4/ip_unprivileged_port_start"
	if os.Getenv(child) == "1" {
		if !E2ENetwork() {
			t.Fatal("child network was not independently sealed")
		}
		got, err := os.ReadFile(policy)
		if err != nil || string(got) != "0\n" {
			t.Fatalf("child low-port policy: %q: %v", got, err)
		}
		status, err := os.ReadFile("/proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		if err := powersLeft(string(status)); err != nil {
			t.Fatal(err)
		}
		net, err := os.Readlink("/proc/self/ns/net")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv(witnessVar), []byte(net), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	Need(t, run.ownNetwork, "the E2E policy witness requires a private network")
	_, ipErr := exec.LookPath("ip")
	Need(t, ipErr == nil, "the E2E policy witness needs ip")
	before, err := os.ReadFile(policy)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		after, err := os.ReadFile(policy)
		if err != nil || string(after) != string(before) {
			t.Errorf("parent UDP policy changed from %q to %q: %v", before, after, err)
		}
	})
	witness := filepath.Join(t.TempDir(), "child-net")
	said, err := Alone("^TestE2ENamespaceLowPortsOnlyInVerifiedChild$", child+"=1",
		witnessVar+"="+witness, "RIMOKON_E2E_SIM=1", needVar+"=1")
	if err != nil {
		t.Fatalf("private child failed: %v\n%s", err, said)
	}
	net, err := os.ReadFile(witness)
	if err != nil || !strings.HasPrefix(string(net), "net:[") || string(net) == parent {
		t.Fatalf("expected a distinct verified child, parent %s, child %q: %v", parent, net, err)
	}
	t.Logf("verified unprivileged child %s, parent %s policy remains %s", net, parent, strings.TrimSpace(string(before)))
}
