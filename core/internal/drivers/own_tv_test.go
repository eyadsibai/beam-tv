//go:build linux || darwin

package drivers

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// What a driver learns and saves (an address, a MAC address, a key) is of the TV it was opened for,
// whichever TV is the current one, and nothing is saved once that TV is gone from the settings. One that's
// called lg was also the name of the only LG left.
func TestADriverSavesForItsOwnTV(t *testing.T) {
	for kind, start := range map[string]func(*testing.T) (contract.Simulator, error){
		"lg": func(t *testing.T) (contract.Simulator, error) {
			return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
		},
		"samsung": func(t *testing.T) (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
		},
	} {
		// den is the default TV; the one that's used has its kind's name, as the first one set up does
		den := "default = 'den'\n\n[tv.den]\nkind = '" + kind + "'\nhost = '127.0.0.9'\n"
		its := "\n[tv." + kind + "]\nkind = '" + kind + "'\nhost = 'HOST'\n"
		for what, c := range map[string]struct {
			meanwhile string // the settings once the driver is open
			keeps     bool
		}{
			"another one is current": {den + its, true},
			"removed":                {den, false},
			"renamed":                {den + strings.Replace(its, "tv."+kind, "tv.bed", 1), false},
			"its name is another's":  {den + strings.Replace(its, "HOST", "127.0.0.8", 1), false},
		} {
			t.Run(kind+" "+what, func(t *testing.T) {
				sim, err := start(t)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sim.Close() })
				its, meanwhile := strings.Replace(its, "HOST", sim.Host(), 1), strings.Replace(c.meanwhile, "HOST", sim.Host(), 1)
				root := t.TempDir()
				for k, v := range map[string]string{"HOME": root, "XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_STATE_HOME": filepath.Join(root, "state"),
					"BEAM_TV": "", "LGTV_HOST": "", "SAMSUNGTV_HOST": ""} {
					t.Setenv(k, v)
				}
				if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
					t.Fatal(err)
				}
				write := func(text string) {
					if err := os.WriteFile(config.ConfigFile(), []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				write(den + its)
				d, err := device.Open(device.Config{Name: kind, Kind: kind, Host: sim.Host(), Fields: map[string]string{}})
				if err != nil {
					t.Fatal(err)
				}
				if p, ok := d.(device.Prompter); ok {
					p.PromptTo(io.Discard)
				}
				write(meanwhile)
				if !c.keeps {
					t.Setenv("BEAM_TV", kind) // as rimokon has it while it runs a command for the TV
				}
				if s, err := d.Connect(context.Background(), device.PairIfNeeded); err == nil {
					s.Status(context.Background())
					s.Key(context.Background(), "UP")
					s.Close()
				}
				conf, _ := os.ReadFile(config.ConfigFile())
				got := strings.ReplaceAll(string(conf), "\nmac = '"+samsung.DefaultMAC+"'", "")
				if got != meanwhile {
					t.Errorf("the settings are now\n%s\nnot\n%s", conf, meanwhile)
				}
				if !c.keeps && got != string(conf) {
					t.Errorf("a MAC address was saved:\n%s", conf)
				}
				keys, _ := filepath.Glob(filepath.Join(config.KeysDir(), "*"))
				if kept := len(keys) > 0; kept != c.keeps {
					t.Errorf("keys: %v", keys)
				}
			})
		}
	}
}
