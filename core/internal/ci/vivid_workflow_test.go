package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Execute the actual workflow's module-loading script with no real package
// manager, device controls or sudo. The only adapter glob resolves into a
// scratch directory. Every external command is a fixture on the private PATH.
func TestVividWorkflowFindsTheRunningKernelsModule(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the real workflow uses Linux sysfs and GNU stat/readlink")
	}
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "cec")
	step := proofStep(t, job, "Load vivid (a virtual HDMI input and output, joined by a CEC bus)")
	_, script, found := strings.Cut(step, "        run: |\n")
	if !found {
		t.Fatal("missing loader script")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	readlink, err := exec.LookPath("readlink")
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.ReadFile("../../../.github/vivid-devices.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, kernel, pkg                                      string
		present, provides                                      bool
		installFails, modprobeFails, alienDriver, extraAdapter bool
		wantLoaded, wantFailure                                bool
		want, forbid                                           []string
	}{
		{name: "kernel7_module_already_included", kernel: "7.0.0-1020-azure", present: true, wantLoaded: true,
			want: []string{"modinfo vivid", "apt-install.sh v4l-utils", "sudo modprobe vivid"}, forbid: []string{"apt-cache show"}},
		{name: "older_module_already_included", kernel: "6.8.0-1077-azure", present: true, wantLoaded: true,
			want: []string{"modinfo vivid", "apt-install.sh v4l-utils", "sudo modprobe vivid"}, forbid: []string{"apt-cache show"}},
		{name: "older_kernel_extra_package", kernel: "6.8.0-1077-azure", pkg: "linux-modules-extra-6.8.0-1077-azure", provides: true, wantLoaded: true,
			want: []string{"apt-cache show linux-modules-extra-6.8.0-1077-azure", "apt-install.sh linux-modules-extra-6.8.0-1077-azure", "sudo modprobe vivid"}},
		{name: "consolidated_package_recovery", kernel: "7.0.0-1020-azure", pkg: "linux-modules-7.0.0-1020-azure", provides: true, wantLoaded: true,
			want: []string{"apt-cache show linux-modules-7.0.0-1020-azure", "apt-install.sh linux-modules-7.0.0-1020-azure", "sudo modprobe vivid"}, forbid: []string{"linux-modules-extra-"}},
		{name: "genuinely_absent", kernel: "7.0.0-1020-azure", want: []string{"apt-cache show linux-modules-7.0.0-1020-azure"}, forbid: []string{"sudo modprobe", "apt-install.sh v4l-utils"}},
		{name: "installed_package_has_no_module", kernel: "7.0.0-1020-azure", pkg: "linux-modules-7.0.0-1020-azure",
			want: []string{"apt-install.sh linux-modules-7.0.0-1020-azure"}, forbid: []string{"sudo modprobe"}},
		{name: "package_install_failed", kernel: "6.8.0-1077-azure", pkg: "linux-modules-extra-6.8.0-1077-azure", installFails: true, wantFailure: true,
			forbid: []string{"sudo modprobe"}},
		{name: "module_load_failed", kernel: "7.0.0-1020-azure", present: true, modprobeFails: true, wantFailure: true,
			want: []string{"sudo modprobe vivid"}, forbid: []string{"sudo chmod", "cec-ctl"}},
		{name: "non_virtual_adapter", kernel: "7.0.0-1020-azure", present: true, alienDriver: true, wantFailure: true,
			want: []string{"driver"}, forbid: []string{"sudo chmod", "cec-ctl"}},
		{name: "unexpected_third_adapter", kernel: "7.0.0-1020-azure", present: true, extraAdapter: true, wantFailure: true,
			forbid: []string{"sudo chmod", "cec-ctl"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"bin", "dev", ".github"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{"trace", "output", "env", "dev/cec0", "dev/cec1"} {
				if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			makeVividSysfs(t, root, tc.alienDriver)
			if err := os.Symlink(bash, filepath.Join(root, "bin/bash")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".github/vivid-devices.sh"), []byte(vividScratchPaths(string(helper))), 0700); err != nil {
				t.Fatal(err)
			}
			if tc.extraAdapter {
				if err := os.WriteFile(filepath.Join(root, "dev/cec2"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.present {
				if err := os.WriteFile(filepath.Join(root, "module"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			mock := "#!" + bash + "\n" + `set -eu
name=${0##*/}
printf '%s %s\n' "$name" "$*" >> "$ROOT/trace"
case "$name" in
  uname) printf '%s\n' "$KERNEL" ;;
  modinfo) [[ "$*" == vivid && -f "$ROOT/module" ]] ;;
  apt-cache) [[ "$*" == "show $PKG" && -n "$PKG" ]] ;;
  apt-install.sh)
    if [[ -n "$PKG" && "${1:-}" == "$PKG" ]]; then
      [[ "$INSTALL_FAILS" == 0 ]] || exit 9
      if [[ "$PROVIDES" == 1 ]]; then : > "$ROOT/module"; fi
    fi ;;
  sudo)
    case "$1" in
      modprobe) [[ "$LOAD_FAILS" == 0 ]] ;;
      chmod) : ;;
      *) exit 97 ;;
    esac ;;
  readlink) exec "$REAL_READLINK" "$@" ;;
  stat)
    case "${*: -1}" in
      */cec0) echo '21b6 1:101:ed:0' ;;
      */cec1) echo '21b6 1:102:ed:1' ;;
      */video0) echo '21b6 1:201:51:0' ;;
      *) exit 95 ;;
    esac ;;
  ls|cec-ctl|sed) : ;;
  *) exit 98 ;;
esac
`
			for _, name := range []string{"bin/uname", "bin/modinfo", "bin/apt-cache", "bin/sudo", "bin/readlink", "bin/stat", "bin/ls", "bin/cec-ctl", "bin/sed", ".github/apt-install.sh"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(mock), 0700); err != nil {
					t.Fatal(err)
				}
			}
			flag := func(value bool) string {
				if value {
					return "1"
				}
				return "0"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", vividScratchPaths(script))
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + filepath.Join(root, "bin"), "ROOT=" + root, "REAL_READLINK=" + readlink, "KERNEL=" + tc.kernel, "PKG=" + tc.pkg,
				"PROVIDES=" + flag(tc.provides), "INSTALL_FAILS=" + flag(tc.installFails), "LOAD_FAILS=" + flag(tc.modprobeFails), "ALIEN=" + flag(tc.alienDriver),
				"GITHUB_OUTPUT=" + filepath.Join(root, "output"), "GITHUB_ENV=" + filepath.Join(root, "env")}
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err != nil) != tc.wantFailure {
				t.Errorf("loader exit = %v, wantFailure %v: %s", err, tc.wantFailure, out)
			}
			result, err := os.ReadFile(filepath.Join(root, "output"))
			if err != nil {
				t.Fatal(err)
			}
			if (string(result) == "loaded=1\n") != tc.wantLoaded {
				t.Errorf("loaded = %q, want enabled %v: %s", result, tc.wantLoaded, out)
			}
			env, err := os.ReadFile(filepath.Join(root, "env"))
			if err != nil {
				t.Fatal(err)
			}
			wantEnv := ""
			if tc.wantLoaded {
				wantEnv = "RIMOKON_CEC_VIVID_IDENTITIES=" + filepath.Join(root, "dev/cec0") + "=1:101:ed:0 " + filepath.Join(root, "dev/cec1") + "=1:102:ed:1\n"
			}
			if string(env) != wantEnv {
				t.Errorf("pinned adapters = %q, want %q", env, wantEnv)
			}
			if !tc.wantFailure && !tc.wantLoaded && !strings.Contains(string(out), "::notice::") {
				t.Errorf("an unavailable module must have an explicit advisory: %s", out)
			}
			trace, err := os.ReadFile(filepath.Join(root, "trace"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(trace), want) {
					t.Errorf("missing %q from trace:\n%s", want, trace)
				}
			}
			for _, forbidden := range tc.forbid {
				if strings.Contains(string(trace), forbidden) {
					t.Errorf("unexpected %q in trace:\n%s", forbidden, trace)
				}
			}
		})
	}
}

// Real symlinks mirror Linux's CEC bus and video class, using a mock stat to
// represent character-device metadata. The scratch tree has no real device.
func makeVividSysfs(t *testing.T, root string, alien bool) {
	t.Helper()
	platform := filepath.Join(root, "sys/devices/platform/vivid.0")
	driver := filepath.Join(root, "sys/bus/platform/drivers/vivid")
	foreign := filepath.Join(root, "sys/bus/platform/drivers/physical")
	bus := filepath.Join(root, "sys/bus/cec/devices")
	chars := filepath.Join(root, "sys/dev/char")
	video := filepath.Join(root, "sys/class/video4linux")
	for _, dir := range []string{platform, driver, foreign, bus, chars, video} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(from, to string) {
		t.Helper()
		if err := os.Symlink(from, to); err != nil {
			t.Fatal(err)
		}
	}
	if alien {
		link(foreign, filepath.Join(platform, "driver"))
	} else {
		link(driver, filepath.Join(platform, "driver"))
	}
	for _, pair := range [][2]string{{"cec0", "237:0"}, {"cec1", "237:1"}, {"video4linux/video0", "81:0"}} {
		node := filepath.Join(platform, pair[0])
		if err := os.MkdirAll(node, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(node, "dev"), []byte(pair[1]+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		link(node, filepath.Join(chars, pair[1]))
		if name := filepath.Base(node); name == "video0" {
			link(node, filepath.Join(video, name))
			link(platform, filepath.Join(node, "device"))
		} else {
			link(node, filepath.Join(bus, name))
		}
	}
}

func vividScratchPaths(script string) string {
	// Do not grant the helper configurable sysfs/device roots in CI. Only
	// this scratch copy redirects its fixed paths, with a private PATH.
	return strings.NewReplacer("/dev/null", "/dev/null", "/sys/", "$ROOT/sys/", "/dev/", "$ROOT/dev/").Replace(script)
}

// The bus setup runs in a separate Actions step. Recheck its pinned adapter
// pair and the video node before the first CEC or video ioctl; an intervening
// replacement must fail even if initial vivid loading succeeded.
func TestVividWorkflowRechecksAdaptersBeforeControl(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the real workflow uses Linux sysfs and GNU stat/readlink")
	}
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "cec")
	step := proofStep(t, job, "A TV on the bus")
	_, script, found := strings.Cut(step, "        run: |\n")
	if !found {
		t.Fatal("missing bus setup")
	}
	script, _, found = strings.Cut(script, "          # newer kernels")
	if !found {
		t.Fatal("missing adapter setup before bus controls")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Fatal(err)
	}
	readlink, err := exec.LookPath("readlink")
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.ReadFile("../../../.github/vivid-devices.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"verified_pair", "foreign_cec_driver", "foreign_video", "replaced_inode", "wrong_file_type", "wrong_device_number", "wrong_char_link", "missing_bus_link", "other_hardware", "missing_pin"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"dev", "bin", ".github"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{"dev/cec0", "dev/cec1", "dev/video0", "trace"} {
				if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			makeVividSysfs(t, root, name == "foreign_cec_driver")
			// Real scratch symlink mutations, no mknod, device opens or kernel changes.
			switch name {
			case "foreign_video":
				link := filepath.Join(root, "sys/devices/platform/vivid.0/video4linux/video0/device")
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, "sys/bus/platform/drivers/physical"), link); err != nil {
					t.Fatal(err)
				}
			case "wrong_char_link":
				link := filepath.Join(root, "sys/dev/char/237:1")
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, "sys/devices/platform/vivid.0/cec0"), link); err != nil {
					t.Fatal(err)
				}
			case "missing_bus_link":
				if err := os.Remove(filepath.Join(root, "sys/bus/cec/devices/cec1")); err != nil {
					t.Fatal(err)
				}
			case "other_hardware":
				if err := os.WriteFile(filepath.Join(root, "dev/ttyUSB0"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			mock := "#!" + bash + "\n" + `set -eu
name=${0##*/}
printf '%s %s\n' "$name" "$*" >> "$ROOT/trace"
case "$name" in
  readlink) exec "$REAL_READLINK" "$@" ;;
  stat)
    case "${*: -1}" in
      */cec0) echo '21b6 1:101:ed:0' ;;
      */cec1)
        case "$FAIL" in
          replaced_inode) echo '21b6 1:999:ed:1' ;;
          wrong_file_type) echo '81a4 1:102:ed:1' ;;
          wrong_device_number) echo '21b6 1:102:ed:2' ;;
          *) echo '21b6 1:102:ed:1' ;;
        esac ;;
      */video0) echo '21b6 1:201:51:0' ;;
      *) exit 95 ;;
    esac ;;
  cec-ctl)
    if [[ "$*" == *cec0 ]]; then echo vid-cap; else echo playback; fi ;;
  *) exit 98 ;;
esac
`
			bin := filepath.Join(root, "bin")
			for _, exe := range []string{"readlink", "stat", "cec-ctl"} {
				if err := os.WriteFile(filepath.Join(bin, exe), []byte(mock), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for exe, path := range map[string]string{"bash": bash, "grep": grep} {
				if err := os.Symlink(path, filepath.Join(bin, exe)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, ".github/vivid-devices.sh"), []byte(vividScratchPaths(string(helper))), 0700); err != nil {
				t.Fatal(err)
			}
			pins := filepath.Join(root, "dev/cec0") + "=1:101:ed:0 " + filepath.Join(root, "dev/cec1") + "=1:102:ed:1"
			if name == "missing_pin" {
				pins = ""
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", vividScratchPaths(script))
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + bin, "ROOT=" + root, "REAL_READLINK=" + readlink, "FAIL=" + name, "RIMOKON_CEC_VIVID_IDENTITIES=" + pins}
			out, err := cmd.CombinedOutput()
			wantFailure := name != "verified_pair"
			if ctx.Err() != nil || (err != nil) != wantFailure {
				t.Errorf("bus setup = %v, want failure %v: %s", err, wantFailure, out)
			}
			trace, err := os.ReadFile(filepath.Join(root, "trace"))
			if err != nil {
				t.Fatal(err)
			}
			if controlled := strings.Contains(string(trace), "cec-ctl"); controlled == wantFailure {
				t.Errorf("unverified controls or missing valid controls:\n%s", trace)
			}
		})
	}
}
