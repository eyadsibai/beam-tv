package androidemulator

// Actual SDK emulator integration. The isolated Go Android simulator contract
// tests live in ../androidtv. This suite requires a caller-started SDK emulator
// inside a sealed network and a separately built Beam binary.

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/pelletier/go-toml/v2"
)

const (
	settings = "com.android.tv.settings"
	youtube  = "com.google.android.youtube.tv"
)

type result struct {
	code     int
	out, err string
}

type emulator struct {
	t               *testing.T
	adb, beam       string
	adbEnv, beamEnv []string
	home, cache     string
	identity        emulatorIdentity
}

type emulatorIdentity struct {
	pid     int
	start   uint64
	network string
	serial  string
}

func checkEmulatorIdentity(want, got emulatorIdentity) error {
	if want != got {
		return fmt.Errorf("the recorded emulator changed during the test")
	}
	return nil
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Scope cancellation to the process group this command starts. The SDK
// emulator itself belongs to the caller, outside every test command group.
func commandInGroup(ctx context.Context, exe string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return cmd
}

func run(t *testing.T, env []string, timeout time.Duration, exe string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := commandInGroup(ctx, exe, args...)
	cmd.Env = env
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil || cmd.ProcessState == nil || errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("%s timed out or could not start: %v", filepath.Base(exe), err)
	}
	return result{cmd.ProcessState.ExitCode(), out.String(), errOut.String()}
}

func (r result) ok(t *testing.T) string {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("exit %d; stdout %q, stderr %q", r.code, r.out, r.err)
	}
	return r.out
}

func integer(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(s))
	must(t, err)
	return n
}

func port(t *testing.T, name string, def int) int {
	t.Helper()
	if os.Getenv(name) == "" {
		return def
	}
	n := integer(t, os.Getenv(name))
	if n < 1 || n > 65535 {
		t.Fatalf("%s is not a valid port", name)
	}
	return n
}

func explicitPath(t *testing.T, name string) string {
	t.Helper()
	p := os.Getenv(name)
	if !filepath.IsAbs(p) || filepath.Clean(p) == "/" {
		t.Fatalf("%s needs an absolute dedicated path", name)
	}
	return filepath.Clean(p)
}

func openBeamArtifact(binary string) (*os.File, error) {
	if !filepath.IsAbs(binary) || filepath.Base(binary) != "beam" {
		return nil, fmt.Errorf("RIMOKON_BIN must name an absolute executable file called beam")
	}
	artifact, err := os.OpenFile(binary, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := artifact.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		artifact.Close()
		return nil, fmt.Errorf("RIMOKON_BIN must be a regular executable")
	}
	var magic [4]byte
	if _, err := io.ReadFull(artifact, magic[:]); err != nil || string(magic[:]) != "\x7fELF" {
		artifact.Close()
		return nil, fmt.Errorf("RIMOKON_BIN must be a built Linux executable")
	}
	if _, err := artifact.Seek(0, io.SeekStart); err != nil {
		artifact.Close()
		return nil, err
	}
	return artifact, nil
}

func processStart(proc string) (uint64, error) {
	data, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return 0, err
	}
	// The process name can contain spaces and parentheses; only the last
	// closing parenthesis ends it. starttime is field 22, after state.
	end := strings.LastIndex(string(data), ") ")
	if end < 0 {
		return 0, fmt.Errorf("invalid emulator process stat")
	}
	fields := strings.Fields(string(data)[end+2:])
	if len(fields) < 20 {
		return 0, fmt.Errorf("invalid emulator process stat")
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil || start == 0 {
		return 0, fmt.Errorf("invalid emulator process start time")
	}
	return start, nil
}

