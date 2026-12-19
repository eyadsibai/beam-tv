package androidemulator

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestUIAndPairingCodeFixtures(t *testing.T) {
	text := `<?xml version="1.0"?><hierarchy><node class="android.widget.EditText" resource-id="box" bounds="[2,4][10,20]" focused="true" text="A&amp;B"/><node text="A9 B7 C3"/></hierarchy>`
	nodes, err := parseUI(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 || nodes[0] != (uiNode{Resource: "box", Text: "A&B", Bounds: "[2,4][10,20]", Class: "android.widget.EditText", Focused: "true"}) {
		t.Fatalf("unexpected UI nodes: %+v", nodes)
	}
	if got := pairCode(nodes); got != "A9B7C3" {
		t.Errorf("paired code = %q", got)
	}
	for _, tc := range []struct {
		nodes []uiNode
		want  string
	}{
		{[]uiNode{{Text: "A"}, {Text: ""}, {Text: "B"}, {Text: "C"}, {Text: "1"}, {Text: "2"}, {Text: "3"}}, "ABC123"},
		{[]uiNode{{Text: "A"}, {Text: "B"}, {Text: "C"}, {Text: "1"}, {Text: "2"}, {Text: "3"}, {Text: "FF00AB"}}, "FF00AB"},
		{[]uiNode{{Text: "abcdef"}, {Text: "12345"}, {Text: "A"}, {Text: "other"}, {Text: "BC123"}}, ""},
	} {
		if got := pairCode(tc.nodes); got != tc.want {
			t.Errorf("pairing code %q, want %q", got, tc.want)
		}
	}
}

func TestFocusedViewUsesOriginalIdentity(t *testing.T) {
	last := uiNode{Resource: "menu", Text: "Network", Bounds: "[0,0][100,50]", Class: "android.widget.TextView", Focused: "true"}
	first, ok := focusedNode([]uiNode{{Resource: "other", Focused: "true"}, last})
	if !ok {
		t.Fatal("focused view missing")
	}
	last.Class = "android.view.View"
	same, ok := focusedNode([]uiNode{last})
	if !ok || first != same {
		t.Error("class-only change must not count as a focus move")
	}
	last.Bounds = "[0,50][100,100]"
	moved, ok := focusedNode([]uiNode{last})
	if !ok || moved == same {
		t.Error("changed bounds must count as a focus move")
	}
	if _, ok := focusedNode([]uiNode{{Focused: "false"}}); ok {
		t.Error("unfocused nodes must not supply the focus")
	}
}

func TestInstalledPackageRequiresExactPackage(t *testing.T) {
	if installedPackage("package:"+youtube+".other\n", youtube) {
		t.Error("a similarly named package is not the installed YouTube app")
	}
	if !installedPackage("package:other\npackage:"+youtube+"\n", youtube) {
		t.Error("exact installed package not found")
	}
}

func TestBeamArtifactRequiresNativeExecutable(t *testing.T) {
	magic := []byte("\x7fELFfixture")
	for _, tc := range []struct {
		name string
		data []byte
		mode os.FileMode
		link bool
		okay bool
	}{
		{"native", magic, 0o700, false, true},
		{"shell", []byte("#!/bin/sh\nexit 0\n"), 0o700, false, false},
		{"non-executable", magic, 0o600, false, false},
		{"symlink", magic, 0o700, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "beam")
			if tc.link {
				target := filepath.Join(dir, "target")
				must(t, os.WriteFile(target, tc.data, tc.mode))
				must(t, os.Symlink(target, path))
			} else {
				must(t, os.WriteFile(path, tc.data, tc.mode))
			}
			artifact, err := openBeamArtifact(path)
			if artifact != nil {
				defer artifact.Close()
			}
			if (err == nil) != tc.okay {
				t.Fatalf("artifact accepted = %t, want %t: %v", err == nil, tc.okay, err)
			}
			if tc.okay {
				data, err := io.ReadAll(artifact)
				must(t, err)
				if !bytes.Equal(data, magic) {
					t.Error("validated artifact was not rewound before copying")
				}
			}
		})
	}
}

