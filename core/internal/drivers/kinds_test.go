package drivers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/denonavr"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/heos"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/musiccast"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/sonos"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/tvpages"
)

// What a kind registers of itself is what its driver does: each yes or no is held against the
// interface, or the setting, that it speaks for.
func TestWhatAKindSaysOfItself(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(v, t.TempDir())
	}
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	for _, kind := range config.OwnKinds {
		t.Setenv(config.AddressVariable(kind), "") // the guard's address
		about := device.About(kind)
		drv := about.New(device.Config{Name: "box", Kind: kind, Host: "127.0.0.9"})

		_, wakes := drv.(device.Waker) // the TV over HDMI-CEC is woken by the cable
		if about.WakeOnLAN != (wakes && !about.NoNetwork) {
			t.Errorf("%s: WakeOnLAN %t, and it wakes: %t", kind, about.WakeOnLAN, wakes)
		}
		_, says := drv.(device.StandbyTeller)
		if (about.InfoPort != 0) != says || says && !slices.Contains(about.Ports[1:], about.InfoPort) {
			t.Errorf("%s: InfoPort %d of %v, and it says when it's in standby: %t", kind, about.InfoPort, about.Ports, says)
		}
		if err := device.TVSetup().AddTV("box", kind, "/dev/ttyACM0"); (err == nil) != about.NoNetwork {
			t.Errorf("%s: NoNetwork %t, and an adapter for its host: %v", kind, about.NoNetwork, err)
		}
		// One that's looked for says that it wasn't found, and not that no TV is set up
		if l, ok := about.New(device.Config{Name: "box", Kind: kind}).(device.Locator); ok {
			if host, err := l.Host(t.Context()); about.Searched != errors.Is(err, device.ErrUnreachable) {
				t.Errorf("%s: Searched %t, and with no address: %q, %v", kind, about.Searched, host, err)
			}
		} else if about.Searched {
			t.Errorf("%s: Searched, and it can't say where it is", kind)
		}
		if about.NoNetwork && (about.Searched || len(about.Ports) > 0 || about.Cast != device.ByDLNA || about.LatePlayer) {
			t.Errorf("%s has no network, and %+v", kind, about)
		}
		if (about.AppID != nil) != (about.OpensApps || about.SaysApp) {
			t.Errorf("%s: AppID %v", kind, about.AppID)
		}
		for _, id := range []string{"", "https://example.com", "market:x", "intent:#Intent;end", "a b", "a\n", "a.b\x1b[2J", "../a", "--a", "a.b/.C", "a.b?c=d"} {
			if about.AppID != nil && about.AppID.MatchString(id) {
				t.Errorf("%s: %q is an app's ID", kind, id)
			}
		}
		for _, app := range apps.Catalog {
			for _, id := range app.IDs(kind) {
				if about.AppID != nil && !about.AppID.MatchString(id) {
					t.Errorf("%s: %q, %s's ID, isn't an app's", kind, id, app.Label)
				}
			}
		}
		_, video := drv.(device.YouTubePlayer)
		_, message := drv.(device.Notifier)
		_, alert := drv.(device.Alerter)
		_, devMode := drv.(device.DevModer)
		_, debugged := drv.(interface{ UsesADB() bool })
		for what, is := range map[string][2]bool{
			"YouTube": {about.YouTube, video}, "Messages": {about.Messages, message}, "Alerts": {about.Alerts, alert},
			"DevMode": {about.DevMode, devMode}, "NetworkDebugging": {about.NetworkDebugging, debugged},
		} {
			if is[0] != is[1] {
				t.Errorf("%s: %s %t, and its driver: %t", kind, what, is[0], is[1])
			}
		}
		if (len(about.Players) > 0) != (about.SaysApp && !about.ControlOnly) {
			t.Errorf("%s: SaysApp %t, and the apps that show a cast: %q", kind, about.SaysApp, about.Players)
		}
		if len(about.HDMIApps) > 0 && !about.SaysApp {
			t.Errorf("%s doesn't say which app is on, and those of its HDMI inputs are %q", kind, about.HDMIApps)
		}
		if about.Name == "" {
			t.Errorf("%s has no name for people", kind)
		}
		if about.Key != "" && about.SharedKeys != nil {
			t.Errorf("%s: a key of its own, %s, and the shared %v", kind, about.Key, about.SharedKeys)
		}
		for _, field := range about.PortFields {
			if len(about.Ports) == 0 {
				t.Errorf("%s: %s changes a port it hasn't", kind, field)
			}
		}
	}
}

func TestWhatAKindOfSpeakerSaysOfItself(t *testing.T) {
	for _, kind := range config.OwnSpeakerKinds {
		about := device.AboutSpeaker(kind)
		if about.Probe != nil && (about.ProbeMaker == nil || about.ProbeName == "" || about.Port <= 0) {
			t.Errorf("%s registers an incomplete discovery probe", kind)
		}
		sp, err := about.New(device.SpeakerConfig{Name: "box", Kind: kind, Host: "127.0.0.9"})
		must(t, err)
		if _, commands := sp.(device.SonosCommander); about.Transport != commands {
			t.Errorf("%s: Transport %t, and its driver: %t", kind, about.Transport, commands)
		}
	}
}

