package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Execute the actual workflow's module-loading script with no real package
// manager, device controls or sudo. The only adapter glob resolves into a
// scratch directory. Every external command is a fixture on the private PATH.
func TestVividWorkflowFindsTheRunningKernelsModule(t *testing.T) {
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
			want: []string{"readlink -f /sys/class/cec/cec1/device/driver"}, forbid: []string{"sudo chmod", "cec-ctl"}},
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
			mock := `#!/bin/bash
set -eu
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
  readlink)
    case "$*" in
      '-f /sys/class/cec/cec1/device/driver')
        if [[ "$ALIEN" == 1 ]]; then printf '/sys/bus/pci/drivers/physical\n'; else printf '/sys/bus/platform/drivers/vivid\n'; fi ;;
      '-f /sys/class/cec/cec0/device/driver') printf '/sys/bus/platform/drivers/vivid\n' ;;
      *) exit 96 ;;
    esac ;;
  ls|cec-ctl|sed) : ;;
  *) exit 98 ;;
esac
`
			for _, name := range []string{"bin/uname", "bin/modinfo", "bin/apt-cache", "bin/sudo", "bin/readlink", "bin/ls", "bin/cec-ctl", "bin/sed", ".github/apt-install.sh"} {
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
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", strings.ReplaceAll(script, "/dev/cec*", `"$ROOT/dev"/cec*`))
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + filepath.Join(root, "bin"), "ROOT=" + root, "KERNEL=" + tc.kernel, "PKG=" + tc.pkg,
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
				wantEnv = "BEAM_CEC_VIVID_ADAPTERS=" + filepath.Join(root, "dev/cec0") + " " + filepath.Join(root, "dev/cec1") + "\n"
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

// The bus setup runs in a separate Actions step. Recheck its pinned adapter
// pair and the video node before the first CEC or video ioctl; an intervening
// replacement must fail even if initial vivid loading succeeded.
func TestVividWorkflowRechecksAdaptersBeforeControl(t *testing.T) {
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
	for _, tc := range []struct {
		name, alien string
		wantFailure bool
	}{
		{"verified_pair", "", false}, {"replaced_cec", "cec1", true}, {"foreign_video", "video0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range []string{"cec0", "cec1", "trace"} {
				if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			mock := `#!/bin/bash
set -eu
name=${0##*/}
printf '%s %s\n' "$name" "$*" >> "$ROOT/trace"
case "$name" in
  readlink)
    if [[ -n "$ALIEN" && "$*" == *"/$ALIEN/"* ]]; then echo /sys/bus/pci/drivers/physical; else echo /sys/bus/platform/drivers/vivid; fi ;;
  cec-ctl)
    if [[ "$*" == *cec0 ]]; then echo vid-cap; else echo playback; fi ;;
  *) exit 98 ;;
esac
`
			bin := filepath.Join(root, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"readlink", "cec-ctl"} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(mock), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(grep, filepath.Join(bin, "grep")); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", strings.ReplaceAll(script, "/dev/cec*", `"$ROOT"/cec*`))
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + bin, "ROOT=" + root, "ALIEN=" + tc.alien, "BEAM_CEC_VIVID_ADAPTERS=/dev/cec0 /dev/cec1"}
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err != nil) != tc.wantFailure {
				t.Errorf("bus setup = %v, want failure %v: %s", err, tc.wantFailure, out)
			}
			trace, err := os.ReadFile(filepath.Join(root, "trace"))
			if err != nil {
				t.Fatal(err)
			}
			if controlled := strings.Contains(string(trace), "cec-ctl"); controlled == tc.wantFailure {
				t.Errorf("unverified controls or missing valid controls:\n%s", trace)
			}
		})
	}
}
