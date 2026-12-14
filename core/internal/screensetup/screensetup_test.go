package screensetup

import (
	"bytes"
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/doctor"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// What a contract test (tests/contract/test_screen_setup.py) can't have: each Linux, Sunshine's
// files elsewhere, and waits too long to wait for.

func TestInstallHint(t *testing.T) {
	for _, c := range []struct {
		release string
		brew    bool
		want    string
	}{
		{"NAME=\"Arch Linux\"\nID=arch\n", false, "sudo pacman -S sunshine"},
		{"ID=omarchy\nID_LIKE=arch\n", true, "sudo pacman -S sunshine"},
		{"ID=nixos\n", false, "services.sunshine.enable"},
		{"ID=fedora\n", false, "dnf copr enable"},
		{"ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n", false, "dnf copr enable"},
		{"ID=ubuntu\nID_LIKE=debian\n", false, "sudo apt install"},
		{"ID=linuxmint\nID_LIKE='ubuntu debian'\n", false, "sudo apt install"},
		{"ID=opensuse\n", true, "brew install"},
		{"ID=opensuse\n", false, "docs.lizardbyte.dev"},
		{"", false, "docs.lizardbyte.dev"},
	} {
		if got := installHint(c.release, c.brew); !strings.Contains(got, c.want) {
			t.Errorf("installHint(%q, %v) = %q, want %q in it", c.release, c.brew, got, c.want)
		}
	}
}

func setupIn(t *testing.T, conf string) *Setup {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sunshine.conf"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Setup{Sunshine: dir, conf: sunshineConf(dir), Out: &bytes.Buffer{}}
}

func TestSunshinesFiles(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	s := setupIn(t, "# port = 1\nport = 50000\nfile_state = /x/state.json\n cert = mine/cert.pem\nnonsense\n")
	if got := []any{s.webPort(), s.stateFile(), s.credsFile(), s.confFile("cert", "c")}; !reflect.DeepEqual(got,
		[]any{50001, "/x/state.json", "/x/state.json", filepath.Join(s.Sunshine, "mine/cert.pem")}) {
		t.Errorf("got %v", got)
	}
	s = setupIn(t, "port = nope\ncredentials_file = ~/creds.json\n")
	if got := []any{s.webPort(), s.stateFile(), s.credsFile()}; !reflect.DeepEqual(got,
		[]any{47990, filepath.Join(s.Sunshine, "sunshine_state.json"), "/home/me/creds.json"}) {
		t.Errorf("got %v", got)
	}
}

func TestNamesFromSunshineAreSafeToPrint(t *testing.T) {
	s := setupIn(t, "")
	state := `{"root": {"named_devices": [{"name": "den\u001b]0;x\u0007\nTV"}, {}, 5]}}`
	if err := os.WriteFile(s.stateFile(), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.pairedClients()
	if want := []string{"den]0;x TV", "unnamed", "unnamed"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("pairedClients() = %q, %v, want %q", got, err, want)
	}
}

// sunshine is a server with its own certificate in s's folder.
func sunshine(t *testing.T, s *Setup, h http.HandlerFunc) *api {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	cert := filepath.Join(s.Sunshine, "cert.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(cert, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return &api{port: srv.Listener.Addr().(*net.TCPAddr).Port, cert: cert}
}

func TestSunshineThatDoesntAnswer(t *testing.T) {
	limit := apiLimit
	apiLimit = 200 * time.Millisecond
	defer func() { apiLimit = limit }()
	hold := make(chan struct{})
	a := sunshine(t, setupIn(t, ""), func(http.ResponseWriter, *http.Request) { <-hold })
	defer close(hold)
	if err := a.signedIn(context.Background()); err == nil || err.Error() != "Sunshine didn't answer in time" {
		t.Errorf("got %v", err)
	}
}

func TestSunshineThatHasGone(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	want := "Sunshine isn't running on this machine (nothing on port " + strconv.Itoa(port) + ")"
	if err := (&api{port: port}).signedIn(context.Background()); err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
	wait := startWait
	startWait = 100 * time.Millisecond
	defer func() { startWait = wait }()
	if err := waitFor(context.Background(), port); err == nil || !strings.Contains(err.Error(), "journalctl --user -u tv-sunshine") {
		t.Errorf("got %v", err)
	}
}

// What Sunshine says is for the user's eyes, without its control characters; the log gets
// Beam's words.
func TestSunshinesWordsStayOutOfTheLog(t *testing.T) {
	a := sunshine(t, setupIn(t, ""), func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "" || r.Header.Get("Authorization") != "" {
			t.Errorf("sent %v", r.Header)
		}
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error": "Bad\u001b]0;pwned\u0007 refusal"}`))
	})
	err := a.signedIn(context.Background())
	if err == nil || err.Error() != "Sunshine answered 500: Bad]0;pwned refusal" || Logged(err) != "Sunshine answered 500" {
		t.Errorf("got %q, logged %q", err, Logged(err))
	}
}

// No proxy is asked: it would be sent the login, and it's this computer that's asked.
func TestNoProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	if tr := (&api{}).client(time.Second).Transport.(*http.Transport); tr.Proxy != nil {
		t.Error("it goes through a proxy")
	}
}

func TestMoonlightIsntOnTheTV(t *testing.T) {
	for kind, want := range map[string]string{
		"lg":        "  ✗ moonlight on the TV: not installed (com.limelight.webos)  → install it from the Homebrew Channel (",
		"androidtv": "  ✗ moonlight on the TV: not installed (com.limelight)  → install Moonlight Game Streaming from Google Play",
	} {
		s := setupIn(t, "")
		s.TV = config.NewDict()
		s.TV.Set("adb", "1")
		s.Apps = func(context.Context, *config.Dict) ([]string, string, bool) { return []string{"netflix"}, "", true }
		s.checkMoonlight(context.Background(), "living", kind)
		if said := s.Out.(*bytes.Buffer).String(); !strings.HasPrefix(said, want) || s.fails() != 1 {
			t.Errorf("%s: %q", kind, said)
		}
	}
}

// A later line of the same check is how it stands.
func TestFails(t *testing.T) {
	s := setupIn(t, "")
	s.add(doctor.Fail, "paired", "", "")
	s.add(doctor.Fail, "tv", "", "")
	s.add(doctor.Fail, "tv", "", "")
	s.add(doctor.OK, "paired", "just now", "")
	if s.fails() != 1 || s.now("paired") != doctor.OK || s.now("nothing") != "" {
		t.Errorf("fails %d, paired %q", s.fails(), s.now("paired"))
	}
}

// Pairing is offered only once Hyprland and Moonlight are there: a Moonlight that's missing
// comes first. One that couldn't be asked about may be there.
func TestPairingWaitsForMoonlight(t *testing.T) {
	for moonlight, wait := range map[doctor.Status]bool{doctor.Fail: true, doctor.Warn: false, doctor.OK: false} {
		s := setupIn(t, "")
		r, w, err := os.Pipe() // no terminal: the question would get no
		if err != nil {
			t.Fatal(err)
		}
		w.Close()
		defer r.Close()
		s.In = r
		s.add(doctor.OK, "hyprland", "", "")
		s.add(moonlight, "moonlight on the TV", "", "")
		if err := s.offerToPair(context.Background()); err != nil {
			t.Fatal(err)
		}
		if said := s.Out.(*bytes.Buffer).String(); strings.Contains(said, "(pair once the steps above are done)") != wait {
			t.Errorf("moonlight %q: %q", moonlight, said)
		}
	}
}
