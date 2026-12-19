package ci

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func distroAssertionSource(t *testing.T) string {
	t.Helper()
	return packagingRead(t, filepath.Join(packagingRoot(t), "scripts", "distro-check"))
}

// Execute only the function declarations before the existing source guard.
// The container setup, package manager and installer entry point are never run.
func runDistroAssertion(t *testing.T, tools string, env []string, call string, args ...string) packagingResult {
	t.Helper()
	functions, _, found := strings.Cut(distroAssertionSource(t), `[[ ${BASH_SOURCE[0]} == "$0" ]] || return 0`)
	if !found {
		t.Fatal("distro-check lost its source guard")
	}
	return runPackaging(t, t.TempDir(), tools, append(env, "TMPDIR="+t.TempDir()), false,
		append([]string{"-euo", "pipefail", "-c", functions + "\n" + call, "fixture"}, args...)...)
}

func TestDistroAssertionsRunNativelyAfterRuntimeSmoke(t *testing.T) {
	script := distroAssertionSource(t)
	smoke := strings.Index(script, "grep -qx 'doctor exited 1'")
	tools := strings.Index(script, "\nprepare_assertion_tools \"$pm\"\n")
	doctor := strings.Index(script, "\ncheck_doctor_json /tmp/doctor.json\n")
	search := strings.Index(script, "\ncheck_simulator_search\n")
	beamSearch := strings.Index(script, `"$tools/beam" youtube search --on-tv rain`)
	if smoke < 0 || tools <= smoke || doctor <= tools || beamSearch <= doctor || search <= beamSearch {
		t.Error("assertion tools must be provisioned after the narrow-PATH smoke, then verify actual doctor and LG search output")
	}
	for _, old := range []string{"python3 - /tmp/doctor.json", "python3 - <<", "install -qq python3", "install -q python3"} {
		if strings.Contains(script, old) {
			t.Errorf("distro-check still requires the Python assertion %q", old)
		}
	}
}

const doctorProof = `{"checks":[{"title":"a TV","status":"fail","group":"setup"},{"title":"ffmpeg is installed","status":"ok","group":"tools"},{"title":"yt-dlp is optional","status":"warn","group":"tools"},{"title":"config","status":"ok","group":"setup"}]}`

func TestDistroDoctorNativeAssertion(t *testing.T) {
	for _, tc := range []struct{ name, body, failure string }{
		{"original", doctorProof, ""},
		{"extra failure", strings.Replace(doctorProof, `"title":"config","status":"ok"`, `"title":"config","status":"fail"`, 1), "unexpected doctor results"},
		{"missing failure", strings.Replace(doctorProof, `"status":"fail"`, `"status":"ok"`, 1), "unexpected doctor results"},
		{"wrong tool status", strings.Replace(doctorProof, `"status":"warn"`, `"status":"ok"`, 1), "unexpected doctor results"},
		{"extra tool", strings.Replace(doctorProof, `"title":"config","status":"ok","group":"setup"`, `"title":"extra","status":"ok","group":"tools"`, 1), "unexpected doctor results"},
		{"missing tool", strings.Replace(doctorProof, `"title":"yt-dlp is optional","status":"warn","group":"tools"`, `"title":"yt-dlp is optional","status":"warn","group":"setup"`, 1), "unexpected doctor results"},
		{"whitespace title", strings.Replace(doctorProof, "ffmpeg is installed", `  ffmpeg\tinstalled`, 1), ""},
		{"last tool entry wins", strings.Replace(doctorProof, `{"title":"yt-dlp`, `{"title":"ffmpeg prior","status":"fail","group":"tools"},{"title":"ffmpeg again","status":"ok","group":"tools"},{"title":"yt-dlp`, 1), "unexpected doctor results"},
		{"duplicate nonfailure tool", strings.Replace(doctorProof, `{"title":"yt-dlp`, `{"title":"ffmpeg prior","status":"warn","group":"tools"},{"title":"ffmpeg again","status":"ok","group":"tools"},{"title":"yt-dlp`, 1), ""},
		{"missing status", strings.Replace(doctorProof, `"status":"ok","group":"setup"`, `"group":"setup"`, 1), "doctor check"},
		{"missing group", strings.Replace(doctorProof, `,"group":"setup"`, "", 1), "doctor check"},
		{"empty tool title", strings.Replace(doctorProof, "ffmpeg is installed", "   ", 1), "doctor tool title"},
		{"missing checks", `{}`, "doctor checks"},
		{"not array", `{"checks":{}}`, "doctor checks"},
		{"empty input", "", "one doctor JSON object"},
		{"malformed JSON", "{\n::warning::fixture report line\n", "parse error"},
		{"two documents", doctorProof + "\n" + doctorProof, "one doctor JSON object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := filepath.Join(t.TempDir(), "doctor.json")
			if err := os.WriteFile(data, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			result := runDistroAssertion(t, packagingTools(t, "bash", "jq"), nil, `check_doctor_json "$1"`, data)
			if tc.failure != "" {
				if result.code == 0 || !strings.Contains(result.err, tc.failure) {
					t.Fatalf("doctor assertion = %+v, want error %q", result, tc.failure)
				}
				const marker = "distro-check: rejected doctor report (JSON-escaped):\n"
				_, report, found := strings.Cut(result.err, marker)
				var observed string
				if err := json.Unmarshal([]byte(report), &observed); !found || err != nil || observed != tc.body {
					t.Fatalf("missing exact escaped rejected report in %q: %v, observed %q", result.err, err, observed)
				}
				return
			}
			var proof struct {
				Fails []string          `json:"fails"`
				Tools map[string]string `json:"tools"`
			}
			if err := json.Unmarshal([]byte(result.out), &proof); result.code != 0 || err != nil || !slices.Equal(proof.Fails, []string{"a TV"}) || len(proof.Tools) != 2 || proof.Tools["ffmpeg"] != "ok" || proof.Tools["yt-dlp"] != "warn" {
				t.Fatalf("doctor assertion = %+v, decoded %+v (%v)", result, proof, err)
			}
		})
	}
}