func inspectEmulator(cache, procRoot, ours string) (emulatorIdentity, error) {
	var identity emulatorIdentity
	pidPath := filepath.Join(cache, "emulator.pid")
	info, err := os.Lstat(pidPath)
	if err != nil {
		return identity, err
	}
	if !info.Mode().IsRegular() {
		return identity, fmt.Errorf("the recorded emulator PID is not a regular file")
	}
	pidFile, err := os.ReadFile(pidPath)
	if err != nil {
		return identity, err
	}
	fields := strings.Fields(string(pidFile))
	if len(fields) != 2 {
		return identity, fmt.Errorf("the SDK emulator's recorded PID and serial are required")
	}
	pid, pidErr := strconv.Atoi(fields[0])
	console, consoleErr := strconv.Atoi(fields[1])
	if pidErr != nil || consoleErr != nil || pid <= 1 || console < 1 || console > 65535 {
		return identity, fmt.Errorf("invalid emulator PID or console port")
	}
	proc := filepath.Join(procRoot, strconv.Itoa(pid))
	start, err := processStart(proc)
	if err != nil {
		return identity, err
	}
	theirs, err := os.Readlink(filepath.Join(proc, "ns/net"))
	if err != nil {
		return identity, err
	}
	if ours == "" || ours != theirs {
		return identity, fmt.Errorf("the recorded emulator does not share the test's sealed network")
	}
	b, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	if err != nil {
		return identity, err
	}
	args := strings.Split(string(b), "\x00")
	has := func(flag, value string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == flag && args[i+1] == value {
				return true
			}
		}
		return false
	}
	base := filepath.Base(args[0])
	if !(strings.Contains(base, "qemu") || strings.Contains(base, "emulator")) ||
		!has("-avd", "beam-atv") || !has("-port", strconv.Itoa(console)) {
		return identity, fmt.Errorf("the recorded process is not the Rimokon SDK emulator")
	}
	after, err := processStart(proc)
	if err != nil {
		return identity, err
	}
	if start != after {
		return identity, fmt.Errorf("the recorded emulator changed during inspection")
	}
	return emulatorIdentity{pid, start, theirs, "emulator-" + strconv.Itoa(console)}, nil
}

func verifyEmulator(t *testing.T, cache string) emulatorIdentity {
	t.Helper()
	ours, err := os.Readlink("/proc/self/ns/net")
	must(t, err)
	identity, err := inspectEmulator(cache, "/proc", ours)
	must(t, err)
	return identity
}

func verifyADBServer(t *testing.T) {
	t.Helper()
	// Do not start a server. The caller must have brought up the emulator and its
	// ADB server in this private network before running this suite.
	conn, err := net.DialTimeout("tcp", "127.0.0.1:5037", time.Second)
	if err != nil {
		t.Fatal("the SDK emulator's isolated ADB server is not listening")
	}
	must(t, conn.Close())
}

func beamAVDReply(output string) bool {
	// The console replies with CRLF and ADB prints those bytes unchanged.
	// The console can report KO even when the ADB process exits successfully.
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	return strings.TrimSuffix(normalized, "\n") == "beam-atv\nOK"
}

func beamForwardingReply(output string, api, pair int) bool {
	// Newer emulator consoles prefix each redirection with its address family
	// and pad both ports. Reject unexpected routes and non-success replies.
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(output, "\r\n", "\n"), "\n"), "\n")
	if api == pair || len(lines) != 3 || lines[2] != "OK" {
		return false
	}
	want := map[string]string{strconv.Itoa(api): "6466", strconv.Itoa(pair): "6467"}
	pattern := regexp.MustCompile(`^(?:ipv4[ \t]+)?tcp:([0-9]+)[ \t]+=>[ \t]+([0-9]+)[ \t]*$`)
	for _, line := range lines[:2] {
		fields := pattern.FindStringSubmatch(line)
		if len(fields) != 3 || want[fields[1]] != fields[2] {
			return false
		}
		delete(want, fields[1])
	}
	return len(want) == 0
}

