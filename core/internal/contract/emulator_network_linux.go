package contract

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

type emulatorHolder struct {
	pid            int
	start, network string
}

var networkID = regexp.MustCompile(`^net:\[[0-9]+\]$`)

func parseEmulatorHolder(record string) (emulatorHolder, error) {
	f := strings.Fields(record)
	if len(f) == 3 {
		pid, pidErr := strconv.Atoi(f[0])
		start, startErr := strconv.ParseUint(f[1], 10, 64)
		if pidErr == nil && pid > 0 && startErr == nil && start > 0 && networkID.MatchString(f[2]) {
			return emulatorHolder{pid, f[1], f[2]}, nil
		}
	}
	return emulatorHolder{}, fmt.Errorf("invalid emulator namespace holder record")
}

func verifyEmulatorHolder(record emulatorHolder, current, holder, start, command string) error {
	if record.network != current || record.network != holder || record.start != start || command != "sleep\x00infinity\x00" {
		return fmt.Errorf("emulator holder no longer matches this network")
	}
	return nil
}

func privateEmulatorRecord(dir string) (emulatorHolder, error) {
	if !filepath.IsAbs(dir) {
		return emulatorHolder{}, fmt.Errorf("RIMOKON_EMULATOR_DIR must be absolute")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return emulatorHolder{}, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return emulatorHolder{}, fmt.Errorf("emulator directory isn't a private directory owned by this user")
	}
	path := filepath.Join(dir, "ns.pid")
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return emulatorHolder{}, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return emulatorHolder{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 256 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return emulatorHolder{}, fmt.Errorf("invalid emulator namespace holder file")
	}
	b, err := io.ReadAll(io.LimitReader(file, 257))
	if err != nil {
		return emulatorHolder{}, err
	}
	if len(b) > 256 {
		return emulatorHolder{}, fmt.Errorf("invalid emulator namespace holder file")
	}
	return parseEmulatorHolder(string(b))
}

// The launcher checks the holder's namespace before entering it. Once entered,
// Linux may deny its sibling's proc namespace link because the holder retained
// namespace capabilities and nsenter's child did not. In that one case the
// current kernel namespace, recorded identity, process start/command, and live
// interface/route/socket checks are still required. A vanished holder or any
// other read failure is a refusal.
func siblingNamespace(expected, actual string, err error) error {
	if err != nil {
		if os.IsPermission(err) {
			return nil
		}
		return err
	}
	if expected != actual {
		return fmt.Errorf("emulator holder namespace doesn't match")
	}
	return nil
}

func checkEmulatorHolder(record emulatorHolder) error {
	cur, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return err
	}
	dir := fmt.Sprintf("/proc/%d", record.pid)
	holder, err := os.Readlink(filepath.Join(dir, "ns/net"))
	if err := siblingNamespace(cur, holder, err); err != nil {
		return err
	}
	// A sibling link that couldn't be read is covered by the launcher check;
	// the current network must independently match the record below.
	if holder == "" {
		holder = cur
	}
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return err
	}
	end := strings.LastIndex(string(stat), ") ")
	if end < 0 {
		return fmt.Errorf("invalid emulator holder proc stat")
	}
	f := strings.Fields(string(stat)[end+2:])
	if len(f) < 20 {
		return fmt.Errorf("invalid emulator holder proc stat")
	}
	ourMount, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		return err
	}
	holderMount, err := os.Readlink(filepath.Join(dir, "ns/mnt"))
	if err := siblingNamespace(ourMount, holderMount, err); err != nil {
		return err
	}
	if initNetwork, err := os.Readlink("/proc/1/ns/net"); err == nil && initNetwork == cur {
		return fmt.Errorf("emulator shares the initial process's network")
	}
	command, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return err
	}
	return verifyEmulatorHolder(record, cur, holder, f[19], string(command))
}

var emulatorLinks = map[string]string{
	"lo":    "127.0.0.1",
	"lan0":  EmulatorComputer,
	"dlna0": EmulatorDLNA,
	"lg0":   EmulatorLG,
	"sam0":  EmulatorSamsung,
	"roku0": EmulatorRoku,
}

