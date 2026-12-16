//go:build linux || darwin

package lg

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

const (
	screenDevToken   = "abcdEFGH1234_-"
	screenDevNoToken = "lgtv: no Developer Mode token saved; run `beam tv devmode fetch` (after adding the TV in " +
		"`beam tv devmode gui`) or `beam tv devmode set <token>`\n"
	screenDevStatus  = "Developer Mode session: 512:00:00 remaining\n"
	screenDevRenewed = "Developer Mode session renewed (512:00:00 remaining)\n"
	screenDevRefused = "lgtv: LG refused the Developer Mode token (Invalid session token)\n"
)

func screenDevTokenFile(name string) string {
	return "config/beam/keys/" + name + ".lg-devmode-token"
}

func (h *home) devmode() *home {
	return h.with("LGTV_DEVMODE_URL=http://" + h.host + ":1817")
}

func (h *home) wantDevMode(checks, resets int) {
	h.t.Helper()
	want := lg.DevModeState{Checks: checks, Resets: resets}
	if got := h.state().DevMode; got != want {
		h.t.Errorf("Developer Mode simulator state = %+v, want %+v", got, want)
	}
}

func TestScreenDevModeMissingToken(t *testing.T) {
	h := newTV(t)
	for _, args := range [][]string{{"devmode"}, {"devmode", "renew"}, {"devmode", "status"}} {
		h.Home.Beam(args...).Want(1, "", screenDevNoToken)
	}
	h.Home.Beam("devmode", "--quiet").Want(0, "", "")
	h.Home.Beam("devmode", "renew", "--quiet").Want(0, "", "")
}

func TestScreenDevModeStatusAndRenew(t *testing.T) {
	h := newTV(t).devmode()
	h.sim.Set(to{"devmode_token": screenDevToken})
	token := h.with("LGTV_DEVMODE_TOKEN=" + screenDevToken)
	token.Beam("devmode", "status").Want(0, screenDevStatus, "")
	h.wantDevMode(1, 0)
	token.Beam("devmode", "renew").Want(0, screenDevRenewed, "")
	token.Beam("devmode").Want(0, screenDevRenewed, "")
	h.wantDevMode(3, 2)
	h.with("LGTV_DEVMODE_TOKEN=otherToken123").Beam("devmode", "status").Want(1, "", screenDevRefused)
}

func TestScreenDevModeTokenRefusal(t *testing.T) {
	h := newTV(t).devmode()
	h.sim.Set(to{"devmode_token": screenDevToken, "devmode_echo": true})
	for _, token := range []string{"otherToken123", "other Tok+en/1&2"} {
		h.with("LGTV_DEVMODE_TOKEN="+token).Beam("devmode", "status").
			Want(1, "", "lgtv: LG refused the Developer Mode token (Invalid session token ... (sessionToken=...))\n")
	}
}

func TestScreenDevModeSavesToken(t *testing.T) {
	h := newTV(t).devmode()
	h.sim.Set(to{"devmode_token": screenDevToken})
	h.Beam("devmode", "set", screenDevToken).Want(0, screenDevRenewed, "")
	tokenFile := screenDevTokenFile("living")
	if got := h.read(tokenFile); got != screenDevToken+"\n" {
		t.Error("devmode set did not save the supplied token")
	}
	info, err := os.Stat(h.Path(tokenFile))
	must(t, err)
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("token file mode = %04o, want 0600", got)
	}
	h.Beam("devmode", "status").Want(0, screenDevStatus, "")
}

func TestScreenDevModeUnreachable(t *testing.T) {
	h := newTV(t)
	// HOME's dead proxy keeps the default LG Developer Mode URL off the network.
	h.Beam("devmode", "set", screenDevToken).WantMatch(1, "", "lgtv: couldn't reach developer\\.lge\\.com \\(.+\\)\n")
	if got := h.read(screenDevTokenFile("living")); got != screenDevToken+"\n" {
		t.Error("devmode set did not save the token before contacting the server")
	}
}