func consoleHome(cache string) (string, error) {
	cacheInfo, err := os.Lstat(cache)
	if err != nil {
		return "", err
	}
	cacheOwner, ok := cacheInfo.Sys().(*syscall.Stat_t)
	if !cacheInfo.IsDir() || cacheInfo.Mode().Perm() != 0o700 || !ok || cacheOwner.Uid != uint32(os.Getuid()) {
		return "", fmt.Errorf("the emulator console cache must be private and owned by this user")
	}
	home := filepath.Join(cache, "android-home")
	physical, err := filepath.EvalSymlinks(home)
	if err != nil || physical != home {
		return "", fmt.Errorf("the emulator console home must be canonical")
	}
	info, err := os.Lstat(home)
	if err != nil {
		return "", err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm() != 0o700 || !ok || owner.Uid != uint32(os.Getuid()) {
		return "", fmt.Errorf("the emulator console home must be private and owned by this user")
	}
	// ADB reads the emulator's own console authentication file using HOME.
	// Validate its metadata only; never read or print the token here.
	token, err := os.Lstat(filepath.Join(home, ".emulator_console_auth_token"))
	if err != nil {
		return "", fmt.Errorf("the private emulator console token is missing")
	}
	owner, ok = token.Sys().(*syscall.Stat_t)
	if !token.Mode().IsRegular() || token.Mode().Perm() != 0o600 || token.Size() == 0 || !ok || owner.Uid != uint32(os.Getuid()) {
		return "", fmt.Errorf("the emulator console token must be a private owned nonempty regular file")
	}
	return home, nil
}

func newEmulator(t *testing.T) *emulator {
	t.Helper()
	if os.Getenv("RIMOKON_ANDROID_EMULATOR_TEST") != "1" {
		t.Skip("opt in to the caller-started SDK emulator in a sealed loopback network")
	}
	if os.Getenv("BEAM_NO_DISCOVERY") != "1" {
		t.Fatal("BEAM_NO_DISCOVERY=1 is required")
	}
	must(t, contract.CheckAndroidEmulatorNetwork())
	cache := explicitPath(t, "RIMOKON_ATV_CACHE")
	identity := verifyEmulator(t, cache)
	e := &emulator{t: t, cache: cache, adb: filepath.Join(cache, "sdk/platform-tools/adb"), identity: identity}
	authHome, err := consoleHome(cache)
	must(t, err)
	e.adbEnv = []string{"PATH=/usr/bin:/bin", "HOME=" + authHome,
		"ANDROID_USER_HOME=" + authHome, "ANDROID_EMULATOR_HOME=" + authHome,
		"ANDROID_SDK_ROOT=" + filepath.Join(cache, "sdk"), "ANDROID_HOME=" + filepath.Join(cache, "sdk"),
		"ADB_SERVER_SOCKET=tcp:127.0.0.1:5037", "BEAM_NO_DISCOVERY=1"}
	avdReply := e.adbRun("emu", "avd", "name").ok(t)
	if !beamAVDReply(avdReply) {
		t.Fatalf("the SDK console does not identify the Rimokon AVD (reply %d bytes, %d CRLF lines)", len(avdReply), strings.Count(avdReply, "\r\n"))
	}
	// Only the fixed, validated response is printed for the hosted witness.
	t.Logf("verified SDK console response %q", avdReply)
	if strings.TrimSpace(e.shell("getprop ro.kernel.qemu")) != "1" && strings.TrimSpace(e.shell("getprop ro.boot.qemu")) != "1" {
		t.Fatal("the attached transport is not an Android emulator")
	}

	// A kept home is owned by this test and stores the pairing for the second
	// run. An arbitrary existing directory is refused before writing anything.
	api, pair := port(t, "RIMOKON_ATV_API_PORT", 6466), port(t, "RIMOKON_ATV_PAIR_PORT", 6467)
	if api == pair {
		t.Fatal("emulator ports must differ")
	}
	if !beamForwardingReply(e.adbRun("emu", "redir", "list").ok(t), api, pair) {
		t.Fatal("emulator forwarding does not match configured ports")
	}
	e.home = explicitPath(t, "RIMOKON_EMULATOR_HOME")
	parent, err := filepath.EvalSymlinks(filepath.Dir(e.home))
	must(t, err)
	if parent != filepath.Dir(e.home) {
		t.Fatal("the emulator test home parent must not pass through symlinks")
	}
	marker := filepath.Join(e.home, ".beam-android-emulator-test")
	if err := os.Mkdir(e.home, 0o700); err == nil {
		must(t, os.WriteFile(marker, []byte("beam-atv\n"), 0o600))
	} else {
		if !os.IsExist(err) {
			t.Fatal(err)
		}
		info, err := os.Lstat(e.home)
		must(t, err)
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatal("kept emulator test home is not private")
		}
		markerInfo, err := os.Lstat(marker)
		must(t, err)
		if !markerInfo.Mode().IsRegular() || markerInfo.Mode().Perm() != 0o600 {
			t.Fatal("emulator test marker is not a private file")
		}
		data, err := os.ReadFile(marker)
		must(t, err)
		if string(data) != "beam-atv\n" {
			t.Fatal("refusing a kept home not created by this test")
		}
	}
	physical, err := filepath.EvalSymlinks(e.home)
	must(t, err)
	if physical != e.home {
		t.Fatal("the emulator test home must not pass through symlinks")
	}
	must(t, filepath.WalkDir(e.home, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("the retained emulator home contains a symlink")
		}
		return nil
	}))
	if _, err := os.Lstat(filepath.Join(e.home, "run/no-bus")); !os.IsNotExist(err) {
		t.Fatal("the private desktop bus path must not exist")
	}
	for _, dir := range []string{"config", "config/beam", "config/beam/keys", "state", "state/beam", "cache", "data", "run"} {
		path := filepath.Join(e.home, dir)
		if err := os.Mkdir(path, 0o700); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		must(t, err)
		if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s is not a private directory", dir)
		}
	}
	conf := filepath.Join(e.home, "config/beam/config.toml")
	line := fmt.Sprintf("default = 'emulator'\n[tv.emulator]\nkind = 'androidtv'\nhost = '127.0.0.1'\napi_port = %d\npair_port = %d\n",
		api, pair)
	if _, err := os.Lstat(conf); os.IsNotExist(err) {
		must(t, os.WriteFile(conf, []byte(line), 0o600))
	} else {
		must(t, err)
	}
	e.checkConfig()
	bin, err := os.MkdirTemp(e.home, "install-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(bin)) })
	binary := explicitPath(t, "RIMOKON_BIN")
	src, err := openBeamArtifact(binary)
	must(t, err)
	defer src.Close()
	e.beam = filepath.Join(bin, "beam")
	dst, err := os.OpenFile(e.beam, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	must(t, err)
	defer dst.Close()
	_, err = io.Copy(dst, src)
	must(t, err)
	must(t, dst.Close())
	for _, name := range []string{"cast", "dlna"} {
		must(t, os.Symlink("beam", filepath.Join(bin, name)))
	}
	must(t, os.WriteFile(filepath.Join(bin, "tv-screen"), []byte("#!/bin/sh\necho '{}'\n"), 0o700))
	e.beamEnv = []string{"HOME=" + e.home, "PATH=" + bin, "BEAM_NO_DISCOVERY=1", "LANG=C.UTF-8",
		"XDG_CONFIG_HOME=" + filepath.Join(e.home, "config"), "XDG_STATE_HOME=" + filepath.Join(e.home, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(e.home, "cache"), "XDG_DATA_HOME=" + filepath.Join(e.home, "data"),
		"XDG_RUNTIME_DIR=" + filepath.Join(e.home, "run"),
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(e.home, "run/no-bus"),
		"DBUS_SYSTEM_BUS_ADDRESS=unix:path=" + filepath.Join(e.home, "run/no-bus")}
	return e
}

func validateConfig(text string, api, pair int) error {
	type receiver struct {
		Kind     string  `toml:"kind"`
		Host     string  `toml:"host"`
		APIPort  *int    `toml:"api_port"`
		PairPort *int    `toml:"pair_port"`
		MAC      *string `toml:"mac"`
	}
	var conf struct {
		Default string              `toml:"default"`
		TV      map[string]receiver `toml:"tv"`
	}
	if err := toml.NewDecoder(strings.NewReader(text)).DisallowUnknownFields().Decode(&conf); err != nil {
		return fmt.Errorf("unexpected emulator config")
	}
	tv, ok := conf.TV["emulator"]
	if conf.Default != "emulator" || !ok || len(conf.TV) != 1 || tv.Kind != "androidtv" || tv.Host != "127.0.0.1" {
		return fmt.Errorf("the only TV must be the loopback SDK emulator")
	}
	apiPort, pairPort := 6466, 6467
	if tv.APIPort != nil {
		apiPort = *tv.APIPort
	}
	if tv.PairPort != nil {
		pairPort = *tv.PairPort
	}
	if tv.MAC != nil && !regexp.MustCompile(`(?i)^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`).MatchString(*tv.MAC) {
		return fmt.Errorf("invalid emulator MAC")
	}
	if apiPort != api || pairPort != pair || api == pair {
		return fmt.Errorf("the config does not match the two emulator ports")
	}
	return nil
}

func (e *emulator) checkConfig() {
	e.t.Helper()
	conf := filepath.Join(e.home, "config/beam/config.toml")
	info, err := os.Lstat(conf)
	must(e.t, err)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		e.t.Fatal("emulator config is not a private regular file")
	}
	data, err := os.ReadFile(conf)
	must(e.t, err)
	must(e.t, validateConfig(string(data), port(e.t, "RIMOKON_ATV_API_PORT", 6466), port(e.t, "RIMOKON_ATV_PAIR_PORT", 6467)))
	// No read-only settings or learned overrides are needed here.
	learned := filepath.Join(e.home, "state/beam/learned")
	if info, err := os.Lstat(learned); err == nil {
		if !info.Mode().IsRegular() {
			e.t.Fatal("unexpected learned settings path")
		}
		data, err := os.ReadFile(learned)
		must(e.t, err)
		if strings.TrimSpace(string(data)) != "" {
			e.t.Fatal("unexpected learned settings in emulator home")
		}
	} else if !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
}

func (e *emulator) verify() {
	e.t.Helper()
	must(e.t, contract.CheckAndroidEmulatorNetwork())
	must(e.t, checkEmulatorIdentity(e.identity, verifyEmulator(e.t, e.cache)))
	verifyADBServer(e.t)
}

func (e *emulator) adbRun(args ...string) result {
	e.verify()
	if len(args) > 0 && args[0] == "emu" {
		_, err := consoleHome(e.cache)
		must(e.t, err)
	}
	return run(e.t, e.adbEnv, 60*time.Second, e.adb, append([]string{"-s", e.identity.serial}, args...)...)
}

func (e *emulator) shell(cmd string) string {
	return strings.ReplaceAll(e.adbRun("shell", cmd).ok(e.t), "\r", "")
}

func (e *emulator) command(args ...string) result {
	e.verify()
	e.checkConfig()
	return run(e.t, e.beamEnv, 120*time.Second, e.beam, args...)
}

func waitUntil(timeout time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func (e *emulator) wait(what string, timeout time.Duration, fn func() bool) {
	e.t.Helper()
	if !waitUntil(timeout, fn) {
		e.t.Fatalf("timed out waiting for %s", what)
	}
}

func match(text, pattern string) string {
	m := regexp.MustCompile(pattern).FindStringSubmatch(text)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func (e *emulator) front() string {
	return match(e.shell("dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity|ResumedActivity:'"), `\{\S+ \S+ ([\w.]+/[\w.$]+)`)
}
func (e *emulator) resumed() string     { pkg, _, _ := strings.Cut(e.front(), "/"); return pkg }
func (e *emulator) wakefulness() string { return match(e.shell("dumpsys power"), `mWakefulness=(\w+)`) }
func (e *emulator) active() bool {
	r := e.command("status")
	return r.code == 0 && regexp.MustCompile(`(?m)^power: +Active$`).MatchString(r.out)
}
func (e *emulator) openSettings() {
	e.shell("am start -a android.settings.SETTINGS")
	e.wait("Settings in front", 20*time.Second, func() bool { return e.resumed() == settings })
}
func (e *emulator) goHome() {
	e.shell("input keyevent KEYCODE_HOME")
	e.wait("the home screen", 20*time.Second, func() bool {
		f := strings.ToLower(e.front())
		return strings.Contains(f, "launcher") || strings.Contains(f, "home")
	})
}

type uiNode struct{ Resource, Text, Bounds, Class, Focused string }

func parseUI(text string) ([]uiNode, error) {
	d := xml.NewDecoder(strings.NewReader(text))
	var nodes []uiNode
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nodes, nil
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "node" {
			continue
		}
		var n uiNode
		for _, attr := range start.Attr {
			switch attr.Name.Local {
			case "resource-id":
				n.Resource = attr.Value
			case "text":
				n.Text = attr.Value
			case "bounds":
				n.Bounds = attr.Value
			case "class":
				n.Class = attr.Value
			case "focused":
				n.Focused = attr.Value
			}
		}
		nodes = append(nodes, n)
	}
}
func (e *emulator) ui() []uiNode {
	for i := 0; i < 5; i++ {
		r := e.adbRun("shell", "uiautomator dump /data/local/tmp/beam-test.xml")
		if r.code == 0 && strings.Contains(strings.ToLower(r.out), "dumped") {
			nodes, err := parseUI(e.shell("cat /data/local/tmp/beam-test.xml"))
			must(e.t, err)
			return nodes
		}
		time.Sleep(time.Second)
	}
	e.t.Fatal("uiautomator couldn't dump the screen")
	return nil
}

// openSearchField opens the home screen's search, with its text field in focus.
func (e *emulator) openSearchField() {
	e.t.Helper()
	e.goHome()
	e.shell("input keyevent KEYCODE_SEARCH")
	var field uiNode
	if !waitUntil(10*time.Second, func() bool {
		for _, n := range e.ui() {
			if n.Class == "android.widget.EditText" {
				field = n
				return true
			}
		}
		return false
	}) {
		e.t.Fatal("no text field after SEARCH")
	}
	bounds := regexp.MustCompile(`\d+`).FindAllString(field.Bounds, -1)
	if len(bounds) != 4 {
		e.t.Fatal("invalid input field bounds")
	}
	e.shell(fmt.Sprintf("input tap %d %d", (integer(e.t, bounds[0])+integer(e.t, bounds[2]))/2, (integer(e.t, bounds[1])+integer(e.t, bounds[3]))/2))
	e.wait("search editor to have focus", 20*time.Second, func() bool {
		return slices.ContainsFunc(e.ui(), func(n uiNode) bool { return n.Class == "android.widget.EditText" && n.Focused == "true" })
	})
}

func (e *emulator) fieldHas(text string) bool {
	return slices.ContainsFunc(e.ui(), func(n uiNode) bool {
		return n.Class == "android.widget.EditText" && strings.Contains(n.Text, text)
	})
}

// throughADB gives e's commands settings of their own, with network debugging on: the emulator's ADB port is
// the one after its console's. The checked settings and the kept pairing stay as they are.
func (e *emulator) throughADB() {
	e.t.Helper()
	dir, err := os.MkdirTemp(e.home, "adb-")
	must(e.t, err)
	e.t.Cleanup(func() { must(e.t, os.RemoveAll(dir)) })
	console, err := strconv.Atoi(strings.TrimPrefix(e.identity.serial, "emulator-"))
	must(e.t, err)
	from, to := filepath.Join(e.home, "config/beam"), filepath.Join(dir, "beam")
	must(e.t, os.MkdirAll(filepath.Join(to, "keys"), 0o700))
	for _, name := range []string{"config.toml", "keys/androidtv-cert.pem", "keys/androidtv-key.pem"} {
		data, err := os.ReadFile(filepath.Join(from, name))
		must(e.t, err)
		if name == "config.toml" { // [tv.emulator] is the last table (validateConfig: the only one)
			data = append(bytes.TrimRight(data, "\n"), fmt.Sprintf("\nadb = true\nadbport = %d\n", console+1)...)
		}
		must(e.t, os.WriteFile(filepath.Join(to, name), data, 0o600))
	}
	must(e.t, os.Symlink(e.adb, filepath.Join(dir, "adb")))
	e.beamEnv = append(slices.Clone(e.beamEnv), "XDG_CONFIG_HOME="+dir, "ADB_SERVER_SOCKET=tcp:127.0.0.1:5037",
		"PATH="+filepath.Dir(e.beam)+":"+dir)
	e.t.Cleanup(func() { e.adbRun("disconnect", fmt.Sprintf("127.0.0.1:%d", console+1)) })
}

type focusIdentity struct{ Resource, Text, Bounds string }

func focusedNode(nodes []uiNode) (focusIdentity, bool) {
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i].Focused == "true" {
			n := nodes[i]
			return focusIdentity{n.Resource, n.Text, n.Bounds}, true
		}
	}
	return focusIdentity{}, false
}

