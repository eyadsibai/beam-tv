package cli

import (
	"context"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

const remoteRoom = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '127.0.0.1'\nremote = true\n"

func TestRemoteRefusesBeforeServing(t *testing.T) {
	for _, args := range [][]string{{"cast", "play", "movie.mp4"}, {"screen", "mirror"}, {"on"}} {
		t.Run(args[0], func(t *testing.T) {
			setupBox(t, remoteRoom)
			code, out, errout, _ := runBeam(t, args...)
			if code == 0 || !strings.Contains(errout, "remote route") {
				t.Fatalf("exit %d %s %s", code, out, errout)
			}
		})
	}
}

func TestRemoteSetupStaysAtOneHost(t *testing.T) {
	setupBox(t, "")
	findDevices = func(context.Context, string, io.Writer) ([]discover.Device, bool, error) {
		t.Fatal("unexpected search")
		return nil, false, nil
	}
	code, _, errout, _ := runBeam(t, "setup", "--remote", "127.0.0.1", "--kind", "lg")
	if code == 0 || !strings.Contains(errout, "didn't answer") || configNow(t) != "" {
		t.Fatalf("exit %d %s %s", code, errout, configNow(t))
	}
}

func TestRemoteSetupNameNeverReusesAnotherDevice(t *testing.T) {
	setupBox(t, remoteRoom)
	code, _, stderr, _ := runBeam(t, "setup", "--remote", "den.tail.example", "--kind", "lg", "--name", "den")
	if code == 0 || !strings.Contains(stderr, "another device") || configNow(t) != remoteRoom {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestRemoteControlUsesOnlyItsHost(t *testing.T) {
	setupBox(t, remoteRoom)
	code, out, stderr, _ := runBeam(t, "tv", "host")
	if code != 0 || strings.TrimSpace(out) != "127.0.0.1" {
		t.Fatalf("host = %d %q %s", code, out, stderr)
	}
}

func TestRemoteNames(t *testing.T) {
	for _, tc := range []struct {
		host string
		ok   bool
	}{{"tv", true}, {"tv.example", true}, {"tv.local", false}, {"--flag", false}, {"tv:111", false}, {"a/path", false}, {"bad,good", false}, {"bad..name", false}, {"127.0.0.1", true}, {"::1", true}, {"224.0.0.1", false}} {
		if validEndpoint(tc.host) != tc.ok {
			t.Errorf("host %q", tc.host)
		}
	}
}

func TestRemoteOffStillWorks(t *testing.T) {
	setupBox(t, remoteRoom)
	code, _, errout, _ := runBeam(t, "screen", "off")
	if strings.Contains(errout, "remote route") {
		t.Fatalf("exit %d %s", code, errout)
	}
}

func TestRemoteSetupNeverPairsAnotherHost(t *testing.T) {
	setupBox(t, "")
	t.Setenv("LGTV_HOST", "127.0.0.1")
	code, _, stderr, _ := runBeam(t, "setup", "--remote", "den.ts.example", "--kind", "lg")
	if code == 0 || !strings.Contains(stderr, "override") || configNow(t) != "" {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestRemoteOwnerChoiceRoundTrip(t *testing.T) {
	for _, tc := range []struct{ line, choice string }{
		{"", ""}, {"remote=true", "1"}, {"remote=false", "0"},
	} {
		setupBox(t, "default='den'\n[tv.den]\nkind='lg'\nhost='127.0.0.1'\n"+tc.line+"\n")
		s, err := config.Settings()
		if err != nil {
			t.Fatal(err)
		}
		tv, err := config.ResolveTV("den", s)
		if err != nil || tv.Value("remote") != tc.choice {
			t.Fatal("explicit false disappeared", tc.line, tv, err)
		}
		t.Setenv(route.Selected, "")
		t.Setenv(route.Local, "")
		(&beam{}).exportSelection(tv)
		if (os.Getenv(route.Local) != "") != (tc.choice == "0") || route.Marked("127.0.0.1") != (tc.choice == "1") {
			t.Errorf("lost route selection for %q", tc.line)
		}
	}
}

func TestRemoteOwnAppIsAnExceptionAtCLIToo(t *testing.T) {
	setupBox(t, "default='den'\n[tv.den]\nkind='chromecast'\nhost='127.0.0.1'\nremote=true\n")
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"cast", "https://youtu.be/dQw4w9WgXcQ"}, {"cast", "add", "https://www.youtube.com/watch?v=dQw4w9WgXcQ"}, {"cast", "play", "https://www.youtube.com/watch?v=dQw4w9WgXcQ"}, {"tv", "cast", "https://youtu.be/dQw4w9WgXcQ"}} {
		_, _, stderr, _ := runBeam(t, args...)
		if strings.Contains(stderr, "remote route") {
			t.Fatal("rejected the TV's own app", args)
		}
	}
}