func TestDistroRejectedReportPreservesValidationExit(t *testing.T) {
	for _, tc := range []struct {
		name, reportExit string
	}{
		{"report succeeds", "0"}, {"report fails", "7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := packagingTools(t, "bash")
			distroWriteTool(t, tools, "jq", `if [ "$1" = -Rs ]; then
    printf '%s\n' '"fixture"'; exit "$REPORT_EXIT"
fi
exit 42
`)
			got := runDistroAssertion(t, tools, []string{"REPORT_EXIT=" + tc.reportExit}, `check_doctor_json "$1"`, "fixture")
			if got.code != 42 || !strings.Contains(got.err, "rejected doctor report") || !strings.Contains(got.err, `"fixture"`) {
				t.Fatalf("expected escaped report and original jq exit 42: %+v", got)
			}
		})
	}
}

func distroWriteTool(t *testing.T, tools, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tools, name), []byte("#!"+filepath.Join(tools, "bash")+"\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestDistroAssertionToolsInstallOnlyWhatIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name, pm string
		present  []string
		want     string
		code     int
	}{
		{"both present", "apt", []string{"jq", "curl"}, "", 0},
		{"apt both missing", "apt", nil, "apt-get install -qq jq curl\n", 0},
		{"apt curl missing", "apt", []string{"jq"}, "apt-get install -qq curl\n", 0},
		{"dnf jq missing", "dnf", []string{"curl"}, "dnf install -q jq\n", 0},
		{"dnf failure", "dnf", nil, "dnf install -q jq curl\n", 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := packagingTools(t, "bash")
			trace := filepath.Join(t.TempDir(), "package")
			for _, tool := range tc.present {
				distroWriteTool(t, tools, tool, "exit 0\n")
			}
			// These are inert stand-ins, never the host package manager.
			for _, tool := range []string{"apt-get", "dnf"} {
				distroWriteTool(t, tools, tool, `printf '%s\n' "${0##*/} $*" > "$TRACE"; exit "$CODE"`)
			}
			code := "0"
			if tc.code != 0 {
				code = "9"
			}
			result := runDistroAssertion(t, tools, []string{"TRACE=" + trace, "CODE=" + code}, `prepare_assertion_tools "$1"`, tc.pm)
			data, err := os.ReadFile(trace)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if result.code != tc.code || string(data) != tc.want {
				t.Fatalf("tools assertion = %+v, package trace %q, want exit %d trace %q", result, data, tc.code, tc.want)
			}
		})
	}
}

