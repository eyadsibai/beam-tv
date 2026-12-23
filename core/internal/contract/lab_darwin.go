package contract

import "testing"

// labName is this test binary as the lab's process (Linux only).
const labName = "beam-contract-lab"

// Lab is a network of its own, with the house's networks on it. macOS has no network
// namespaces, so it can't be made there, and the test skips, under RIMOKON_CONTRACT_STRICT too.
func Lab(t testing.TB) *Network {
	t.Helper()
	t.Skip("the lab needs Linux's network namespaces")
	return nil
}

// BareLab is Lab with one network, where nobody is.
func BareLab(t testing.TB) *Network { return Lab(t) }

// LoopbackLab needs Linux network namespaces too.
func LoopbackLab(t testing.TB) *Network { return Lab(t) }

func lab([]string) int { return 1 }
