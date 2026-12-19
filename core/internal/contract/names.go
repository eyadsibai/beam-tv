//go:build linux || darwin

package contract

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const localFixtureName = "den.local"

// AlternateAddress is an alternate spelling of the simulator's IPv4 loopback address.
// A name uses the Linux release's getent path with a resolver that knows only den.local.
// The cleanup checks the exact query or queries actually made by the command.
func (h *Home) AlternateAddress(host string, local bool) (*Home, string) {
	h.t.Helper()
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsLoopback() {
		h.t.Fatalf("invalid fixture address %q", host)
	}
	b := ip.As4()
	name := strconv.FormatUint(uint64(b[0])<<24|uint64(b[1])<<16|uint64(b[2])<<8|uint64(b[3]), 10)
	if local {
		if !run.ownNetwork {
			h.t.Skip("the getent fixture needs an isolated Linux network namespace")
		}
		if err := resolverNetwork(); err != nil {
			h.t.Fatal(err)
		}
		info, err := buildinfo.ReadFile(h.Path("install/bin/beam"))
		h.must(err)
		cgoOff := false
		for _, s := range info.Settings {
			if s.Key == "CGO_ENABLED" && s.Value == "0" {
				cgoOff = true
			}
		}
		Need(h.t, cgoOff, "beam wasn't built with CGO_ENABLED=0")
		h.File("bin/getent", resolverScript(ip), 0o755)
		name = localFixtureName
		h.t.Cleanup(func() {
			b, err := os.ReadFile(h.Path("getent-runs"))
			if err != nil || len(b) == 0 {
				h.t.Errorf("getent wasn't asked: %v", err)
				return
			}
			for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
				if line != "ahosts -- "+localFixtureName {
					h.t.Errorf("getent was asked %q", line)
				}
			}
		})
	}
	return h.With("no_proxy="+name, "NO_PROXY="+name), name
}

func resolverScript(ip netip.Addr) string {
	return fmt.Sprintf(`#!/bin/sh
# address %s
printf '%%s\n' "$*" >> "$HOME/getent-runs"
[ "$*" = "ahosts -- %s" ] || exit 2
printf '%s STREAM %s\n%s DGRAM\n'
`, ip, localFixtureName, ip, localFixtureName, ip)
}

// hasFixtureResolver accepts only the complete, fixed resolver script, with an IPv4
// loopback address. A symlink to a real getent or any other program isn't the fixture.
func hasFixtureResolver(home string) bool {
	path := filepath.Join(home, "bin/getent")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o755 || fi.Size() > 512 {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, rest, ok := strings.Cut(string(b), "\n# address ")
	line, _, _ := strings.Cut(rest, "\n")
	ip, err := netip.ParseAddr(line)
	return ok && err == nil && ip.Is4() && ip.IsLoopback() && string(b) == resolverScript(ip)
}

// CommandWords are the exit code and two streams of a command, for comparing runs.
type CommandWords struct {
	Code     int
	Out, Err string
}

func Words(r *Result) CommandWords { return CommandWords{r.Code, r.Out, r.Err} }

// SameAddress compares all observable results against successful runs using a literal address.
func SameAddress[S any](t *testing.T, address, alternate string, results func(host string) ([]CommandWords, S)) {
	t.Helper()
	wantRuns, want := results(address)
	for _, r := range wantRuns {
		if r.Code != 0 {
			t.Fatalf("with the address itself: %+v", wantRuns)
		}
	}
	gotRuns, got := results(alternate)
	if !reflect.DeepEqual(gotRuns, wantRuns) || !reflect.DeepEqual(got, want) {
		t.Errorf("as %s:\n%+v\n%+v\nwant, as %s:\n%+v\n%+v", alternate, gotRuns, got, address, wantRuns, want)
	}
}

var noResolverNetwork = errors.New("fixture resolver requires a verified isolated Linux network")