func (e *emulator) focused() (focusIdentity, bool) { return focusedNode(e.ui()) }

func installedPackage(output, pkg string) bool {
	return slices.Contains(strings.Fields(output), "package:"+pkg)
}

func pairCode(nodes []uiNode) string {
	full := regexp.MustCompile(`^[0-9A-F]{6}$`)
	single := regexp.MustCompile(`^[0-9A-F]$`)
	for _, n := range nodes {
		text := strings.ReplaceAll(strings.TrimSpace(n.Text), " ", "")
		if full.MatchString(text) {
			return text
		}
	}
	var run string
	for _, n := range nodes {
		text := strings.TrimSpace(n.Text)
		if single.MatchString(text) {
			run += text
		} else if text != "" {
			run = ""
		}
		if len(run) == 6 {
			return run
		}
	}
	return ""
}
func (e *emulator) pairingCode() string {
	var code string
	e.wait("pairing prompt on the emulator", 30*time.Second, func() bool {
		for _, opt := range []string{"--windows ", ""} {
			r := e.adbRun("shell", "uiautomator dump "+opt+"/data/local/tmp/beam-ui.xml")
			if r.code != 0 {
				continue
			}
			dump := e.adbRun("exec-out", "cat", "/data/local/tmp/beam-ui.xml")
			if dump.code != 0 {
				continue
			}
			// The pairing XML can include the PIN. Never include its contents in
			// failure output or put the code in a child process's arguments.
			nodes, err := parseUI(dump.out)
			if err == nil {
				code = pairCode(nodes)
				if code != "" {
					return true
				}
			}
		}
		return false
	})
	return code
}

