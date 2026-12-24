//go:build linux

// These tests exercise Beam through libCEC on the virtual vivid CEC bus of the
// GitHub-hosted CEC job. Ordinary contract tests use their stand-in cec-client.
package cecvivid

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	vividDriver   = "bus/platform/drivers/vivid"
	vividPlatform = "devices/platform/vivid.0"
	cecBus        = "bus/cec/devices"
)

var cecName = regexp.MustCompile(`^cec(?:0|[1-9][0-9]*)$`)
var vividRole = regexp.MustCompile(`^(vivid-[0-9]+)-vid-(cap|out)(?:[0-9]+)?$`)
var usbPeripheral = regexp.MustCompile(`^[0-9]+-[1-9]`)

// The actual scan reads only metadata (no CEC device opens). Keeping validation
// separate permits exercising the safety boundary on synthetic records in the
// normal test suite without looking at any local devices.
type cecNode struct {
	name, driver, sysPath, charPath, sysDev string
	mode                                    fs.FileMode
	rdev, inode, fsDev                      uint64
}

func adapterName(adapter string) (string, error) {
	name := filepath.Base(adapter)
	if adapter != "/dev/"+name || !cecName.MatchString(name) {
		return "", fmt.Errorf("CECTV_ADAPTER must be an exact /dev/cecN path")
	}
	return name, nil
}

// Linux's dev_t layout matches the kernel's major:minor sysfs value, including
// numbers outside the historical eight-bit major/minor fields.
func deviceNumber(text string) (uint64, error) {
	majorText, minorText, ok := strings.Cut(strings.TrimSpace(text), ":")
	major, e1 := strconv.ParseUint(majorText, 10, 32)
	minor, e2 := strconv.ParseUint(minorText, 10, 32)
	if !ok || e1 != nil || e2 != nil {
		return 0, fmt.Errorf("invalid sysfs device number")
	}
	return (major&0xfff)<<8 | (major&^uint64(0xfff))<<32 | minor&0xff | (minor&^uint64(0xff))<<12, nil
}

func validateNodes(sysRoot, adapter string, nodes []cecNode, busNames, otherHardware []string) error {
	name, err := adapterName(adapter)
	if err != nil {
		return err
	}
	if len(otherHardware) != 0 {
		return fmt.Errorf("other hardware adapters are visible; refusing libCEC enumeration: %q", otherHardware)
	}
	// The job loads exactly one vivid device with one HDMI input and output.
	if len(nodes) != 2 || len(busNames) != 2 {
		return fmt.Errorf("expected exactly the two vivid CEC adapters")
	}
	var seen []string
	for _, node := range nodes {
		if !cecName.MatchString(node.name) || node.mode&os.ModeDevice == 0 || node.mode&os.ModeCharDevice == 0 || node.mode&os.ModeSymlink != 0 {
			return fmt.Errorf("%s isn't a canonical CEC character device", node.name)
		}
		if node.driver != filepath.Join(sysRoot, vividDriver) || node.sysPath != filepath.Join(sysRoot, vividPlatform, node.name) || node.charPath != node.sysPath {
			return fmt.Errorf("%s is not the vivid platform driver's CEC device", node.name)
		}
		dev, err := deviceNumber(node.sysDev)
		if err != nil || node.rdev != dev {
			return fmt.Errorf("%s device number doesn't match sysfs", node.name)
		}
		seen = append(seen, node.name)
	}
	slices.Sort(seen)
	want := slices.Clone(busNames)
	slices.Sort(want)
	if seen[0] == seen[1] || !slices.Equal(seen, want) || !slices.Contains(seen, name) {
		return fmt.Errorf("visible CEC devices don't match configured vivid adapter and kernel bus")
	}
	return nil
}

// readCECNode must only be called after the explicit CI opt-in. It does not
// open the character device: Lstat and sysfs link identity establish that the
// node belongs to the registered vivid driver before cec-ctl or libCEC runs.
func readCECNode(name string) (cecNode, error) {
	node := cecNode{name: name}
	if !cecName.MatchString(name) {
		return node, fmt.Errorf("unexpected CEC device name %q", name)
	}
	info, err := os.Lstat("/dev/" + name)
	if err != nil {
		return node, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return node, fmt.Errorf("cannot inspect device metadata")
	}
	node.mode, node.rdev, node.inode, node.fsDev = info.Mode(), uint64(stat.Rdev), stat.Ino, uint64(stat.Dev)
	return readCECMetadata("/sys", node)
}