func TestScreenDevModeHangup(t *testing.T) {
	h := newTV(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	t.Cleanup(srv.Close)
	dev := h.with("LGTV_DEVMODE_URL="+srv.URL, "LGTV_DEVMODE_TOKEN="+screenDevToken)
	for _, cmd := range []string{"status", "renew"} {
		dev.Beam("devmode", cmd).Want(1, "", "lgtv: couldn't reach developer.lge.com (Remote end closed connection without response)\n")
	}
}

func TestScreenDevModeUsage(t *testing.T) {
	h := newTV(t)
	for _, token := range []string{"short", "has space in it", "semi;colon;s"} {
		h.Beam("devmode", "set", token).Want(1, "", "lgtv: that doesn't look like an LG Developer Mode sessionToken\n")
	}
	h.Beam("devmode", "set").Want(1, "", "lgtv: usage: beam tv devmode set <sessionToken>\n")
	h.Beam("devmode", "frob").Want(1, "", "lgtv: usage: beam tv devmode [renew [--quiet] | status | fetch | set <token> | gui]\n")
	h.Beam("devmode", "gui").Want(1, "", "lgtv: webos-dev-manager isn't installed (run: just switch)\n")
	if _, err := os.Stat(h.Path(screenDevTokenFile("living"))); !os.IsNotExist(err) {
		t.Errorf("expected no token file after invalid commands: %v", err)
	}
}

func TestScreenDevModeFetch(t *testing.T) {
	h := newTV(t)
	const nova = ".webos/ose/novacom-devices.json"
	path := h.Path(nova)
	h.Beam("devmode", "fetch").Want(1, "", fmt.Sprintf("lgtv: no webOS Dev Manager devices in %s; "+
		"add the TV in `beam tv devmode gui` first, or pass the token directly with `beam tv devmode set <token>`\n", path))
	must(t, os.MkdirAll(h.Path(".webos", "ose"), 0o700))
	h.File(nova, "[]", 0o600)
	h.Beam("devmode", "fetch").Want(1, "", "lgtv: "+path+" has no devices\n")
	h.File(nova, fmt.Sprintf("[{\"name\":\"tv\",\"host\":%q,\"port\":9922}]", h.host), 0o600)
	h.Beam("devmode", "fetch").Want(1, "", "lgtv: device 'tv' in "+path+" has no SSH privateKey\n")
	h.File(nova, fmt.Sprintf("[{\"name\":\"tv\",\"host\":%q,\"privateKey\":{\"openSsh\":\"tv_key\"}}]", h.host), 0o600)
	h.Beam("devmode", "fetch").Want(1, "", "lgtv: SSH key "+h.Path(".ssh", "tv_key")+" not found\n")
}

func TestScreenDevModeRenewsAllLGTVs(t *testing.T) {
	h := newTV(t).devmode()
	h.tvs("", "den", "lg "+nowhere, "living", "lg "+h.host, "box", "samsung "+nowhere, "attic", "lg 127.0.0.8")
	h.File(screenDevTokenFile("den"), "denToken1234\n", 0o600)
	h.File(screenDevTokenFile("living"), screenDevToken+"\n", 0o600)
	h.File(screenDevTokenFile("box"), "boxToken1234\n", 0o600)
	h.File(screenDevTokenFile("attic"), "", 0o600)
	h.sim.Set(to{"devmode_token": screenDevToken})
	h.Home.Beam("devmode", "renew").Want(1, screenDevRenewed, screenDevRefused)
	h.wantDevMode(1, 1)
	h.Beam("living", "devmode", "renew").Want(0, screenDevRenewed, "")
	h.Beam("-t", "den", "devmode", "renew").Want(1, "", screenDevRefused)
	h.with("BEAM_TV=attic").Home.Beam("devmode", "renew", "--quiet").Want(0, "", "")
	h.wantDevMode(2, 2)
}