// verifyEmulatorLayout uses the same network/host-socket checks as the ordinary lab,
// plus the exact six interfaces, addresses, and required emulator-specific routes.
func verifyEmulatorLayout(links []labLink, routes []labRoute, answers func(string) bool) error {
	if len(links) != len(emulatorLinks) {
		return fmt.Errorf("emulator must have exactly %d interfaces", len(emulatorLinks))
	}
	seen := map[string]bool{}
	for _, link := range links {
		want, ok := emulatorLinks[link.Name]
		if !ok || seen[link.Name] {
			return fmt.Errorf("unexpected emulator interface %s", link.Name)
		}
		seen[link.Name] = true
		if link.Name == "lo" {
			if link.Type != "loopback" {
				return fmt.Errorf("lo isn't loopback")
			}
		} else if link.Info.Kind != "dummy" {
			return fmt.Errorf("emulator interface %s isn't dummy", link.Name)
		}
		found := false
		for _, addr := range link.Addrs {
			ip, err := netip.ParseAddr(addr.Local)
			if err != nil {
				return err
			}
			if ip.Is4() {
				if found || addr.Local != want {
					return fmt.Errorf("emulator interface %s must have only IPv4 address %s", link.Name, want)
				}
				found = true
			}
		}
		if !found {
			return fmt.Errorf("emulator interface %s lacks %s", link.Name, want)
		}
	}
	var filtered []labRoute
	var lan, multicast, broadcast bool
	for _, route := range routes {
		switch route.Dst {
		case "192.0.2.0/24":
			lan = true
		case "239.0.0.0/8":
			multicast = true
		case "255.255.255.255", "255.255.255.255/32":
			broadcast = true
			continue
		}
		filtered = append(filtered, route)
	}
	if err := whyNotSealed(links, filtered, answers); err != nil {
		return err
	}
	if !lan || !multicast || !broadcast {
		return fmt.Errorf("emulator needs routes to 192.0.2.0/24, 239.0.0.0/8 and 255.255.255.255")
	}
	return nil
}

// CheckEmulatorNetwork refuses to run against the host's network even if someone
// sets RIMOKON_LIVINGROOM, supplies a stale pid file, or changes the emulator layout.
func CheckEmulatorNetwork() error {
	if os.Getenv("RIMOKON_LIVINGROOM") != "1" {
		return fmt.Errorf("run the emulator tests through scripts/tv-emulator run")
	}
	for key, want := range map[string]string{
		"RIMOKON_EMU_COMPUTER": EmulatorComputer, "RIMOKON_EMU_DLNA": EmulatorDLNA,
		"RIMOKON_EMU_LG": EmulatorLG, "RIMOKON_EMU_SAMSUNG": EmulatorSamsung, "RIMOKON_EMU_ROKU": EmulatorRoku,
	} {
		if v, ok := os.LookupEnv(key); ok && v != want {
			return fmt.Errorf("unexpected %s value", key)
		}
	}
	record, err := privateEmulatorRecord(os.Getenv("RIMOKON_EMULATOR_DIR"))
	if err != nil {
		return err
	}
	if err := checkEmulatorHolder(record); err != nil {
		return err
	}
	// Also ask the kernel directly for interfaces and addresses. Never rely only
	// on the record or an executable's account of the namespace.
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	if len(interfaces) != len(emulatorLinks) {
		return fmt.Errorf("unexpected number of emulator interfaces")
	}
	for _, i := range interfaces {
		want, ok := emulatorLinks[i.Name]
		if !ok || i.Flags&net.FlagUp == 0 {
			return fmt.Errorf("unexpected emulator interface %s", i.Name)
		}
		addresses, err := i.Addrs()
		if err != nil {
			return err
		}
		found := false
		for _, a := range addresses {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				return err
			}
			ip := prefix.Addr()
			if ip.Is4() && ip.String() == want && !found {
				found = true
			} else if !ip.Is6() || !(ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
				return fmt.Errorf("unexpected emulator address on %s", i.Name)
			}
		}
		if !found {
			return fmt.Errorf("emulator interface %s lacks %s", i.Name, want)
		}
	}
	ip, err := exec.LookPath("ip")
	if err != nil {
		return err
	}
	links, routes, err := labRead(ip)
	if err != nil {
		return err
	}
	return verifyEmulatorLayout(links, routes, answers)
}
