//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

type doctorCheck struct {
	Group  string `json:"group"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

func runDoctor(t *testing.T, h *contract.Home) map[[2]string]doctorCheck {
	t.Helper()
	r := h.Beam("doctor", "--json")
	if r.Err != "" {
		t.Fatalf("rimokon doctor --json stderr = %q, want empty", r.Err)
	}
	var report doctorReport
	must(t, json.Unmarshal([]byte(r.Out), &report))
	allOK := true
	checks := make(map[[2]string]doctorCheck, len(report.Checks))
	for _, c := range report.Checks {
		if c.Status == "fail" {
			allOK = false
		}
		checks[[2]string{c.Group, c.Title}] = c
	}
	if report.OK != allOK {
		t.Errorf("doctor ok = %v, want %v", report.OK, allOK)
	}
	wantCode := 1
	if report.OK {
		wantCode = 0
	}
	if r.Code != wantCode {
		t.Errorf("doctor exit = %d, want %d", r.Code, wantCode)
	}

	return checks
}

func wantDoctorCheck(t *testing.T, checks map[[2]string]doctorCheck, group, title, status, detail, fix string) {
	t.Helper()
	c, ok := checks[[2]string{group, title}]
	if !ok {
		t.Fatalf("no %s / %s in doctor checks", group, title)
	}
	if c.Status != status || c.Detail != detail || c.Fix != fix {
		t.Errorf("%s / %s:\n got (%q, %q, %q)\nwant (%q, %q, %q)",
			group, title, c.Status, c.Detail, c.Fix, status, detail, fix)
	}
}

type lgDevModeServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	asked []string
}

func newLGDevModeServer(t *testing.T, reply map[string]string) *lgDevModeServer {
	t.Helper()
	body, err := json.Marshal(reply)
	must(t, err)
	s := &lgDevModeServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.asked = append(s.asked, r.URL.RequestURI())
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *lgDevModeServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.asked))
	copy(out, s.asked)
	return out
}

func newDoctorScreenHome(t *testing.T) *contract.Home {
	t.Helper()
	h := contract.New(t)
	doctorTripwires(t, h)
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		h.Stub(tool, "exit 99")
	}
	odd := h.Path("odd")
	for _, tool := range []string{"sunshine", "hyprctl"} {
		h.Stub(tool, fmt.Sprintf("echo %s >>%q; exit 99", tool, odd))
	}
	t.Cleanup(func() {
		if _, err := os.Stat(odd); err == nil {
			t.Errorf("doctor ran the screen's programs")
		}
	})
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
	h.ConfigTOML("[tv.tv]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	return h
}

func TestDoctor_DeveloperMode(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen needs Linux")
	}
	t.Parallel()
	const title = "developer mode on tv"

	t.Run("Session", func(t *testing.T) {
		t.Parallel()
		h := newDoctorScreenHome(t)

		srv := newLGDevModeServer(t, map[string]string{"result": "success", "errorMsg": "31:12:00"})
		withURL := h.With("LGTV_DEVMODE_URL=" + srv.srv.URL)
		wantDoctorCheck(t, runDoctor(t, withURL), "screen", title, "warn",
			"no Developer Mode token saved, so Rimokon can't renew the session automatically; when it runs out, the TV removes Moonlight",
			"rimokon -t tv devmode fetch")
		if got := srv.requests(); len(got) != 0 {
			t.Fatalf("asked LG without a token: %q", got)
		}

		h.File("config/beam/keys/tv.lg-devmode-token", "validToken123\n", 0o600)
		wantDoctorCheck(t, runDoctor(t, withURL), "screen", title, "ok",
			"Developer Mode session: 31:12:00 remaining", "")
		asked := srv.requests()
		if len(asked) != 1 || !strings.Contains(asked[0], "/secure/CheckDevModeSession.dev?") {
			t.Fatalf("asked = %q, want one /secure/CheckDevModeSession.dev? call", asked)
		}

		refused := newLGDevModeServer(t, map[string]string{"result": "fail", "errorMsg": "INVALID_SESSION"})
		wantDoctorCheck(t, runDoctor(t, h.With("LGTV_DEVMODE_URL="+refused.srv.URL)), "screen", title, "fail",
			"lgtv: LG refused the Developer Mode token (INVALID_SESSION)",
			"turn Developer Mode on again on the TV, reinstall Moonlight, then: rimokon -t tv devmode fetch")

		// What the config sets counts (a proxy, say).
		fromConfig := newLGDevModeServer(t, map[string]string{"result": "success", "errorMsg": "8:00:00"})
		h.ConfigTOML("[tv.tv]\nkind = 'lg'\nhost = '127.0.0.9'\n[environment]\nLGTV_DEVMODE_URL = '" + (fromConfig.srv.URL) + "'\n")
		wantDoctorCheck(t, runDoctor(t, h), "screen", title, "ok",
			"Developer Mode session: 8:00:00 remaining", "")

		// Nothing there: that says nothing of the session.
		h.ConfigTOML("[tv.tv]\nkind = 'lg'\nhost = '127.0.0.9'\n")
		c := runDoctor(t, h.With("LGTV_DEVMODE_URL=http://127.0.0.1:9"))[[2]string{"screen", title}]
		if c.Status != "warn" || c.Fix != "try again later: rimokon doctor" {
			t.Errorf("unreachable server: got (%q, %q), want (warn, try again later: rimokon doctor)", c.Status, c.Fix)
		}
		if !regexp.MustCompile(`^couldn't check the session with LG \(lgtv: couldn't reach developer\.lge\.com \(.*\)\)$`).MatchString(c.Detail) {
			t.Errorf("unreachable detail = %q", c.Detail)
		}
	})

	t.Run("BadAndUnreadableTokens", func(t *testing.T) {
		t.Parallel()
		h := newDoctorScreenHome(t)
		srv := newLGDevModeServer(t, map[string]string{"result": "success", "errorMsg": "8:00:00"})
		withURL := h.With("LGTV_DEVMODE_URL=" + srv.srv.URL)
		token := h.Path("config/beam/keys/tv.lg-devmode-token")

		h.File("config/beam/keys/tv.lg-devmode-token", "short\n", 0o600)
		wantDoctorCheck(t, runDoctor(t, withURL), "screen", title, "fail",
			fmt.Sprintf("lgtv: %s doesn't look like an LG Developer Mode token; "+
				"run `rimokon tv devmode fetch` (after adding the TV in `rimokon tv devmode gui`) "+
				"or `rimokon tv devmode set <token>`", token),
			"rimokon -t tv devmode fetch")

		wantDoctorCheck(t, runDoctor(t, withURL.With("LGTV_DEVMODE_TOKEN=short")), "screen", title, "fail",
			"lgtv: LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; "+
				"unset LGTV_DEVMODE_TOKEN or set it to the token",
			"unset LGTV_DEVMODE_TOKEN, or set it to the token")

		must(t, os.Remove(token))
		must(t, os.Mkdir(token, 0o700))
		c := runDoctor(t, withURL)[[2]string{"screen", title}]
		if c.Status != "fail" || c.Fix != "check permissions on "+token || !strings.Contains(c.Detail, token) {
			t.Errorf("directory token: got %+v", c)
		}
		must(t, os.Remove(token))

		if os.Geteuid() != 0 {
			keysDir := h.Path("config/beam/keys")
			must(t, os.Chmod(keysDir, 0))
			t.Cleanup(func() { _ = os.Chmod(keysDir, 0o700) })
			c := runDoctor(t, withURL)[[2]string{"screen", title}]
			must(t, os.Chmod(keysDir, 0o700))
			if c.Status != "fail" || c.Fix != "check permissions on "+token || !strings.Contains(c.Detail, token) {
				t.Errorf("unsearchable keys folder: got %+v", c)
			}
		}

		if got := srv.requests(); len(got) != 0 {
			t.Fatalf("contacted LG with invalid/unreadable tokens: %q", got)
		}
	})
}
