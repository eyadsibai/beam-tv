package lg

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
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
		{"a pinned TV isn't followed", tvConf{host: "10.0.0.2", mac: "AA:BB:CC:DD:EE:FF", pinned: true},
			"10.0.0.7", map[string]string{"10.0.0.7": "aa:bb:cc:dd:ee:ff"}, "10.0.0.2"},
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

// setUp puts the TV in the settings, as the only one.
func setUp(t *testing.T, c tvConf) {
	t.Helper()
	conf := "[tv." + c.name + "]\nkind = 'lg'\nhost = '" + c.host + "'\n"
	if c.mac != "" {
		conf += "mac = '" + c.mac + "'\n"
	}
	if err := config.WritePrivate(config.ConfigFile(), []byte(conf)); err != nil {
		t.Fatal(err)
	}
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
	asked := network(t, "192.0.2.7", map[string]string{"192.0.2.9": "aa:bb:cc:dd:ee:ff", "192.0.2.2": "aa:bb:cc:dd:ee:ff"})
	t.Setenv("LGTV_HOST", "192.0.2.9")
	if got, err := (tvConf{host: "192.0.2.2"}).findHost(); err != nil || got != "192.0.2.9" {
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
	tvConf{}.remember("192.0.2.9", macOf("192.0.2.9"))
	if s := saved(); strings.Contains(s, "192.0.2.9") {
		t.Errorf("LGTV_HOST's address saved:\n%s", s)
	}
	t.Setenv("LGTV_HOST", "")
	tvConf{}.remember("192.0.2.2", macOf("192.0.2.2"))
	if s := saved(); !strings.Contains(s, "192.0.2.2") || !strings.Contains(s, "aa:bb:cc:dd:ee:ff") {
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
	setUp(t, c)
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

// An LG TV saved with its MAC and no address: another LG TV that answers to the name every LG
// TV has isn't taken for it (#834). One whose MAC can't be told is, as ever.
func TestFindHostOfATVSavedWithOnlyItsMAC(t *testing.T) {
	const saved, other = "aa:bb:cc:dd:ee:ff", "11:22:33:44:55:66"
	for _, c := range []struct {
		name, mac, found, foundMAC, want string
	}{
		{"another LG TV", saved, "10.0.0.9", other, ""},
		{"the TV itself", "AA-BB-CC-DD-EE-FF", "10.0.0.9", saved, "10.0.0.9"},
		{"a MAC that isn't known", saved, "10.0.0.9", "", "10.0.0.9"},
		{"what's saved is no MAC", "none", "10.0.0.9", other, "10.0.0.9"},
		{"no MAC saved", "", "10.0.0.9", other, "10.0.0.9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			network(t, c.found, nil)
			reached := false // the neighbour table has an address once it's been tried
			knock = func(host string) bool { reached = host == c.found; return true }
			macOf = func(string) string {
				if !reached {
					return ""
				}
				return c.foundMAC
			}
			got, err := (tvConf{name: "den", mac: c.mac}).findHost()
			if c.want != "" {
				if err != nil || got != c.want {
					t.Errorf("findHost = %q, %v; want %q", got, err, c.want)
				}
				return
			}
			want := "an LG TV answers at 10.0.0.9, but its MAC address isn't den's; if it is den, set tv.den.host in " + config.ConfigFile()
			if got != "" || !errors.Is(err, device.ErrUnreachable) || err.Error() != want {
				t.Errorf("findHost = %q, %v; want %q", got, err, want)
			}
		})
	}
}

// LGTV_HOST with the saved address is still about the TV set up: another TV there isn't it. At
// another address it's a TV of its own, which isn't checked (#187).
func TestFindHostChecksTheSavedAddressGivenAsLGTVHost(t *testing.T) {
	const mac, other = "aa:bb:cc:dd:ee:ff", "11:22:33:44:55:66"
	conf := tvConf{name: "den", host: "10.0.0.2", mac: mac}
	for name, tc := range map[string]struct {
		given, seen string
		another     bool
	}{
		"another TV at the saved address": {"10.0.0.2", other, true},
		"the TV itself":                   {"10.0.0.2", mac, false},
		"nobody knows":                    {"10.0.0.2", "", false},
		"another address":                 {"10.0.0.7", other, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("LGTV_HOST", tc.given)
			asked := network(t, "10.0.0.9", map[string]string{tc.given: tc.seen, "10.0.0.9": mac})
			table, knocked := macOf, false
			knock = func(string) bool { knocked = true; return true }
			macOf = func(host string) string {
				if !knocked { // an address nobody has talked to lately isn't in the neighbour table
					return ""
				}
				return table(host)
			}
			host, err := conf.findHost()
			if tc.another && !errors.Is(err, errOtherLG) || !tc.another && (err != nil || host != tc.given) {
				t.Errorf("%q, %v", host, err)
			}
			if len(*asked) != 0 {
				t.Errorf("looked for another address: %q", *asked)
			}
		})
	}
}