// live collects process output continuously, with a deadline and cleanup.
type live struct {
	t        *testing.T
	cmd      *exec.Cmd
	pipe     io.WriteCloser
	mu       sync.Mutex
	out, err bytes.Buffer
	done     chan struct{}
	waitErr  error
	cancel   context.CancelFunc
}
type lockedWriter struct {
	mu  *sync.Mutex
	dst *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dst.Write(p)
}
func (e *emulator) live(args ...string) *live {
	e.verify()
	e.checkConfig()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	e.t.Cleanup(cancel)
	p := &live{t: e.t, cancel: cancel, done: make(chan struct{})}
	p.cmd = commandInGroup(ctx, e.beam, args...)
	p.cmd.Env = e.beamEnv
	var err error
	p.pipe, err = p.cmd.StdinPipe()
	must(e.t, err)
	p.cmd.Stdout = lockedWriter{&p.mu, &p.out}
	p.cmd.Stderr = lockedWriter{&p.mu, &p.err}
	must(e.t, p.cmd.Start())
	go func() { p.waitErr = p.cmd.Wait(); close(p.done) }()
	e.t.Cleanup(func() { p.cancel(); <-p.done })
	return p
}
func (p *live) text() string { p.mu.Lock(); defer p.mu.Unlock(); return p.out.String() }
func (p *live) wait(what string, pred func(string) bool) {
	p.t.Helper()
	deadline := time.NewTimer(time.Minute)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		if pred(p.text()) {
			return
		}
		select {
		case <-p.done:
			if pred(p.text()) {
				return
			}
			p.t.Fatalf("live command ended before %s: %v", what, p.waitErr)
		case <-deadline.C:
			p.t.Fatalf("live command didn't say %s", what)
		case <-tick.C:
		}
	}
}
func (p *live) send(line string) {
	p.t.Helper()
	_, err := io.WriteString(p.pipe, line+"\n")
	must(p.t, err)
}
func (p *live) finish() {
	p.t.Helper()
	if err := p.pipe.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		p.t.Fatal(err)
	}
	select {
	case <-p.done:
		if p.waitErr != nil {
			p.t.Fatal("live command failed:", p.waitErr)
		}
	case <-time.After(30 * time.Second):
		p.cancel()
		<-p.done
		p.t.Fatal("live command didn't end")
	}
}
func (e *emulator) paired() {
	if e.wakefulness() != "Awake" {
		e.shell("input keyevent KEYCODE_WAKEUP")
	}
	key := filepath.Join(e.home, "config/beam/keys/androidtv-cert.pem")
	if _, err := os.Stat(key); err == nil && e.active() {
		return
	}
	if os.Getenv("RIMOKON_ANDROID_EMULATOR_REUSE_ONLY") == "1" {
		e.t.Fatal("the existing emulator pairing could not be reused")
	}
	p := e.live("tv", "pair")
	p.wait("code prompt", func(s string) bool { return strings.Contains(s, "code:") })
	p.send(e.pairingCode())
	p.wait("successful pairing", func(s string) bool { return strings.Contains(s, "paired.") })
	p.finish()
	e.checkConfig()
	for _, name := range []string{"androidtv-cert.pem", "androidtv-key.pem"} {
		info, err := os.Lstat(filepath.Join(e.home, "config/beam/keys", name))
		must(e.t, err)
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			e.t.Fatal("pairing did not save a private certificate and key")
		}
	}
}

func (e *emulator) musicVolume() (int, bool) {
	out := e.shell("dumpsys audio")
	_, block, ok := strings.Cut(out, "- STREAM_MUSIC:")
	if !ok {
		e.t.Fatal("audio service has no music stream")
	}
	block, _, _ = strings.Cut(block, "- STREAM_")
	index := match(block, `streamVolume:\s*(\d+)`)
	if index == "" {
		index = match(block, `Current: .*?\b(?:\d+ \(\w+\)|speaker): (\d+)`)
	}
	muted := match(block, `Muted: (\w+)`)
	if muted != "true" && muted != "false" {
		e.t.Fatal("the audio service did not report mute")
	}
	if index == "" {
		return -1, muted == "true"
	}
	return integer(e.t, index), muted == "true"
}