func readCECMetadata(sysRoot string, node cecNode) (cecNode, error) {
	var err error
	entry := filepath.Join(sysRoot, cecBus, node.name)
	node.sysPath, err = filepath.EvalSymlinks(entry)
	if err != nil {
		return node, err
	}
	// CEC devices belong to a bus, not a class. Their parent is the
	// registered platform device supplied by the vivid driver.
	node.driver, err = filepath.EvalSymlinks(filepath.Join(filepath.Dir(node.sysPath), "driver"))
	if err != nil {
		return node, err
	}
	data, err := os.ReadFile(filepath.Join(node.sysPath, "dev"))
	if err != nil {
		return node, err
	}
	node.sysDev = strings.TrimSpace(string(data))
	if _, err := deviceNumber(node.sysDev); err != nil {
		return node, err
	}
	node.charPath, err = filepath.EvalSymlinks(filepath.Join(sysRoot, "dev/char", node.sysDev))
	return node, err
}

func scanVivid(adapter string) ([]cecNode, error) {
	if _, err := adapterName(adapter); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir("/dev")
	if err != nil {
		return nil, err
	}
	var nodes []cecNode
	var other []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "cec") {
			node, err := readCECNode(name)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, node)
		}
		if strings.HasPrefix(name, "ttyACM") || strings.HasPrefix(name, "ttyUSB") || strings.HasPrefix(name, "hidraw") {
			other = append(other, name)
		}
	}
	// cec-client -l may also enumerate USB CEC adapters. An empty bus (or a
	// root hub) is expected in the hosted job; reject attached peripherals.
	usb, err := os.ReadDir("/sys/bus/usb/devices")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range usb {
		if usbPeripheral.MatchString(entry.Name()) {
			other = append(other, "usb:"+entry.Name())
		}
	}
	names, err := readCECBusNames("/sys")
	if err != nil {
		return nil, err
	}
	if err := validateNodes("/sys", adapter, nodes, names, other); err != nil {
		return nil, err
	}
	return nodes, nil
}

func readCECBusNames(sysRoot string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(sysRoot, cecBus))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

// cec-ctl is called with -d only after the complete sysfs/name check. Its
// capability output confirms this vivid device's input/output role as well.
func capabilityRole(output string) (instance, role string, err error) {
	var driver, name string
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Driver Name":
			driver = strings.TrimSpace(value)
		case "Adapter Name":
			name = strings.TrimSpace(value)
		}
	}
	match := vividRole.FindStringSubmatch(name)
	if driver != "vivid" || len(match) != 3 {
		return "", "", fmt.Errorf("cec-ctl did not report a vivid adapter")
	}
	return match[1], match[2], nil
}

func validateRoles(adapter string, nodes []cecNode, caps map[string]string) error {
	name, err := adapterName(adapter)
	if err != nil {
		return err
	}
	var instance string
	for _, node := range nodes {
		owner, role, err := capabilityRole(caps[node.name])
		if err != nil {
			return err
		}
		if instance == "" {
			instance = owner
		}
		if owner != instance || (node.name == name && role != "out") || (node.name != name && role != "cap") {
			return fmt.Errorf("configured vivid player is not HDMI output paired with its capture input")
		}
	}
	return nil
}

func vividOptIn(flag, adapter, ci, github, runner string) (bool, error) {
	if flag != "1" || adapter == "" {
		return false, nil
	}
	if ci != "true" || github != "true" || (runner != "" && runner != "github-hosted") {
		return false, fmt.Errorf("vivid hardware tests require the explicit GitHub-hosted CI job")
	}
	if _, err := adapterName(adapter); err != nil {
		return false, err
	}
	return true, nil
}

// No sysfs or /dev reads are reachable in the default test run. The opt-in is
// tested with fabricated inputs, including a malformed adapter and local CI.
func TestVividOptInRejectsLocalAndUnspecifiedAdapters(t *testing.T) {
	for _, tc := range []struct {
		flag, adapter, ci, github, runner string
		want, fail                        bool
	}{
		{"", "", "", "", "", false, false},
		{"", "/dev/cec0", "true", "true", "github-hosted", false, false},
		{"1", "", "true", "true", "github-hosted", false, false},
		{"1", "/dev/cec0", "", "", "", false, true},
		{"1", "/dev/cec0", "true", "true", "self-hosted", false, true},
		{"1", "auto", "true", "true", "github-hosted", false, true},
		{"1", "/dev/../dev/cec0", "true", "true", "github-hosted", false, true},
		{"1", "/dev/cec0", "true", "true", "github-hosted", true, false},
	} {
		got, err := vividOptIn(tc.flag, tc.adapter, tc.ci, tc.github, tc.runner)
		if got != tc.want || (err != nil) != tc.fail {
			t.Errorf("%+v: got %t, %v", tc, got, err)
		}
	}
}

