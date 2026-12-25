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

// A permission error listing the verified virtual video node used to be
// swallowed, leaving HDMI disconnected. cec-ctl can exit successfully even
// without a response. Run the actual workflow's bus setup with scratch-only
// tools, requiring both the selected hardware menu and real response proof.
func TestVividWorkflowRequiresConnectedBus(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "cec")
	step := proofStep(t, job, "--set-ctrl hdmi_000_0_is_connected_to=2")
	_, script, ok := strings.Cut(step, "        run: |\n")
	if !ok {
		t.Fatal("missing bus setup script")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Fatal(err)
	}
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		success, set bool
	}{
		{"connect", true, true}, {"old_kernel", true, false}, {"transient_ready", true, true},
		{"list_failed", false, false}, {"set_failed", false, true}, {"wrong_menu", false, false}, {"unrelated_menu", false, false},
		{"invalid_pa", false, true}, {"unallocated", false, true}, {"no_reply", false, true}, {"video_replaced_before_list", false, false}, {"video_replaced_before_set", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"bin", ".github"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{"trace", "env"} {
				if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			const pins = "/dev/cec0=1:101:ed:0 /dev/cec1=1:102:ed:1"
			helper := "#!" + bash + "\n" + `set -eu
case "$1" in
  cec) printf '%s\n' "$PINS" ;;
  video)
    calls=0
    if [[ -e "$ROOT/video-calls" ]]; then read -r calls < "$ROOT/video-calls"; fi
    calls=$((calls+1))
    echo "$calls" > "$ROOT/video-calls"
    if [[ "$FAIL" == video_replaced_before_list && $calls == 2 || "$FAIL" == video_replaced_before_set && $calls == 3 ]]; then
      echo /dev/video0=1:999:51:0
    else
      echo /dev/video0=1:201:51:0
    fi ;;
  *) exit 99 ;;
esac
`
			if err := os.WriteFile(filepath.Join(root, ".github/vivid-devices.sh"), []byte(helper), 0700); err != nil {
				t.Fatal(err)
			}
			mock := "#!" + bash + "\n" + `set -eu
name=${0##*/}
printf '%s %s\n' "$name" "$*" >> "$ROOT/trace"
case "$name" in
  sudo) PRIVILEGED=1 exec "$@" ;;
  v4l2-ctl)
    # The hosted runner cannot access video0 without sudo. Its metadata was
    # already verified before this tool would issue an ioctl.
    [[ ${PRIVILEGED:-0} == 1 ]] || { echo 'Failed to open /dev/video0: Permission denied' >&2; exit 13; }
    case "$*" in
      *--list-ctrls*)
        [[ "$FAIL" != list_failed ]] || exit 23
        if [[ "$FAIL" != old_kernel ]]; then
          echo 'hdmi_000_0_is_connected_to 0x00f0007f (menu) : min=0 max=2 default=0 value=0'
          echo '0: Test Pattern Generator'
          echo '1: None'
          if [[ "$FAIL" == wrong_menu || "$FAIL" == unrelated_menu ]]; then echo '2: Output HDMI 000-1'; else echo '2: Output HDMI 000-0'; fi
          if [[ "$FAIL" == unrelated_menu ]]; then
            echo 'other_control 0x00f0008f (menu) : min=0 max=2'
            echo '2: Output HDMI 000-0'
          fi
        else
          : > "$ROOT/connected"
        fi ;;
      *--set-ctrl*)
        [[ "$*" == '-d /dev/video0 --set-ctrl hdmi_000_0_is_connected_to=2' ]] || exit 22
        [[ "$FAIL" != set_failed ]] || exit 24
        : > "$ROOT/connected" ;;
      *) exit 88 ;;
    esac ;;
  cec-ctl)
    if [[ "$*" == *--give-device-power-status* ]]; then
      if [[ "$FAIL" == transient_ready && ! -e "$ROOT/probed" ]]; then
        : > "$ROOT/probed"; echo 'Physical Address : f.f.f.f'; echo 'Logical Address Mask : 0x0000'; exit 0
      fi
      if [[ ! -e "$ROOT/connected" || "$FAIL" == invalid_pa ]]; then echo 'Physical Address : f.f.f.f'; else echo 'Physical Address : 1.0.0.0'; fi
      if [[ ! -e "$ROOT/connected" || "$FAIL" == unallocated ]]; then echo 'Logical Address Mask : 0x0000'; else echo 'Logical Address Mask : 0x0010'; fi
      if [[ -e "$ROOT/connected" && "$FAIL" != no_reply ]]; then
        echo 'Received from TV (0):'
        echo 'REPORT_POWER_STATUS (0x90):'
      fi
    elif [[ "$*" == *cec0 ]]; then echo 'Adapter Name : vivid-000-vid-cap0'; else echo 'Adapter Name : vivid-000-vid-out0'; fi ;;
  timeout) [[ $1 == 5s ]]; shift; exec "$@" ;;
  nohup|sleep) : ;;
  *) exit 97 ;;
esac
`
			bin := filepath.Join(root, "bin")
			for _, exe := range []string{"sudo", "v4l2-ctl", "cec-ctl", "timeout", "nohup", "sleep"} {
				if err := os.WriteFile(filepath.Join(bin, exe), []byte(mock), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for exe, path := range map[string]string{"bash": bash, "grep": grep, "awk": awk} {
				if err := os.Symlink(path, filepath.Join(bin, exe)); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-e", "-c", script)
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + bin, "ROOT=" + root, "PINS=" + pins, "RIMOKON_CEC_VIVID_IDENTITIES=" + pins, "GITHUB_ENV=" + filepath.Join(root, "env"), "FAIL=" + tc.name}
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err == nil) != tc.success {
				t.Errorf("bus setup = %v, want success %v: %s", err, tc.success, out)
			}
			if tc.success && !strings.Contains(string(out), "REPORT_POWER_STATUS (0x90)") {
				t.Errorf("successful bus setup has no actual power response: %s", out)
			}
			trace, err := os.ReadFile(filepath.Join(root, "trace"))
			if err != nil {
				t.Fatal(err)
			}
			if set := strings.Contains(string(trace), "v4l2-ctl -d /dev/video0 --set-ctrl"); set != tc.set {
				t.Errorf("wrong set-ctrl execution:\n%s", trace)
			}
			if tc.name == "video_replaced_before_list" && strings.Contains(string(trace), "v4l2-ctl -d /dev/video0 --list-ctrls") {
				t.Errorf("replaced video opened by privileged list:\n%s", trace)
			}
			switch tc.name {
			case "list_failed", "set_failed", "wrong_menu", "unrelated_menu", "video_replaced_before_list", "video_replaced_before_set":
				if strings.Contains(string(trace), "--tv --osd-name") || strings.Contains(string(trace), "--playback --osd-name") {
					t.Errorf("configuration failure must stop before CEC setup:\n%s", trace)
				}
			}
			env, err := os.ReadFile(filepath.Join(root, "env"))
			if err != nil {
				t.Fatal(err)
			}
			if (string(env) == "CECTV_ADAPTER=/dev/cec1\n") != tc.success {
				t.Errorf("bus enabled = %q, want success %v", env, tc.success)
			}
		})
	}
}