func TestDistroSimulatorSearchNativeAssertion(t *testing.T) {
	for _, tc := range []struct {
		name, body, status, curlExit string
		ok                           bool
	}{
		{"rain", `{"youtube_search":"rain"}`, "200", "0", true},
		{"wrong search", `{"youtube_search":"snow"}`, "200", "0", false},
		{"missing search", `{}`, "200", "0", false},
		{"multiple documents", `{"youtube_search":"rain"} {"youtube_search":"rain"}`, "200", "0", false},
		{"malformed", `not JSON`, "200", "0", false},
		{"redirect", `{"youtube_search":"rain"}`, "302", "0", false},
		{"HTTP failure", `{"youtube_search":"rain"}`, "503", "22", false},
		{"curl failure", `{"youtube_search":"rain"}`, "200", "28", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := packagingTools(t, "bash", "jq", "mktemp", "rm")
			trace := filepath.Join(t.TempDir(), "curl")
			distroWriteTool(t, tools, "curl", `printf '%s\n' "$@" > "$TRACE"
while [ "$#" -gt 0 ]; do
    if [ "$1" = --output ]; then output=$2; shift; fi
    shift
done
[ -n "$output" ] || exit 99
printf '%s' "$BODY" > "$output"
printf '%s' "$HTTP_STATUS"
exit "$CURL_EXIT"
`)
			result := runDistroAssertion(t, tools, []string{"TRACE=" + trace, "BODY=" + tc.body, "HTTP_STATUS=" + tc.status, "CURL_EXIT=" + tc.curlExit}, "check_simulator_search")
			if (result.code == 0) != tc.ok {
				t.Fatalf("search assertion = %+v, want success %t", result, tc.ok)
			}
			args := strings.Split(strings.TrimSuffix(packagingRead(t, trace), "\n"), "\n")
			want := []string{"-q", "--fail", "--silent", "--show-error", "--max-time", "5", "--noproxy", "*", "--proto", "=http", "--output", "", "--write-out", "%{http_code}", "http://127.0.0.1:1817/_sim/state"}
			if len(args) == len(want) {
				want[11] = args[11]
			}
			if !slices.Equal(args, want) || want[11] == "" {
				t.Fatalf("curl arguments = %q, want %q", args, want)
			}
			if _, err := os.Stat(want[11]); !os.IsNotExist(err) {
				t.Fatalf("temporary HTTP body was retained: %v", err)
			}
		})
	}
}

// When the host has curl and can bind loopback, run real synthetic HTTP. The
// fixed production fixture URL is checked by the test wrapper and replaced
// only with this test's ephemeral listener, never another device or host.
func TestDistroSimulatorSearchRealLoopbackHTTP(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl itself is tested on the hosted distro runners")
	}
	curl, err = filepath.Abs(curl)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"rain", true}, {"redirect", false}, {"error", false}, {"timeout", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Skipf("loopback not available here: %v", err)
			}
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/_sim/state" {
					t.Errorf("unexpected HTTP request %s", r.URL.Path)
					http.Error(w, "unexpected path", http.StatusBadRequest)
					return
				}
				switch tc.name {
				case "redirect":
					w.Header().Set("Location", "/unexpected")
					w.WriteHeader(http.StatusFound)
				case "error":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "timeout":
					select {
					case <-r.Context().Done():
					case <-time.After(8 * time.Second):
					}
					return
				}
				_, _ = w.Write([]byte(`{"youtube_search":"rain"}`))
			}), ReadHeaderTimeout: 2 * time.Second}
			done := make(chan struct{})
			go func() { _ = server.Serve(listener); close(done) }()
			t.Cleanup(func() { _ = server.Close(); <-done })
			tools := packagingTools(t, "bash", "jq", "mktemp", "rm")
			wrapper := `args=("$@")
last=$((${#args[@]}-1))
[[ ${args[last]} == http://127.0.0.1:1817/_sim/state ]] || exit 99
args[last]="$FIXTURE_URL"
exec "$REAL_CURL" "${args[@]}"
`
			if err := os.WriteFile(filepath.Join(tools, "curl"), []byte("#!"+filepath.Join(tools, "bash")+"\n"+wrapper), 0700); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			result := runDistroAssertion(t, tools, []string{"REAL_CURL=" + curl, "FIXTURE_URL=http://" + listener.Addr().String() + "/_sim/state", "http_proxy=http://127.0.0.1:1"}, "check_simulator_search")
			if (result.code == 0) != tc.ok {
				t.Fatalf("HTTP search assertion = %+v, want success %t", result, tc.ok)
			}
			if tc.name == "timeout" && (result.code != 28 || time.Since(start) > 9*time.Second) {
				t.Fatalf("curl deadline was not enforced: %+v in %s", result, time.Since(start))
			}
		})
	}
}
