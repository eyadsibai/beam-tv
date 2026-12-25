//go:build linux || darwin

package caster

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// What's learned about a TV is saved for that one. Two TVs of a make, neither with a MAC address saved,
// keep their own addresses through every command that is for both, or for the one that isn't the default.
func TestEachTVKeepsItsOwnAddress(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	for kind, start := range map[string]func() (contract.Simulator, error){
		"lg": func() (contract.Simulator, error) {
			return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true})
		},
		"samsung": func() (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
		},
	} {
		t.Run(kind, func(t *testing.T) {
			f := bareFixture(t)
			f.Home = f.With("BEAM_SELF=") // the service's own commands are real ones
			t.Cleanup(f.end)
			f.realMediaTools("ffmpeg", "ffprobe")
			hosts := map[string]string{}
			var rows []tvConfig
			for _, name := range []string{"living", "bed"} {
				hosts[name] = contract.NewSim(t, start).Host()
				rows = append(rows, tvConfig{name, kind, hosts[name]})
			}
			f.configure(rows...)
			for name := range hosts {
				if r := f.Run("rimokon", "-t", name, "tv", "pair"); r.Code != 0 {
					t.Fatal(r.Err)
				}
			}
			must(t, os.MkdirAll(f.Path("config/beam/scenes"), 0o700))
			f.File("config/beam/scenes/both", "-t living vol 9\n-t bed vol 9\n", 0o600)
			f.File("config/beam/scenes/night", "vol 8\n", 0o600)
			film, photos := f.makeMedia(t.TempDir(), "one.mp4"), filepath.Dir(photoPages(t)[0].path)
			both := func(args ...string) func() {
				return func() {
					f.Run("rimokon", append([]string{"cast"}, args...)...)
					f.until(object{"state": "playing"})
					f.ok("stop")
					f.ok("quit")
				}
			}
			runs := func(args ...string) func() {
				return func() {
					if r := f.Run("rimokon", args...); r.Code != 0 {
						t.Errorf("%v: exit %d, %q", args, r.Code, r.Err)
					}
				}
			}
			cases := map[string]func(){
				"status --all":      runs("status", "--all", "--json"),
				"status of bed":     runs("-t", "bed", "status"),
				"bed's favourites":  runs("-t", "=bed", "apps", "--refresh"),
				"a scene over both": runs("both"),
				"cast --to both":    both(film, "--to", "living,bed"),
				"cast --all":        both(film, "--all"),
				"a cast to bed":     func() { f.Run("rimokon", "-t", "bed", "cast", film); f.until(object{"state": "playing"}); f.ok("quit") },
				"present on both": func() {
					p := f.Start("present", "living,bed", photos)
					presentPage(t, f, p, "Page 1/2")
					runs("present", "stop")()
					p.Wait()
				},
				"a message on bed": runs("-t", "bed", "message", "hello", "--for", "5s"),
			}
			if kind == "lg" {
				cases["activities on both"] = func() {
					for name := range hosts {
						runs("-t", "="+name, "activity", "night")()
						runs("-t", "="+name, "activity", "stop")()
					}
				}
			}
			for what, do := range cases {
				t.Run(what, func(t *testing.T) {
					f.configure(rows...) // without what was learned before
					os.Remove(f.Path("state/beam/learned"))
					do()
					if got := savedHosts(t, f); !maps.Equal(got, hosts) {
						t.Errorf("the addresses are now %v, not %v", got, hosts)
					}
				})
			}
		})
	}
}

// A TV that's removed or renamed while it asks "allow?" gets nothing saved, and neither does another
// that its name also fits: the last LG, for the one that was called lg.
func TestATVRemovedWhileItPairsLeavesTheOthersAlone(t *testing.T) {
	for kind, start := range map[string]func(*testing.T) (contract.Simulator, error){
		"lg": func(t *testing.T) (contract.Simulator, error) {
			return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), PromptTime: 3 * time.Second})
		},
		"samsung": func(t *testing.T) (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...), PromptTime: 3 * time.Second})
		},
	} {
		for _, command := range []string{"tv pair", "status"} {
			t.Run(kind+" "+command, func(t *testing.T) {
				h := contract.New(t)
				sim := contract.NewSim(t, func() (contract.Simulator, error) { return start(t) })
				den := "default = 'den'\n\n[tv.den]\nkind = '" + kind + "'\nhost = '127.0.0.9'\n"
				h.ConfigTOML(den + "\n[tv." + kind + "]\nkind = '" + kind + "'\nhost = '" + sim.Host() + "'\n")
				p := h.Start(append([]string{"-t", kind}, strings.Fields(command)...)...)
				var st struct{ Prompts int }
				for end := time.Now().Add(2 * time.Second); st.Prompts == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					sim.State(&st)
				}
				if st.Prompts == 0 && command == "tv pair" {
					t.Fatal("the TV never asked")
				}
				h.ConfigTOML(den)
				r := p.Wait()
				if command == "tv pair" && (r.Code == 0 || !strings.Contains(r.Err, "removed or changed in the settings meanwhile")) {
					t.Errorf("exit %d, %q", r.Code, r.Err)
				}
				data, err := os.ReadFile(h.Path("config/beam/config.toml"))
				must(t, err)
				if string(data) != den {
					t.Errorf("the settings are now\n%s\nnot\n%s", data, den)
				}
				if keys, _ := filepath.Glob(h.Path("config/beam/keys/*")); len(keys) > 0 {
					t.Errorf("keys: %v", keys)
				}
			})
		}
	}
}

// savedHosts is each TV's address in config.toml.
func savedHosts(t *testing.T, f *fixture) map[string]string {
	t.Helper()
	data, err := os.ReadFile(f.Path("config/beam/config.toml"))
	must(t, err)
	got := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\[tv\.(\w+)\]\n(?:[^\[\n].*\n)*?host = ['"]([^'"]*)`).FindAllStringSubmatch(string(data), -1) {
		got[m[1]] = m[2]
	}
	return got
}
