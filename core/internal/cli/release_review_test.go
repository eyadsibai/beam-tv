package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReleaseVersionCommandsAndHelp(t *testing.T) {
	sandbox(t, "")
	version := runLogCLI(t, "", "version")
	alias := runLogCLI(t, "", "--version")
	if version.code != 0 || version.errs != "" || !strings.HasPrefix(version.out, "Rimokon ") || version.out != alias.out || alias.code != 0 {
		t.Errorf("version = %+v, alias = %+v", version, alias)
	}
	for _, verb := range []string{"devmode", "menu"} {
		for _, flag := range []string{"-h", "--help"} {
			r := runLogCLI(t, "", verb, flag)
			if r.code != 0 || r.errs != "" || !strings.Contains(r.out, "rimokon "+verb) {
				t.Errorf("%s %s: %+v", verb, flag, r)
			}
		}
	}
	if log := logCLIText(t); strings.Contains(log, " ERROR ") {
		t.Errorf("help/version logged errors: %s", log)
	}
	h := runLogCLI(t, "", "help", "all")
	if !strings.Contains(h.out, "config.toml") || strings.Contains(h.out, "shell syntax") || !strings.Contains(h.out, "rimokon version") {
		t.Error("help omits version or describes shell syntax")
	}
}

func TestDevmodeSubcommandHelpNeverActs(t *testing.T) {
	home := sandbox(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	tokenPath := filepath.Join(home, "config", "beam", "keys", "living.lg-devmode-token")
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0700); err != nil {
		t.Fatal(err)
	}
	const original = "fixtureToken123"
	if err := os.WriteFile(tokenPath, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Write([]byte(`{"result":"success","errorMsg":"512:00:00"}`))
	}))
	defer srv.Close()
	t.Setenv("LGTV_DEVMODE_URL", srv.URL)
	t.Setenv("LGTV_DEVMODE_TOKEN", "")
	// No actual viewer, SSH tool or developer-mode manager can be launched.
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, prefix := range [][]string{{"devmode"}, {"tv", "devmode"}, {"living", "devmode"}, {"-t", "living", "devmode"}} {
		for _, sub := range []string{"renew", "status", "fetch", "set", "gui"} {
			for _, help := range []string{"--help", "-h"} {
				args := append(append([]string{}, prefix...), sub, help)
				got := runLogCLI(t, "", args...)
				if got.code != 0 || got.errs != "" || !strings.Contains(got.out, "usage: rimokon devmode") {
					t.Errorf("%v: %+v", args, got)
				}
			}
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("help contacted the devmode server %d times", n)
	}
	if got, err := os.ReadFile(tokenPath); err != nil || string(got) != original {
		t.Errorf("help changed the developer token: %v", err)
	}
}