func fakeEmulatorProc(t *testing.T, procRoot string, pid int, start uint64, network string) {
	t.Helper()
	proc := filepath.Join(procRoot, fmt.Sprint(pid))
	must(t, os.MkdirAll(filepath.Join(proc, "ns"), 0o700))
	fields := []string{"S"}
	for range 18 {
		fields = append(fields, "0")
	}
	fields = append(fields, fmt.Sprint(start))
	stat := fmt.Sprintf("%d (qemu ) with spaces) %s\n", pid, strings.Join(fields, " "))
	must(t, os.WriteFile(filepath.Join(proc, "stat"), []byte(stat), 0o600))
	cmdline := strings.Join([]string{"/sdk/emulator/qemu-system-x86", "-avd", "beam-atv", "-port", "5584", ""}, "\x00")
	must(t, os.WriteFile(filepath.Join(proc, "cmdline"), []byte(cmdline), 0o600))
	if err := os.Remove(filepath.Join(proc, "ns/net")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	must(t, os.Symlink(network, filepath.Join(proc, "ns/net")))
}

func TestEmulatorIdentityRejectsSameSerialReplacement(t *testing.T) {
	cache, proc := t.TempDir(), t.TempDir()
	const network = "net:[41]"
	writePID := func(pid int) {
		must(t, os.WriteFile(filepath.Join(cache, "emulator.pid"), []byte(fmt.Sprintf("%d 5584\n", pid)), 0o600))
	}
	fakeEmulatorProc(t, proc, 123, 100, network)
	writePID(123)
	want, err := inspectEmulator(cache, proc, network)
	must(t, err)
	if want != (emulatorIdentity{123, 100, network, "emulator-5584"}) {
		t.Fatalf("incorrect recorded process identity: %+v", want)
	}
	if err := checkEmulatorIdentity(want, want); err != nil {
		t.Fatal(err)
	}
	// The same console serial can be re-used by a replacement process.
	fakeEmulatorProc(t, proc, 124, 200, network)
	writePID(124)
	replacement, err := inspectEmulator(cache, proc, network)
	must(t, err)
	if err := checkEmulatorIdentity(want, replacement); err == nil {
		t.Error("replacement PID accepted with matching console serial")
	}
	// The OS can re-use the old PID too; starttime distinguishes it.
	fakeEmulatorProc(t, proc, 123, 300, network)
	writePID(123)
	reused, err := inspectEmulator(cache, proc, network)
	must(t, err)
	if err := checkEmulatorIdentity(want, reused); err == nil {
		t.Error("reused PID accepted with matching console serial")
	}
	moved := want
	moved.network = "net:[42]"
	if err := checkEmulatorIdentity(want, moved); err == nil {
		t.Error("changed namespace accepted with matching console serial")
	}
	fakeEmulatorProc(t, proc, 123, 100, moved.network)
	if _, err := inspectEmulator(cache, proc, network); err == nil {
		t.Error("inspection accepted process outside the verified network")
	}
}

func TestEmulatorProcessStartRefusesMalformedStat(t *testing.T) {
	proc := t.TempDir()
	for _, raw := range []string{"123 qemu S", "123 (qemu) S 0 1", "123 (qemu) S " + strings.Repeat("0 ", 19)} {
		must(t, os.WriteFile(filepath.Join(proc, "stat"), []byte(raw), 0o600))
		if _, err := processStart(proc); err == nil {
			t.Errorf("accepted malformed process stat %q", raw)
		}
	}
}

func TestPipeEventsRequireCompleteValidJSON(t *testing.T) {
	ready := func(event map[string]any) bool { return event["ready"] == true }
	for _, tc := range []struct {
		name, output string
		found, fail  bool
	}{
		{"complete", "{\"ready\":true}\n", true, false},
		{"partial", "{\"ready\":true}", false, false},
		{"invalid complete", "not json\n{\"ready\":true}\n", false, true},
		{"invalid after match", "{\"ready\":true}\nnot json\n", false, true},
		{"null event", "null\n", false, true},
		{"blank lines", "\n{\"ready\":true}\n", true, false},
		{"other event", "{\"power\":\"Active\"}\n{\"ready\":true}", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			found, err := pipeEvent(tc.output, ready)
			if found != tc.found || (err != nil) != tc.fail {
				t.Errorf("event match = %t, %v; want match=%t error=%t", found, err, tc.found, tc.fail)
			}
		})
	}
}

func TestKeptEmulatorConfigRejectsOtherTargets(t *testing.T) {
	const good = "BEAM_TV=emulator\nBEAM_TV_emulator='androidtv 127.0.0.1 api_port=7001 pair_port=7002'\n"
	if err := validateConfig(good, 7001, 7002); err != nil {
		t.Fatal(err)
	}
	const defaults = "BEAM_TV=emulator\nBEAM_TV_emulator=\"androidtv 127.0.0.1\"\n"
	if err := validateConfig(defaults, 6466, 6467); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		good + "BEAM_TV_other='lg 192.0.2.20'\n",
		good + "ANDROIDTV_HOST=192.0.2.20\n",
		good + "BEAM_TV=emulator\n",
		good + "BEAM_TV_emulator='androidtv 127.0.0.1'\n",
		"BEAM_TV=emulator\nBEAM_TV_emulator='androidtv 127.0.0.1 api_port=7001 api_port=7001 pair_port=7002'\n",
		"BEAM_TV=emulator\nBEAM_TV_emulator='androidtv 192.0.2.20 api_port=7001 pair_port=7002'\n",
		"BEAM_TV=emulator\nBEAM_TV_emulator='lg 127.0.0.1 api_port=7001 pair_port=7002'\n",
		defaults,
	} {
		if err := validateConfig(bad, 7001, 7002); err == nil {
			t.Errorf("accepted unexpected config: %q", bad)
		}
	}
}

