//go:build darwin

package contract

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const nixDarwinWitnessVar = "RIMOKON_NIX_DARWIN_WITNESS"
const nixDarwinWitnessName = "-beam-darwin-dlna-sandbox-witness"

func verifyDarwinNixSandbox(witness, beam string) error {
	// Only the Nix derivation's named, world-readable store input can serve
	// as the denied-read witness. A missing file, symlink or permission-only
	// denial is not proof that the Nix Seatbelt policy is active.
	hash, ok := strings.CutSuffix(filepath.Base(witness), nixDarwinWitnessName)
	if !ok || filepath.Dir(witness) != "/nix/store" || filepath.Clean(witness) != witness || len(hash) != 32 ||
		strings.ContainsFunc(hash, func(c rune) bool { return !strings.ContainsRune("0123456789abcdfghijklmnpqrsvwxyz", c) }) {
		return errors.New("invalid Nix sandbox witness path")
	}
	if filepath.Clean(beam) != beam || filepath.Base(beam) != "beam" || filepath.Base(filepath.Dir(beam)) != "bin" ||
		filepath.Dir(filepath.Dir(filepath.Dir(beam))) != "/nix/store" {
		return errors.New("the Darwin Nix check requires the actual Nix-built RIMOKON_BIN")
	}
	if err := verifyNixWitnessFile(witness); err != nil {
		return err
	}
	// A datagram connect only associates a default peer, without writing a
	// datagram. The addresses are reserved for documentation. Verify both IP
	// families are denied by the real kernel policy before testing loopback.
	for _, probe := range []struct {
		family int
		addr   syscall.Sockaddr
	}{
		{syscall.AF_INET, &syscall.SockaddrInet4{Port: 9, Addr: [4]byte{192, 0, 2, 1}}},
		{syscall.AF_INET6, &syscall.SockaddrInet6{Port: 9, Addr: [16]byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}}},
	} {
		if err := verifyNixUDPDenied(probe.family, probe.addr); err != nil {
			return err
		}
	}
	return nil
}

func verifyNixWitnessFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("stat the Nix sandbox witness: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0444 != 0444 {
		return errors.New("the Nix sandbox witness must be a regular, world-readable file")
	}
	file, err := os.Open(path)
	if err == nil {
		file.Close()
		return errors.New("the Nix sandbox witness is readable; enable the custom Nix sandbox (sandbox = relaxed)")
	}
	if !errors.Is(err, syscall.EPERM) {
		return fmt.Errorf("the Nix sandbox witness did not give the expected policy denial: %w", err)
	}
	return nil
}

func verifyNixUDPDenied(family int, peer syscall.Sockaddr) error {
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(family, syscall.SOCK_DGRAM, syscall.IPPROTO_UDP)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return fmt.Errorf("create a no-data sandbox probe: %w", err)
	}
	defer syscall.Close(fd)
	if err := syscall.Connect(fd, peer); !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.EACCES) {
		return fmt.Errorf("the Darwin Nix sandbox did not deny a non-loopback datagram peer: %v", err)
	}
	return nil
}