func vividFixture() []cecNode {
	return []cecNode{
		{name: "cec0", driver: filepath.Join("/sys", vividDriver), sysPath: "/sys/devices/platform/vivid.0/cec0", charPath: "/sys/devices/platform/vivid.0/cec0", sysDev: "237:0", mode: os.ModeDevice | os.ModeCharDevice, rdev: 237 << 8},
		{name: "cec1", driver: filepath.Join("/sys", vividDriver), sysPath: "/sys/devices/platform/vivid.0/cec1", charPath: "/sys/devices/platform/vivid.0/cec1", sysDev: "237:1", mode: os.ModeDevice | os.ModeCharDevice, rdev: 237<<8 | 1},
	}
}

func TestVividDeviceNumberUsesLinuxMajorMinorLayout(t *testing.T) {
	for _, test := range []struct {
		text string
		want uint64
	}{
		{"0:0", 0}, {"237:1", 0xed01}, {"4096:256", 0x100000100000},
	} {
		if got, err := deviceNumber(test.text); err != nil || got != test.want {
			t.Errorf("%q = %x, %v; want %x", test.text, got, err, test.want)
		}
	}
	for _, bad := range []string{"", "237", "237:bad", "237:1:2", "../cec0:1"} {
		if _, err := deviceNumber(bad); err == nil {
			t.Errorf("accepted invalid number %q", bad)
		}
	}
}

func TestVividDeviceGuardRejectsRealOrMismatchedNodes(t *testing.T) {
	names := []string{"cec0", "cec1"}
	if err := validateNodes("/sys", "/dev/cec1", vividFixture(), names, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func([]cecNode)
	}{
		{"other-driver", func(n []cecNode) { n[0].driver = "/sys/bus/platform/drivers/hdmi" }},
		{"other-device-path", func(n []cecNode) { n[0].sysPath = "/sys/devices/platform/hdmi/cec/cec0"; n[0].charPath = n[0].sysPath }},
		{"mismatched-char-link", func(n []cecNode) { n[0].charPath = n[1].sysPath }},
		{"other-device-number", func(n []cecNode) { n[0].rdev = n[1].rdev }},
		{"symlink", func(n []cecNode) { n[0].mode = os.ModeSymlink }},
		{"regular-file", func(n []cecNode) { n[0].mode = 0o600 }},
		{"bad-kernel-number", func(n []cecNode) { n[0].sysDev = "bad" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := vividFixture()
			tc.mutate(nodes)
			if err := validateNodes("/sys", "/dev/cec1", nodes, names, nil); err == nil {
				t.Fatal("unsafe adapter accepted")
			}
		})
	}
	for _, tc := range []struct {
		adapter      string
		names, other []string
	}{
		{"/dev/cec2", names, nil}, {"/dev/cec1", []string{"cec0", "cec2"}, nil},
		{"/dev/cec1", names, []string{"ttyACM0"}}, {"/dev/cec1", names, []string{"usb:1-1"}},
	} {
		if err := validateNodes("/sys", tc.adapter, vividFixture(), tc.names, tc.other); err == nil {
			t.Errorf("unsafe setup accepted: %+v", tc)
		}
	}
	if err := validateNodes("/sys", "/dev/cec1", append(vividFixture(), cecNode{name: "cec2"}), names, nil); err == nil {
		t.Fatal("unexpected third device accepted")
	}
}

func TestVividDeviceGuardChecksCaptureAndOutputRoles(t *testing.T) {
	capture := "Driver Name : vivid\nAdapter Name : vivid-000-vid-cap0\n"
	output := "Driver Name : vivid\nAdapter Name : vivid-000-vid-out0\n"
	good := map[string]string{"cec0": capture, "cec1": output}
	if err := validateRoles("/dev/cec1", vividFixture(), good); err != nil {
		t.Fatal(err)
	}
	for _, caps := range []map[string]string{
		{"cec0": output, "cec1": capture},
		{"cec0": capture, "cec1": strings.Replace(output, "vivid-000", "vivid-001", 1)},
		{"cec0": capture, "cec1": strings.Replace(output, "Driver Name : vivid", "Driver Name : real-hdmi", 1)},
		{"cec0": capture, "cec1": ""},
	} {
		if err := validateRoles("/dev/cec1", vividFixture(), caps); err == nil {
			t.Errorf("accepted incorrect vivid roles: %q", caps)
		}
	}
}

