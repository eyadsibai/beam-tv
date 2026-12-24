package ci

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Exercise own-network.sh using only dummy programs. The fake outer namespace
// runs its actual inner shell body after redirecting exactly the reservation
// file to a scratch path. No real unshare, ip or /proc writes occur.
func TestOwnNetworkRequired(t *testing.T) {
	for _, tc := range []struct {
		name, required                  string
		probe, outer, ip, payload, code int
		badReservation                  bool
		want                            string
	}{
		{name: "strict_success", required: "1", want: "probe\nouter\nip\ndrop\npayload:fixture argument\n"},
		{name: "denied_strict", required: "1", probe: 43, code: 1, want: "probe\n"},
		{name: "denied_manual", probe: 43, want: "probe\npayload:fixture argument\n"},
		{name: "denied_explicit_optional", required: "0", probe: 43, payload: 37, code: 37, want: "probe\npayload:fixture argument\n"},
		{name: "unknown_required_fails_closed", required: "yes", probe: 43, code: 1, want: "probe\n"},
		{name: "namespace_creation_fails", required: "1", outer: 41, code: 41, want: "probe\nouter\n"},
		{name: "loopback_setup_fails", required: "1", ip: 42, code: 42, want: "probe\nouter\nip\n"},
		{name: "reserved_ports_fail", required: "1", badReservation: true, code: -1, want: "probe\nouter\nip\n"},
		{name: "payload_status", required: "1", payload: 37, code: 37, want: "probe\nouter\nip\ndrop\npayload:fixture argument\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tools := packagingTools(t, "bash", "sh", "id")
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -euo pipefail\n"
			receipt, reservation := filepath.Join(root, "calls"), filepath.Join(root, "reserved")
			testFile(t, receipt, "", 0o600)
			if tc.badReservation {
				packagingMkdir(t, reservation)
			}
			testFile(t, filepath.Join(tools, "mock-unshare"), shell+`if [[ "$*" == "--user --map-root-user --net true" ]]; then
  printf 'probe\n' >>"$RECEIPT"
  exit "$PROBE_STATUS"
fi
if [[ "$#" -ge 8 && "$1 $2 $3 $4 $5 $6" == "--user --map-root-user --net -- sh -euc" ]]; then
  printf 'outer\n' >>"$RECEIPT"
  (( OUTER_STATUS == 0 )) || exit "$OUTER_STATUS"
  source=$7
  original=/proc/sys/net/ipv4/ip_local_reserved_ports
  [[ "$source" == *"$original"* ]] || exit 91
  replacement='"$RESERVATION"'
  source=${source//"$original"/"$replacement"}
  [[ "$source" != *"$original"* ]] || exit 92
  shift 7
  exec sh -euc "$source" "$@"
fi
if [[ "$#" -ge 5 && "$1" == --user && "$2" == --map-user=* && "$3" == --map-group=* && "$4" == -- ]]; then
  printf 'drop\n' >>"$RECEIPT"
  [[ $(<"$RESERVATION") == 36866,47984,47989,47990,48010 ]] || exit 93
  shift 4
  exec "$@"
fi
exit 94
`, 0o700)
			testFile(t, filepath.Join(tools, "mock-ip"), shell+`[[ "$*" == "link set lo up" ]] || exit 95
printf 'ip\n' >>"$RECEIPT"
exit "$IP_STATUS"
`, 0o700)
			testFile(t, filepath.Join(tools, "payload"), shell+`printf 'payload:%s\n' "$*" >>"$RECEIPT"
exit "$PAYLOAD_STATUS"
`, 0o700)
			env := []string{"SCRIPT=" + filepath.Join(packagingRoot(t), "tests", "own-network.sh"),
				"UNSHARE=" + filepath.Join(tools, "mock-unshare"), "IP=" + filepath.Join(tools, "mock-ip"),
				"PAYLOAD=" + filepath.Join(tools, "payload"), "RECEIPT=" + receipt, "RESERVATION=" + reservation,
				"PROBE_STATUS=" + strconv.Itoa(tc.probe), "OUTER_STATUS=" + strconv.Itoa(tc.outer),
				"IP_STATUS=" + strconv.Itoa(tc.ip), "PAYLOAD_STATUS=" + strconv.Itoa(tc.payload)}
			if tc.required != "" {
				env = append(env, "RIMOKON_TEST_OWN_NETWORK="+tc.required)
			}
			result := runPackaging(t, root, tools, env, false, "-c", `exec sh "$SCRIPT" "$PAYLOAD" "fixture argument"`)
			if (tc.code < 0 && result.code == 0) || (tc.code >= 0 && result.code != tc.code) {
				t.Errorf("own-network status: %+v; want %d", result, tc.code)
			}
			if tc.probe != 0 && !strings.Contains(result.err, "the reserved ports aren't kept free") {
				t.Errorf("missing unavailable namespace explanation: %q", result.err)
			}
			if got := packagingRead(t, receipt); got != tc.want {
				t.Errorf("command order = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNixCheckedArtifactRequiresOwnNetwork(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	phase := ciNixCheckPhase(t)
	ciWorkflowContains(t, "Nix wrapper network",
		phase, "ownNetwork = lib.optionalString stdenvNoCC.hostPlatform.isLinux\n"+
			"              \"RIMOKON_TEST_OWN_NETWORK=1 UNSHARE=${util-linux}/bin/unshare IP=${iproute2}/bin/ip sh tests/own-network.sh\";")
	// The check runs the default package's own phases, from the same source with the real shell
	// helper, against the same beam-core: only the installed one leaves the tests out.
	_, wrapper, found := strings.Cut(flake, "\n      package = ")
	if !found {
		t.Fatal("Nix wrapper derivation is missing")
	}
	wrapper, _, _ = strings.Cut(wrapper, "\n      darwinCoreChecks = ")
	ciWorkflowContains(t, "Nix checked wrapper", wrapper, "src = lib.cleanSource ./.;", "doCheck = tested;")
	ciWorkflowExcludes(t, "Nix checked wrapper", wrapper, "doCheck = false;", "doCheck = true;", "|| true")
	ciWorkflowContains(t, "Nix output identity", flake,
		"default = rimokon;", "beam-tv = rimokon;",
		"beam-core = pkgs.callPackage beamCore { tested = true; };",
		"beam-tv = pkgs.callPackage package {\n          beam-core = self.packages.${pkgs.stdenv.hostPlatform.system}.beam-core;\n          tested = true;\n        };")
	// Built at the same time, the two suites would slow each other down, and many tests go by the clock
	ciWorkflowContains(t, "Nix flake check", nixJob(t), "nix flake check --all-systems --max-jobs 1 ")

	// The independent native unit and full packaged contract commands must
	// require the outer or inner private network on Linux, respectively.
	unit, full := 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(phase, "\\\n", " "), "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "${go}/bin/go -C core test") {
			continue
		}
		if strings.Contains(line, "./internal/contract/...") {
			full++
			ciWorkflowContains(t, "Nix full contracts", line, "RIMOKON_BIN=${beam-core}/bin/beam", "RIMOKON_TEST_OWN_NETWORK=1", "RIMOKON_CONTRACT_STRICT=1")
		} else {
			unit++
			if !strings.HasPrefix(line, "${ownNetwork} ") {
				t.Errorf("Nix unit command misses own-network: %q", line)
			}
		}
	}
	if unit == 0 || full != 1 {
		t.Errorf("Nix wrapper checks: %d unit commands, %d full contract commands", unit, full)
	}
}

func TestNixCachedCheckedArtifactStillRuns(t *testing.T) {
	step := proofStep(t, nixJob(t), "nix build .#default")
	script := ciWorkflowScript(t, step)
	const buildCommand = "nix build .#default\n"
	if !strings.HasPrefix(script, "set -o pipefail\n"+buildCommand) {
		t.Error("must propagate failing pipeline commands and build the package that people install before testing it")
	}
	ciWorkflowExcludes(t, "Nix packaged check", step, "nix log", "continue-on-error:", "        if:", " | grep -q", " | grep -Fq")
	const oldCalls = "beam:help\ncast:--help\ndlna:--help\ntv-screen:--help\nbeam:--complete tvs\nbeam:--complete speakers\nbeam:tvs\nbeam:youtube search rain\nbeam:youtube search rain\n"
	const calls = oldCalls + "beam:remote --window --check\nopen-window:remote --check\n"
	for _, tc := range []struct {
		name                     string
		build, log               int
		missing, broken, verbose bool
		missingApp, wrongAlias   bool
		retired                  string
	}{
		{name: "cached_without_log", log: 1},
		{name: "uncached"},
		{name: "build_failure_even_with_stale_result", build: 37},
		{name: "missing_artifact", missing: true},
		{name: "broken_artifact", broken: true},
		{name: "verbose_help", verbose: true},
		{name: "missing_app", missingApp: true},
		{name: "wrong_app_alias", wrongAlias: true},
		{name: "retired_wrapper", retired: "bin"},
		{name: "retired_private_link", retired: "lib/beam-tv/bin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			receipt := filepath.Join(root, "calls")
			testFile(t, receipt, "", 0o600)
			tools := packagingTools(t, "bash", "grep", "readlink", "mktemp", "mkdir", "rm", "cat", "chmod")
			shell := "#!" + filepath.Join(tools, "bash") + "\nset -euo pipefail\n"
			testFile(t, filepath.Join(tools, "nix"), shell+`printf 'nix:%s\n' "$*" >>"$RECEIPT"
case "$1" in
  build) exit "$BUILD_STATUS" ;;
  log) if (( LOG_STATUS == 0 )); then printf 'successful check log\n'; fi; exit "$LOG_STATUS" ;;
  *) exit 91 ;;
esac
`, 0o700)
			if !tc.missing {
				bin, lib := filepath.Join(root, "result", "bin"), filepath.Join(root, "result", "lib", "beam-tv", "bin")
				packagingMkdir(t, bin)
				packagingMkdir(t, lib)
				toolScript := shell + `name=${0##*/}
printf '%s:%s\n' "$name" "$*" >>"$RECEIPT"
case "$name:$*" in
  beam:help)
    printf 'rimokon help <command>\n'
    [[ "$BROKEN" != 1 ]] || exit 47
    if [[ "$VERBOSE_HELP" == 1 ]]; then
      for ((i=0; i<10000; i++)); do printf 'help output after the matching line\n'; done
    fi ;;
  cast:--help) printf 'cast play\n' ;;
  dlna:--help) printf 'dlna seek\n' ;;
  tv-screen:--help|'beam:--complete tvs'|'beam:--complete speakers'|beam:tvs) ;;
  'beam:youtube search rain')
    if command -v yt-dlp >/dev/null; then printf '{"title": "Rain"}\n'
    else printf 'YouTube search needs yt-dlp\n' >&2; exit 1; fi ;;
  'beam:remote --window --check'|'open-window:remote --check')
    qs=$(command -v qs) || exit 1
    printf 'the remote window opens with %s\n' "$qs" ;;
  *) exit 92 ;;
esac
`
				for _, tool := range []string{"beam", "cast", "dlna", "tv-screen"} {
					testFile(t, filepath.Join(bin, tool), toolScript, 0o700)
					if tool != "beam" {
						if err := os.Symlink("beam", filepath.Join(lib, tool)); err != nil {
							t.Fatal(err)
						}
					}
				}
				testFile(t, filepath.Join(lib, "beam"), toolScript, 0o700)
				if !tc.missingApp {
					app := filepath.Join(root, "result", "share", "beam-tv", "apps", "linux")
					packagingMkdir(t, app)
					testFile(t, filepath.Join(app, "shell.qml"), "// synthetic app source\n", 0o644)
					target := "../../../../lib/beam-tv/bin/beam"
					if tc.wrongAlias {
						target = "../../../../bin/beam"
					}
					if err := os.Symlink(target, filepath.Join(app, "open-window")); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.retired != "" {
				if err := os.Symlink("missing", filepath.Join(root, "result", tc.retired, "beam-core")); err != nil {
					t.Fatal(err)
				}
			}
			broken := "0"
			if tc.broken {
				broken = "1"
			}
			verbose := "0"
			if tc.verbose {
				verbose = "1"
			}
			env := []string{"RECEIPT=" + receipt, "TMPDIR=" + root, "BUILD_STATUS=" + strconv.Itoa(tc.build),
				"LOG_STATUS=" + strconv.Itoa(tc.log), "BROKEN=" + broken, "VERBOSE_HELP=" + verbose}
			// Match the workflow's unspecified shell (bash -e). Its own script
			// must enable pipefail rather than borrowing it from the fixture.
			result := runPackaging(t, root, tools, env, false, "-e", "-c", script)
			got := packagingRead(t, receipt)
			const buildReceipt = "nix:build .#default\n"
			switch {
			case tc.build != 0:
				if result.code != tc.build || got != buildReceipt {
					t.Errorf("failed check derivation reached stale artifact or swallowed status: %+v; %q", result, got)
				}
			case tc.missing:
				if result.code == 0 || got != buildReceipt {
					t.Errorf("missing artifact accepted: %+v; %q", result, got)
				}
			case tc.broken:
				if result.code != 47 || got != buildReceipt+"beam:help\n" {
					t.Errorf("broken artifact accepted: %+v; %q", result, got)
				}
			case tc.missingApp || tc.wrongAlias:
				if result.code == 0 || got != buildReceipt+oldCalls {
					t.Errorf("invalid Linux app package accepted or launched: %+v; %q", result, got)
				}
			case tc.retired != "":
				if result.code == 0 {
					t.Errorf("retired alias accepted: %+v; %q", result, got)
				}
			default:
				if result.code != 0 || got != buildReceipt+calls {
					t.Errorf("successful checked artifact did not execute every smoke command: %+v; %q", result, got)
				}
			}
		})
	}
}
