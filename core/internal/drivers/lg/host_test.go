package lg

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// network stands in for the LAN in findHost: every TV asleep (nothing answers a knock),
// mDNS's LGwebOSTV.local at found ("" for none), and each address's MAC from macs.
func network(t *testing.T, found string, macs map[string]string) *[]string {
	t.Helper()
	var asked []string
	k, l, m := knock, lookUp, macOf
	t.Cleanup(func() { knock, lookUp, macOf = k, l, m })
	knock = func(string) bool { return false }
	lookUp = func(name string) string { asked = append(asked, name); return found }
	macOf = func(host string) string { return macs[host] }
	return &asked
}

func TestFindHostTakesMDNSOnlyForTheSameTV(t *testing.T) {
	for _, c := range []struct {
		name  string
		conf  tvConf
		found string
		macs  map[string]string
		want  string
	}{
		{"another LG TV on mDNS keeps the saved one", tvConf{host: "10.0.0.2", mac: "aa:bb:cc:dd:ee:ff"},
			"10.0.0.9", map[string]string{"10.0.0.9": "11:22:33:44:55:66"}, "10.0.0.2"},
		{"the same TV at a new address is followed", tvConf{host: "10.0.0.2", mac: "AA:BB:CC:DD:EE:FF"},
			"10.0.0.7", map[string]string{"10.0.0.7": "aa:bb:cc:dd:ee:ff"}, "10.0.0.7"},
		{"MACs compared whatever their separators", tvConf{host: "10.0.0.2", mac: "AA-BB-CC-DD-EE-FF"},
			"10.0.0.7", map[string]string{"10.0.0.7": "aa:bb:cc:dd:ee:ff"}, "10.0.0.7"},
		{"a different MAC keeps the saved one", tvConf{host: "10.0.0.2", mac: "AA-BB-CC-DD-EE-FF"},
			"10.0.0.7", map[string]string{"10.0.0.7": "aa:bb:cc:dd:ee:00"}, "10.0.0.2"},
		{"a saved host without a MAC is kept", tvConf{host: "10.0.0.2"},
			"10.0.0.9", map[string]string{"10.0.0.9": "11:22:33:44:55:66"}, "10.0.0.2"},
		{"nothing saved takes mDNS", tvConf{}, "10.0.0.9", nil, "10.0.0.9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			network(t, c.found, c.macs)
			if got, err := c.conf.findHost(); err != nil || got != c.want {
				t.Errorf("findHost = %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestFindHostWithNothingSavedOrFound(t *testing.T) {
	network(t, "", nil)
	_, err := tvConf{}.findHost()
	if !errors.Is(err, device.ErrUnreachable) ||
		!strings.Contains(err.Error(), "can't find the TV (LGwebOSTV.local); set LGTV_HOST") {
		t.Errorf("err = %v", err)
	}
}

// ownConfig gives a test a config folder of its own: what it saves can't reach another test.
func ownConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

func TestTheSavedHostThatAnswersIsTakenWithoutMDNS(t *testing.T) {
	asked := network(t, "10.0.0.7", map[string]string{"10.0.0.7": "aa:bb:cc:dd:ee:ff"})
	knock = func(host string) bool { return host == "10.0.0.2" }
	if got, err := (tvConf{host: "10.0.0.2", mac: "aa:bb:cc:dd:ee:ff"}).findHost(); err != nil || got != "10.0.0.2" {
		t.Errorf("findHost = %q, %v", got, err)
	}
	if len(*asked) != 0 {
		t.Errorf("mDNS asked though the saved TV answered: %v", *asked)
	}
}

func TestLGTVHostIsTakenAsGivenAndNeverSaved(t *testing.T) {
	ownConfig(t)
	asked := network(t, "10.0.0.7", map[string]string{"10.0.0.9": "aa:bb:cc:dd:ee:ff", "10.0.0.2": "aa:bb:cc:dd:ee:ff"})
	t.Setenv("LGTV_HOST", "10.0.0.9")
	if got, err := (tvConf{host: "10.0.0.2"}).findHost(); err != nil || got != "10.0.0.9" {
		t.Errorf("findHost = %q, %v", got, err)
	}
	if len(*asked) != 0 {
		t.Errorf("mDNS asked with LGTV_HOST set: %v", *asked)
	}
	saved := func() string { // the config, and the learned file beam saves addresses to
		var all []string
		for _, dir := range []string{config.ConfigDir(), filepath.Dir(config.LearnedFile())} {
			filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(p)
					all = append(all, string(b))
				}
				return nil
			})
		}
		return strings.Join(all, "\n")
	}
	remember("10.0.0.9")
	if s := saved(); strings.Contains(s, "10.0.0.9") {
		t.Errorf("LGTV_HOST's address saved:\n%s", s)
	}
	t.Setenv("LGTV_HOST", "")
	remember("10.0.0.2")
	if s := saved(); !strings.Contains(s, "10.0.0.2") || !strings.Contains(s, "aa:bb:cc:dd:ee:ff") {
		t.Errorf("the TV's address and MAC not saved:\n%s", s)
	}
}

func TestAKeyPairedThroughLGTVHostIsMovedOnceTheTVIsSetUp(t *testing.T) {
	ownConfig(t)
	t.Setenv("LGTV_HOST", "10.0.0.9")
	c := tvConf{name: "living", host: "10.0.0.2"}
	other, err := c.keyFile()
	if err != nil || filepath.Base(other) != "override-10.0.0.9.lg-client-key" {
		t.Fatalf("keyFile under LGTV_HOST = %q, %v", other, err)
	}
	// Paired through LGTV_HOST=10.0.0.9; the TV is then set up at that address
	if err := config.WritePrivate(other, []byte("KEY")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LGTV_HOST", "")
	c.host = "10.0.0.9"
	own, err := c.keyFile()
	if err != nil || filepath.Base(own) != "living.lg-client-key" {
		t.Fatalf("keyFile = %q, %v", own, err)
	}
	if b, err := os.ReadFile(own); err != nil || string(b) != "KEY" {
		t.Errorf("the key wasn't moved: %q, %v", b, err)
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the LGTV_HOST key is still there: %v", err)
	}
	// LGTV_HOST at the configured TV's own address is that TV, with its own key
	t.Setenv("LGTV_HOST", "10.0.0.9")
	if same, _ := c.keyFile(); same != own {
		t.Errorf("keyFile = %q, want %q", same, own)
	}
}

func TestFixedHostNeverFollowsDiscoveryOrOverride(t *testing.T) {
	const host = "127.0.0.2"
	asked := network(t, "127.0.0.3", map[string]string{"127.0.0.3": "aa:bb:cc:dd:ee:ff"})
	d := New(device.Config{Kind: "lg", Name: "guest", Host: host, FixedHost: true, Fields: map[string]string{"mac": "aa:bb:cc:dd:ee:ff"}}).(*Driver)
	if got, err := d.Host(context.Background()); got != host || err != nil || len(*asked) != 0 {
		t.Fatalf("fixed TV host = %q, %v; discovery calls = %d", got, err, len(*asked))
	}
	t.Setenv("LGTV_HOST", "127.0.0.4")
	if got, err := d.Host(context.Background()); got != host || err != nil {
		t.Fatalf("fixed TV took an override: %q, %v", got, err)
	}
}
