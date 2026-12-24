//go:build linux || darwin

package lg

import (
	"crypto/sha256"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const moonlightID = "com.limelight.webos"
const moonlightPackage = "test moonlight ipk"
const moonlightFile = "com.limelight.webos_1.6.36_arm.ipk"

func moonlightSSH(args []string) int {
	if len(args) < 2 {
		return 2
	}
	host := strings.TrimPrefix(args[len(args)-2], "prisoner@")
	if !net.ParseIP(host).IsLoopback() {
		return 2
	}
	if os.Getenv("CHECK_KNOWN_HOSTS") != "" {
		if !slices.Contains(args, "StrictHostKeyChecking=accept-new") ||
			!slices.Contains(args, `UserKnownHostsFile="`+os.Getenv("CHECK_KNOWN_HOSTS")+`"`) {
			fmt.Fprintln(os.Stderr, "expected one quoted known-hosts path and accept-new")
			return 255
		}
	}
	if diagnostic := os.Getenv("SSH_DIAGNOSTIC"); diagnostic != "" {
		fmt.Fprintln(os.Stderr, diagnostic)
		return 255
	}
	req, err := http.NewRequest("POST", "http://"+host+":1817/_sim/devmode-ssh", os.Stdin)
	if err != nil {
		return 2
	}
	req.Header.Set("X-SSH-Command", args[len(args)-1])
	client := &http.Client{Transport: &http.Transport{}}
	resp, err := client.Do(req)
	if err != nil {
		return 255
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 255
	}
	_, err = io.Copy(os.Stdout, resp.Body)
	if err != nil {
		return 255
	}
	if resp.Header.Get("X-SSH-Hang") == "1" {
		time.Sleep(2 * time.Minute)
	}
	return 0
}

func moonlightRepo(t *testing.T, h *home, mode string) *home {
	t.Helper()
	digest := sha256.Sum256([]byte(moonlightPackage))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			fmt.Fprintf(w, `{"id":%q,"version":"1.6.36","ipkUrl":%q,"ipkHash":{"sha256":"%x"}}`, moonlightID, moonlightFile, digest)
		case "/" + moonlightFile:
			switch mode {
			case "download":
				http.Error(w, "unavailable", 503)
			case "checksum":
				io.WriteString(w, "wrong bytes")
			case "insecure redirect":
				http.Redirect(w, r, "http://127.0.0.1/moonlight.ipk", http.StatusFound)
			default:
				io.WriteString(w, moonlightPackage)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	h.File("repo-ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), 0o600)
	return h.with("BEAM_TEST_MOONLIGHT_MANIFEST_URL="+server.URL+"/manifest.json", "BEAM_TEST_MOONLIGHT_CA_FILE="+h.Path("repo-ca.pem"))
}

func moonlightHome(t *testing.T, repoMode string) *home {
	h := newTV(t)
	h.Install("ssh")
	must(t, os.MkdirAll(h.Path(".webos/ose"), 0o700))
	must(t, os.MkdirAll(h.Path(".ssh"), 0o700))
	h.File(".webos/ose/novacom-devices.json", fmt.Sprintf(`[{"host":%q,"privateKey":"tv_key"}]`, h.host), 0o600)
	h.File(".ssh/tv_key", "fake private key", 0o600)
	return moonlightRepo(t, h, repoMode)
}

func TestMoonlightInstall(t *testing.T) {
	h := moonlightHome(t, "")
	r := h.Run("rimokon", "devmode", "install", "moonlight")
	if r.Code != 0 || !strings.Contains(r.Out, "Moonlight installed") {
		t.Fatalf("install: %d %s %s", r.Code, r.Out, r.Err)
	}
	state := h.state().MoonlightInstall
	if state == nil || state.Uploads != 1 || state.Installs != 1 || state.Cleanups != 1 || state.StagedBytes != 0 || state.UploadedSHA != fmt.Sprintf("%x", sha256.Sum256([]byte(moonlightPackage))) {
		t.Errorf("unexpected staging effects: %+v", state)
	}
	if apps := h.Beam("tv", "apps", "--json"); apps.Code != 0 || !strings.Contains(apps.Out, moonlightID) {
		t.Errorf("TV has no Moonlight: %s %s", apps.Out, apps.Err)
	}
}

func TestMoonlightInstallFailures(t *testing.T) {
	for _, tc := range []struct {
		name, repo, mode, want string
	}{
		{"not in Developer Mode", "", "unavailable", "couldn't connect to LG Developer Mode"},
		{"oversized app list", "", "oversized-list", "couldn't connect to LG Developer Mode"},
		{"download fails", "download", "", "HTTP 503"},
		{"checksum mismatch", "checksum", "", "checksum mismatch"},
		{"refuse HTTP redirect", "insecure redirect", "", "couldn't reach the HTTPS"},
		{"upload drops", "", "upload-drop", "installation was not started"},
		{"TV refuses", "", "refused", "LG refused the Moonlight package"},
		{"connection drops before commit", "", "drop", "installation outcome is uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := moonlightHome(t, tc.repo)
			h.sim.Set(to{"devmode_install_mode": tc.mode})
			r := h.Beam("devmode", "install", "moonlight")
			if r.Code != 1 || !strings.Contains(r.Err, tc.want) {
				t.Errorf("install: %d %s %s; want %s", r.Code, r.Out, r.Err, tc.want)
			}
			apps := h.Beam("tv", "apps", "--json")
			if apps.Code != 0 || strings.Contains(apps.Out, moonlightID) {
				t.Errorf("failed install changed TV's apps: %s %s", apps.Out, apps.Err)
			}
			state := h.state().MoonlightInstall
			switch tc.mode {
			case "unavailable":
				if state != nil {
					t.Errorf("unavailable Developer Mode was mutated: %+v", state)
				}
			case "upload-drop":
				if state == nil || state.Uploads != 1 || state.Installs != 0 || state.Cleanups != 1 || state.StagedBytes != 0 {
					t.Errorf("upload failure left package effects: %+v", state)
				}
			case "refused", "drop":
				if state == nil || state.Uploads != 1 || state.Installs != 1 || state.Cleanups != 1 || state.StagedBytes != 0 {
					t.Errorf("install failure left package effects: %+v", state)
				}
			default:
				if state == nil || state.Uploads != 0 || state.Installs != 0 || state.Cleanups != 0 || state.StagedBytes != 0 {
					t.Errorf("unverified package reached the TV: %+v", state)
				}
			}
			if got := h.state().App; got != liveTV {
				t.Errorf("failed install changed foreground app to %q", got)
			}
		})
	}
}

func TestMoonlightInstallReconcilesLostReply(t *testing.T) {
	h := moonlightHome(t, "")
	h.sim.Set(to{"devmode_install_mode": "committed-drop"})
	r := h.Beam("devmode", "install", "moonlight")
	if r.Code != 0 || !strings.Contains(r.Out, "Moonlight is on the TV") ||
		!strings.Contains(r.Out, "seen after reconnecting") || !strings.Contains(r.Out, "installer's own answer was lost") ||
		strings.Contains(r.Out, "Moonlight installed") {
		t.Fatalf("install: %d %s %s", r.Code, r.Out, r.Err)
	}
	state := h.state().MoonlightInstall
	if state == nil || state.Uploads != 1 || state.Installs != 1 || state.Cleanups != 1 || state.StagedBytes != 0 {
		t.Fatalf("lost reply caused unexpected effects: %+v", state)
	}
	h.sim.Set(to{"devmode_install_mode": "refused"})
	r = h.Beam("devmode", "install", "moonlight")
	if r.Code != 0 || !strings.Contains(r.Out, "already installed") {
		t.Errorf("second install changed an existing app: %d %s %s", r.Code, r.Out, r.Err)
	}
	if after := h.state().MoonlightInstall; after == nil || *after != *state {
		t.Errorf("second install touched existing app: %+v", after)
	}
}

func TestMoonlightInstallInterrupted(t *testing.T) {
	for _, words := range [][]string{{"devmode", "install", "moonlight"}, {"tv", "devmode", "install", "moonlight"}} {
		t.Run(strings.Join(words, "_"), func(t *testing.T) {
			h := moonlightHome(t, "")
			h.sim.Set(to{"devmode_install_mode": "hang"})
			p := h.start(words...)
			h.Until("package manager started", func() bool {
				state := h.state().MoonlightInstall
				return state != nil && state.Installs == 1
			})
			h.sim.Set(to{"clear": true})
			if st := h.state().MoonlightInstall; st == nil || st.StagedBytes != len(moonlightPackage) || st.UploadedSHA != "" || st.Installs != 0 || st.Uploads != 0 {
				t.Errorf("clearing history should keep the staged file: %+v", st)
			}
			p.Signal(syscall.SIGINT)
			r := p.Wait()
			if state := h.state().MoonlightInstall; state == nil || state.StagedBytes != 0 || state.Cleanups != 1 {
				t.Errorf("interrupted install left a staged package: %+v; stdout %q stderr %q", state, r.Out, r.Err)
			}
		})
	}
}

func TestMoonlightInstallNeedsAuthorizedSSHKey(t *testing.T) {
	h := newTV(t)
	h.ForbidTools("ssh")
	r := h.Beam("devmode", "install", "moonlight")
	if r.Code != 1 || !strings.Contains(r.Err, "authorize a Developer Mode SSH key") ||
		!strings.Contains(r.Err, "novacom-devices.json") || strings.Contains(r.Err, "devmode set") ||
		strings.Contains(r.Err, "devmode gui") {
		t.Errorf("missing connection should explain the authorized SSH requirement: %d %q %q", r.Code, r.Out, r.Err)
	}
	if state := h.state().MoonlightInstall; state != nil {
		t.Errorf("missing SSH connection changed the TV: %+v", state)
	}
}

func TestMoonlightClearPreservesApp(t *testing.T) {
	h := moonlightHome(t, "")
	if r := h.Beam("devmode", "install", "moonlight"); r.Code != 0 {
		t.Fatal(r.Err)
	}
	h.sim.Set(to{"clear": true})
	if st := h.state().MoonlightInstall; st != nil && (st.Uploads != 0 || st.Installs != 0 || st.Cleanups != 0 || st.UploadedSHA != "") {
		t.Errorf("clear left installer history: %+v", st)
	}
	if r := h.Beam("devmode", "install", "moonlight"); r.Code != 0 || !strings.Contains(r.Out, "already installed") {
		t.Fatalf("clearing history lost app: %s %s", r.Out, r.Err)
	}
}

const hostsFile = "config/beam/keys/lg-devmode-known-hosts"

func TestMoonlightNeedsWritableKnownHosts(t *testing.T) {
	for _, tc := range []string{"directory", "read-only", "link"} {
		t.Run(tc, func(t *testing.T) {
			h := moonlightHome(t, "")
			h.ForbidTools("ssh")
			switch tc {
			case "directory":
				must(t, os.MkdirAll(h.Path(hostsFile), 0700))
			case "read-only":
				h.File(hostsFile, "original", 0400)
			case "link":
				h.File("other", "original", 0600)
				must(t, os.Symlink(h.Path("other"), h.Path(hostsFile)))
			}
			r := h.Beam("devmode", "install", "moonlight")
			if r.Code != 1 || !strings.Contains(r.Err, "lg-devmode-known-hosts") || h.state().MoonlightInstall != nil {
				t.Errorf("wanted known-hosts refusal before SSH: %d %s %s", r.Code, r.Out, r.Err)
			}
		})
	}
}

func TestMoonlightKnownHostsWithSpace(t *testing.T) {
	h := moonlightHome(t, "")
	dir := h.Path("my settings")
	must(t, os.MkdirAll(filepath.Join(dir, "beam"), 0700))
	h.File("my settings/beam/config.toml", h.read(config), 0600)
	path := filepath.Join(dir, "beam", "keys", "lg-devmode-known-hosts")
	r := h.with("XDG_CONFIG_HOME="+dir, "CHECK_KNOWN_HOSTS="+path).Beam("devmode", "install", "moonlight")
	if r.Code != 0 || !strings.Contains(r.Out, "Moonlight installed") {
		t.Fatalf("failed to keep known hosts in one path: %d %s %s", r.Code, r.Out, r.Err)
	}
	if f, err := os.Stat(path); err != nil || f.Mode().Perm() != 0600 {
		t.Fatalf("want private known-hosts file: %v %v", f, err)
	}
}

func TestMoonlightSSHDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, diag string
		want       []string
	}{
		{"changed", "@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nOffending ED25519 key in PATH:42\nHost key verification failed.", []string{"TV's SSH host key", "factory reset", "another device", "line 42", "PATH"}},
		{"refused", "ssh: connect to host tv port 9922: Connection refused", []string{"refused the SSH connection"}},
		{"timeout", "ssh: connect to host tv port 9922: Connection timed out", []string{"SSH connection timed out"}},
		{"unrecognized", "unknown failure", []string{"is the TV on with Developer Mode enabled and its key authorized?"}},
		{"unauthorized", "prisoner@tv: Permission denied (publickey).", []string{"didn't accept the Developer Mode SSH key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := moonlightHome(t, "")
			path := h.Path(hostsFile)
			h.File(hostsFile, "original", 0600)
			diagnostic := "private-detail\n" + strings.ReplaceAll(tc.diag, "PATH", path)
			r := h.with("SSH_DIAGNOSTIC="+diagnostic).Beam("devmode", "install", "moonlight")
			if r.Code != 1 || strings.Contains(r.Err+r.Out, "private-detail") || h.read(hostsFile) != "original" || h.state().MoonlightInstall != nil {
				t.Fatalf("unsafe diagnostic: %d %s %s", r.Code, r.Out, r.Err)
			}
			for _, want := range tc.want {
				if !strings.Contains(r.Err, strings.ReplaceAll(want, "PATH", path)) {
					t.Errorf("missing %q in %q", want, r.Err)
				}
			}
		})
	}
}