type vividHome struct {
	t                  *testing.T
	adapter, dir, beam string
	env                []string
	nodes              []cecNode
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func newVividHome(t *testing.T) *vividHome {
	t.Helper()
	adapter := os.Getenv("CECTV_ADAPTER")
	enabled, err := vividOptIn(os.Getenv("RIMOKON_CEC_VIVID"), adapter, os.Getenv("CI"), os.Getenv("GITHUB_ACTIONS"), os.Getenv("RUNNER_ENVIRONMENT"))
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Skip("runs in CI with vivid loaded (see .github/workflows/emulators.yml)")
	}
	nodes, err := scanVivid(adapter)
	if err != nil {
		t.Fatalf("unsafe CEC test setup: %v", err)
	}
	// Only after this metadata check can we resolve any real test tools.
	beam := os.Getenv("RIMOKON_BIN")
	if !filepath.IsAbs(beam) || filepath.Base(beam) != "beam" {
		t.Fatal("RIMOKON_BIN must be the absolute built Rimokon binary for this CI job")
	}
	info, err := os.Lstat(beam)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("RIMOKON_BIN must be a regular executable: %v", err)
	}
	artifact, err := os.Open(beam)
	if err != nil {
		t.Fatal(err)
	}
	var magic [4]byte
	_, readErr := io.ReadFull(artifact, magic[:])
	artifact.Close()
	if readErr != nil || string(magic[:]) != "\x7fELF" {
		t.Fatal("RIMOKON_BIN must be a built Linux executable")
	}
	client, err := exec.LookPath("cec-client")
	if err != nil {
		t.Fatal(err)
	}
	client, err = filepath.Abs(client)
	if err != nil {
		t.Fatal(err)
	}
	ctl, err := exec.LookPath("cec-ctl")
	if err != nil {
		t.Fatal(err)
	}
	ctl, err = filepath.Abs(ctl)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, sub := range []string{"bin", "config/beam", "state", "cache", "run", "share", "tmp"} {
		mkdir(t, filepath.Join(dir, sub))
	}
	if err := os.Symlink(client, filepath.Join(dir, "bin", "cec-client")); err != nil {
		t.Fatal(err)
	}
	config := "default = 'tv'\n[tv.tv]\nkind = 'cec'\nhost = " + strconv.Quote(adapter) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config/beam/config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &vividHome{t: t, adapter: adapter, dir: dir, beam: beam, nodes: nodes,
		env: []string{"HOME=" + dir, "PATH=" + filepath.Join(dir, "bin"), "XDG_CONFIG_HOME=" + filepath.Join(dir, "config"),
			"XDG_STATE_HOME=" + filepath.Join(dir, "state"), "XDG_CACHE_HOME=" + filepath.Join(dir, "cache"), "XDG_RUNTIME_DIR=" + filepath.Join(dir, "run"),
			"XDG_DATA_HOME=" + filepath.Join(dir, "share"), "TMPDIR=" + filepath.Join(dir, "tmp"), "CECTV_ADAPTER=" + adapter, "BEAM_NO_DISCOVERY=1",
			"LANG=C", "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(dir, "run/bus"), "DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + filepath.Join(dir, "run/bus"),
			"http_proxy=http://127.0.0.1:9", "https_proxy=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "HTTPS_PROXY=http://127.0.0.1:9"}}
	caps := map[string]string{}
	for _, node := range nodes {
		code, out, stderr := h.command(ctl, 15*time.Second, "-d", "/dev/"+node.name)
		if code != 0 {
			t.Fatalf("vivid caps query failed: %d %s %s", code, out, stderr)
		}
		caps[node.name] = out
	}
	if err := validateRoles(adapter, nodes, caps); err != nil {
		t.Fatalf("unsafe CEC role: %v", err)
	}
	return h
}

func (h *vividHome) command(program string, timeout time.Duration, args ...string) (int, string, string) {
	h.t.Helper()
	// Revalidate before EVERY cec-ctl or Beam command (including enumeration).
	// The snapshot must be the same one that was checked before role discovery.
	nodes, err := scanVivid(h.adapter)
	if err != nil || !slices.Equal(nodes, h.nodes) {
		h.t.Fatalf("CEC adapter identity changed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir, cmd.Env = h.dir, h.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || ctx.Err() != nil {
			h.t.Fatalf("%s %q: %v\n%s\n%s", filepath.Base(program), args, err, stdout.String(), stderr.String())
		}
		code = exit.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

func (h *vividHome) checkedBeam(args ...string) string {
	h.t.Helper()
	code, out, stderr := h.command(h.beam, 90*time.Second, args...)
	if code != 0 {
		h.t.Fatalf("beam %q exited %d: %s\n%s", args, code, out, stderr)
	}
	return out
}

func (h *vividHome) power() string {
	h.t.Helper()
	// The real driver exits 1 when the TV is not on; polling reads the line.
	_, out, _ := h.command(h.beam, 90*time.Second, "tv", "status")
	for _, line := range strings.Split(out, "\n") {
		if power, ok := strings.CutPrefix(line, "power:"); ok {
			return strings.TrimSpace(power)
		}
	}
	return ""
}

func (h *vividHome) waitPower(what string, cond func(string) bool) {
	h.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		last = h.power()
		if cond(last) {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	h.t.Fatalf("timed out waiting for %s (last power %q)", what, last)
}

func TestVividFindListsAdapter(t *testing.T) {
	h := newVividHome(t)
	if out := h.checkedBeam("adapters"); !strings.Contains(out, h.adapter) {
		t.Fatalf("adapter missing: %s", out)
	}
}

func TestVividStandbyAndOn(t *testing.T) {
	h := newVividHome(t)
	on := func(power string) bool { return power == "on" }
	h.checkedBeam("on")
	h.waitPower("the TV to be on", on)
	h.checkedBeam("off")
	h.waitPower("the TV to be in standby", func(power string) bool { return strings.Contains(power, "standby") })
	h.checkedBeam("on")
	h.waitPower("the TV to wake", on)
}

func TestVividInputMakesComputerSource(t *testing.T) {
	h := newVividHome(t)
	if out := h.checkedBeam("input"); !strings.Contains(out, "showing this computer") {
		t.Fatalf("input: %s", out)
	}
}

// Mirror the CEC core's bus device links, direct platform parent and char
// device links. No actual device nodes or sysfs are opened by this test.
func TestVividMetadataUsesKernelBusTopology(t *testing.T) {
	root := t.TempDir()
	platform := filepath.Join(root, "devices/platform/vivid.0")
	driver := filepath.Join(root, "bus/platform/drivers/vivid")
	for _, path := range []string{platform, driver, filepath.Join(root, "bus/cec/devices"), filepath.Join(root, "dev/char")} {
		mkdir(t, path)
	}
	link := func(from, to string) {
		t.Helper()
		if err := os.Symlink(from, to); err != nil {
			t.Fatal(err)
		}
	}
	link(driver, filepath.Join(platform, "driver"))
	for i, name := range []string{"cec0", "cec1"} {
		node := filepath.Join(platform, name)
		mkdir(t, node)
		number := fmt.Sprintf("237:%d", i)
		if err := os.WriteFile(filepath.Join(node, "dev"), []byte(number+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		link(node, filepath.Join(root, "bus/cec/devices", name))
		link(node, filepath.Join(root, "dev/char", number))
	}
	scan := func() error {
		var nodes []cecNode
		for i, name := range []string{"cec0", "cec1"} {
			node, err := readCECMetadata(root, cecNode{name: name, mode: os.ModeDevice | os.ModeCharDevice, rdev: 237<<8 | uint64(i)})
			if err != nil {
				return err
			}
			nodes = append(nodes, node)
		}
		names, err := readCECBusNames(root)
		if err != nil {
			return err
		}
		return validateNodes(root, "/dev/cec1", nodes, names, nil)
	}
	if err := scan(); err != nil {
		t.Fatalf("real kernel CEC bus topology refused: %v", err)
	}
	// The character link alone does not supply missing CEC bus registration.
	if err := os.Remove(filepath.Join(root, "bus/cec/devices/cec0")); err != nil {
		t.Fatal(err)
	}
	if err := scan(); err == nil {
		t.Fatal("missing bus device accepted")
	}
	link(filepath.Join(platform, "cec0"), filepath.Join(root, "bus/cec/devices/cec0"))
	if err := os.Remove(filepath.Join(root, "dev/char/237:0")); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(platform, "cec1"), filepath.Join(root, "dev/char/237:0"))
	if err := scan(); err == nil {
		t.Fatal("foreign character link accepted")
	}
	if err := os.Remove(filepath.Join(root, "dev/char/237:0")); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(platform, "cec0"), filepath.Join(root, "dev/char/237:0"))
	if err := os.Remove(filepath.Join(platform, "driver")); err != nil {
		t.Fatal(err)
	}
	if err := scan(); err == nil {
		t.Fatal("missing platform driver accepted")
	}
	foreign := filepath.Join(root, "bus/platform/drivers/foreign")
	mkdir(t, foreign)
	link(foreign, filepath.Join(platform, "driver"))
	if err := scan(); err == nil {
		t.Fatal("foreign platform driver accepted")
	}
}