// What a kind says of a TV that's connected to is what its session does.
func TestWhatAKindSaysOfItsSession(t *testing.T) {
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": home + "/config", "XDG_STATE_HOME": home + "/state",
		"XDG_CACHE_HOME": home + "/cache", "XDG_RUNTIME_DIR": home + "/run", "BEAM_TEST_NO_WOL": "1", "BEAM_NO_DISCOVERY": "1"} {
		t.Setenv(k, v)
	}
	must(t, os.MkdirAll(home+"/run", 0o700))
	must(t, os.MkdirAll(config.KeysDir(), 0o700))
	starts := map[string]func(*testing.T, string) aTV{"lg": lgTV, "samsung": samsungTV, "androidtv": androidTV,
		"chromecast": chromecastTV, "dlna": dlnaTV, "roku": rokuTV,
		"cec": func(*testing.T, string) aTV { return aTV{Config: device.Config{Kind: "cec", Host: "auto"}} }}
	for _, kind := range config.OwnKinds {
		t.Run(kind, func(t *testing.T) {
			if kind != "chromecast" && kind != "dlna" {
				t.Setenv(config.AddressVariable(kind), "")
			}
			t.Setenv(config.CastAddressVariable, "")
			if kind == "androidtv" && runtime.GOOS != "linux" {
				t.Skip("its simulator needs a loopback address of its own")
			}
			drv, err := device.Open(starts[kind](t, "").Config)
			must(t, err)
			s, err := drv.Connect(t.Context(), device.PairIfNeeded)
			must(t, err)
			defer s.Close()

			// What a session can't do at all it refuses before it asks the TV, so none of these reaches it
			ended, end := context.WithCancel(t.Context())
			end()
			can := func(err error) bool { return !errors.Is(err, device.ErrUnsupported) }
			about := device.About(kind)
			_, media := s.(device.MediaKeys)
			_, search := s.(device.YouTubeSearcher)
			_, pipe := s.(device.Piper)
			_, poll := s.(device.PowerPoller)
			_, lister := drv.(device.AppLister) // it lists the apps that Rimokon knows, unless adb says better
			_, typer := s.(device.Typer)
			_, types := drv.(device.TextTyper)
			_, shoots := s.(device.Screenshotter)
			_, shootsOverADB := drv.(device.Screenshotter)
			if says := tvpages.Answers(kind)["shot"] != tvpages.No; says != (shoots || shootsOverADB) {
				t.Errorf("its page on the website says it shows its screen: %t", says)
			}
			_, front := s.Foreground(ended)
			_, list := s.Apps(ended)
			for what, is := range map[string][2]bool{
				"Remote": {about.Remote, can(s.Key(ended, "UP"))}, "MediaKeys": {about.MediaKeys, media},
				"OpensApps": {about.OpensApps, can(s.Launch(ended, device.App{ID: "x"}, nil))},
				"SaysApp":   {about.SaysApp, can(front)}, "YouTubeSearch": {about.YouTubeSearch, search},
				"QuickPipe": {about.QuickPipe, pipe || poll}, "TypesText": {about.TypesText, typer || types},
			} {
				if is[0] != is[1] {
					t.Errorf("%s %t, and its session: %t", what, is[0], is[1])
				}
			}
			_, some := s.(device.FallbackApps) // Samsung lists its apps on some models, or over sdb
			if lists := !lister && (can(list) || some); about.ListsApps != lists {
				t.Errorf("ListsApps %t, and its session: %t (%v)", about.ListsApps, lists, list)
			}
		})
	}
}

// Paired looks for a kind's key files, of which Android TV has two for every TV.
func TestPaired(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, c := range []struct {
		kind  string
		files []string
	}{
		{"lg", []string{"den.lg-client-key"}},
		{"samsung", []string{"den.samsung-token"}},
		{"androidtv", []string{"androidtv-cert.pem", "androidtv-key.pem"}},
	} {
		at := func(f string) string { return filepath.Join(filepath.Dir(pair.Path("lg", "den", "client-key")), f) }
		says := func(want bool, when string) {
			t.Helper()
			if is, known := device.Paired(c.kind, "den"); is != want || !known {
				t.Errorf("%s, %s: %v %v", c.kind, when, is, known)
			}
		}
		says(false, "with no keys")
		for _, f := range c.files {
			must(t, pair.Save(at(f), "a key"))
		}
		says(true, "with its keys")
		for _, f := range c.files { // each on its own is needed, with the others there
			must(t, os.Remove(at(f)))
			says(false, "without "+f)
			must(t, os.Mkdir(at(f), 0o700))
			must(t, os.WriteFile(filepath.Join(at(f), "x"), nil, 0o600))
			says(false, "a folder for "+f)
			must(t, os.Remove(filepath.Join(at(f), "x")))
			must(t, os.Remove(at(f)))
			must(t, pair.Save(at(f), ""))
			says(false, "an empty "+f)
			must(t, pair.Save(at(f), "a key"))
			says(true, "with "+f+" again")
		}
		if is, _ := device.Paired(c.kind, "attic"); is != (c.kind == "androidtv") {
			t.Errorf("%s: another TV is paired: %v", c.kind, is)
		}
	}
	if is, known := device.Paired("chromecast", "den"); is || known {
		t.Errorf("chromecast: %v %v", is, known)
	}
}

// Which kinds can't be the TV that's saved as another: Beam controls both, each in its own way.
func TestOtherTVByKind(t *testing.T) {
	kinds := []string{"", "lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec", "toaster"}
	controlled := map[string]bool{"lg": true, "samsung": true, "androidtv": true, "roku": true}
	for _, was := range kinds {
		for _, is := range kinds[1:] {
			saved := was
			if was == "" { // an LG, as everywhere
				saved = "lg"
			}
			old := config.NewDict()
			old.Set("kind", was)
			if got, want := device.TVSetup().OtherTV(old, is), saved != is && controlled[saved] && controlled[is]; got != want {
				t.Errorf("saved as %q, found as %s: another TV %v, want %v", was, is, got, want)
			}
		}
	}
}