func TestSealedLoopbackGuard(t *testing.T) {
	if os.Getenv("BEAM_ANDROID_EMULATOR_GUARD_CHECK") != "1" {
		t.Skip("run explicitly inside a sealed loopback-only namespace")
	}
	if err := contract.CheckAndroidEmulatorNetwork(); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidGuardRejectsSyntheticTVNetwork(t *testing.T) {
	if os.Getenv("BEAM_LIVINGROOM") != "1" {
		t.Skip("run explicitly in the external synthetic TV namespace")
	}
	if err := contract.CheckEmulatorNetwork(); err != nil {
		t.Fatal(err)
	}
	if err := contract.CheckAndroidEmulatorNetwork(); err == nil || err.Error() != "the Android emulator test needs a network with only loopback" {
		t.Fatalf("the different synthetic TV layout wasn't rejected by the Android guard: %v", err)
	}
}

// The console's avd-name command terminates its name with CRLF, and the ADB
// frontend prints the response bytes (including the console status) verbatim.
func TestAVDConsoleReplyRequiresExactNameAndSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		want        bool
	}{
		{"console_crlf", "beam-atv\r\nOK\r\n", true},
		{"console_lf", "beam-atv\nOK\n", true},
		{"without_final_newline", "beam-atv\nOK", true},
		{"foreign", "some-other-avd\r\nOK\r\n", false},
		{"prefix", "beam-atv-other\nOK\n", false},
		{"no_status", "beam-atv\n", false},
		{"error_status", "beam-atv\nKO: command failed\n", false},
		{"extra_line", "beam-atv\nOK\nother\n", false},
		{"whitespace_name", " beam-atv\nOK\n", false},
		{"embedded_cr", "beam-\ratv\nOK\n", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := beamAVDReply(tc.reply); got != tc.want {
				t.Errorf("reply %q accepted = %v, want %v", tc.reply, got, tc.want)
			}
		})
	}
}

// Modern emulator redir-list lines include an address-family prefix and
// fixed-width port padding. The authenticated console also returns OK.
func TestForwardingConsoleReplyRequiresExactTwoIPv4Pairs(t *testing.T) {
	const legacy = "tcp:6466 => 6466\ntcp:6467 => 6467\nOK\n"
	const modern = "ipv4 tcp:6466  => 6466 \r\nipv4 tcp:6467  => 6467 \r\nOK\r\n"
	for _, tc := range []struct {
		name, reply string
		want        bool
	}{
		{"modern", modern, true}, {"legacy", legacy, true},
		{"wrong_guest", strings.Replace(modern, "=> 6466", "=> 6465", 1), false},
		{"wrong_host", strings.Replace(modern, "tcp:6466", "tcp:6465", 1), false},
		{"ipv6", strings.Replace(modern, "ipv4", "ipv6", 1), false},
		{"duplicate", strings.Replace(legacy, "OK\n", "tcp:6466 => 6466\nOK\n", 1), false},
		{"extra", strings.Replace(legacy, "OK\n", "tcp:1234 => 1234\nOK\n", 1), false},
		{"ko", strings.Replace(legacy, "OK", "KO: no auth", 1), false},
		{"missing_status", strings.TrimSuffix(legacy, "OK\n"), false},
		{"missing_pair", "tcp:6466 => 6466\nOK\n", false},
		{"none", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := beamForwardingReply(tc.reply, 6466, 6467); got != tc.want {
				t.Errorf("reply %q accepted = %v, want %v", tc.reply, got, tc.want)
			}
		})
	}
	if !beamForwardingReply("ipv4 tcp:16467 => 6467 \r\nipv4 tcp:16466 => 6466 \r\nOK\r\n", 16466, 16467) {
		t.Error("explicit forwarded ports must be supported in either order")
	}
}

func TestConsoleHomeRefusesUnownedOrUnreadableToken(t *testing.T) {
	for _, name := range []string{"private", "open_cache", "missing_home", "symlink_home", "open_home", "missing_token", "empty_token", "open_token", "symlink_token"} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			must(t, os.Chmod(cache, 0o700))
			if name == "open_cache" {
				must(t, os.Chmod(cache, 0755))
			}
			home := filepath.Join(cache, "android-home")
			if name != "missing_home" {
				if name == "symlink_home" {
					must(t, os.Symlink(t.TempDir(), home))
				} else {
					must(t, os.Mkdir(home, 0700))
				}
				if name == "open_home" {
					must(t, os.Chmod(home, 0755))
				}
				if name != "missing_token" {
					token := filepath.Join(home, ".emulator_console_auth_token")
					data := []byte("fixture-token")
					if name == "empty_token" {
						data = nil
					}
					if name == "symlink_token" {
						target := filepath.Join(cache, "outside-token")
						must(t, os.WriteFile(target, data, 0600))
						must(t, os.Symlink(target, token))
					} else {
						must(t, os.WriteFile(token, data, 0600))
					}
					if name == "open_token" {
						must(t, os.Chmod(token, 0644))
					}
				}
			}
			got, err := consoleHome(cache)
			if name == "private" {
				if err != nil || got != home {
					t.Errorf("private console home refused: %q %v", got, err)
				}
			} else if err == nil {
				t.Errorf("unsafe %s accepted", name)
			}
		})
	}
}
