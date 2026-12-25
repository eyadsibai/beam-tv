package drivers

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/cast"
	"github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// loud is a simulated TV that says its volume.
type loud struct {
	device.Config
	set func(level int, muted bool)
	at  func() (level int, muted bool)
}

func loudTVs(t *testing.T) map[string]loud {
	t.Helper()
	set := func(s interface{ Set(map[string]any) error }) func(int, bool) {
		return func(level int, muted bool) {
			t.Helper()
			must(t, s.Set(map[string]any{"volume": level, "muted": muted}))
		}
	}
	tvs := map[string]loud{}

	l, err := lg.Start(lg.Options{})
	must(t, err)
	t.Cleanup(func() { l.Close() })
	tvs["lg"] = loud{device.Config{Host: l.Host()}, set(l), func() (int, bool) { s := l.State(); return s.Volume, s.Muted }}

	m, err := samsung.Start(samsung.Options{})
	must(t, err)
	t.Cleanup(func() { m.Close() })
	tvs["samsung"] = loud{device.Config{Host: m.Host()}, set(m), func() (int, bool) { s := m.State(); return s.Volume, s.Muted }}

	cert, key := filepath.Join(config.KeysDir(), "androidtv-cert.pem"), filepath.Join(config.KeysDir(), "androidtv-key.pem")
	_, err = remotev2.EnsureIdentity(cert, key, "Beam", config.WritePrivate)
	must(t, err)
	text, err := os.ReadFile(cert)
	must(t, err)
	block, _ := pem.Decode(text)
	mine, err := x509.ParseCertificate(block.Bytes)
	must(t, err)
	var a *atvremote.Sim
	must(t, simkit.OwnHost(func(host string) (err error) {
		a, err = atvremote.Start(atvremote.Options{Host: host, Paired: []*x509.Certificate{mine}})
		return err
	}))
	t.Cleanup(func() { a.Close() })
	tvs["androidtv"] = loud{device.Config{Host: a.Host(), Fields: map[string]string{
		"api_port": strconv.Itoa(a.APIPort()), "pair_port": strconv.Itoa(a.PairPort()), "mac": a.MAC()}},
		func(level int, muted bool) {
			t.Helper()
			must(t, a.Set(map[string]json.RawMessage{"volume": json.RawMessage(strconv.Itoa(level)), "muted": json.RawMessage(strconv.FormatBool(muted))}))
		}, func() (int, bool) { s := a.State(); return *s.Volume, s.Muted }}

	r, err := roku.Start(roku.Options{Port: roku.FreePort, SSDPPort: roku.FreePort})
	must(t, err)
	t.Cleanup(func() { r.Close() })
	tvs["roku"] = loud{device.Config{Host: r.Host(), Fields: map[string]string{"api_port": strconv.Itoa(r.Port())}},
		set(r), func() (int, bool) { s := r.State(); return s.Volume, s.Muted }}

	c, err := cast.Start(cast.Options{})
	must(t, err)
	t.Cleanup(func() { c.Close() })
	tvs["chromecast"] = loud{device.Config{Host: c.Host()}, nil, func() (int, bool) { s := c.State(); return number(t, s.Get("volume")), s.Get("muted") == true }}

	d, err := dlna.Start(dlna.Options{})
	must(t, err)
	t.Cleanup(func() { d.Close() })
	tvs["dlna"] = loud{device.Config{Host: d.Host()}, nil, func() (int, bool) { s := d.State(); return s.Volume, s.Muted }}
	for kind, tv := range tvs {
		tv.Kind, tv.Name = kind, kind
		if tv.set == nil { // the simulator has no way of its own
			tv.set = func(level int, muted bool) {
				t.Helper()
				d, err := device.Open(tv.Config)
				must(t, err)
				s, err := d.Connect(t.Context(), device.PairNever)
				must(t, err)
				defer s.Close()
				must(t, s.SetVolume(t.Context(), device.VolumeChange{To: level}))
				must(t, s.Mute(t.Context(), muted))
			}
		}
		tvs[kind] = tv
	}
	return tvs
}

func number(t *testing.T, v any) int {
	t.Helper()
	n, err := strconv.Atoi(fmt.Sprint(v))
	must(t, err)
	return n
}

// A caller's ceiling holds in every driver, for every way it has to make the TV louder, with no
// limits in the settings: nothing louder is sent.
func TestACeilingHoldsForEveryKind(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("each TV needs a loopback address of its own")
	}
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": home + "/config", "XDG_STATE_HOME": home + "/state",
		"XDG_CACHE_HOME": home + "/cache", "XDG_RUNTIME_DIR": home + "/run", "BEAM_TV": "", "BEAM_TEST_NO_WOL": "1",
		"LGTV_HOST": "", "SAMSUNGTV_HOST": "", "ANDROIDTV_HOST": "", "ROKUTV_HOST": "", "CAST_HOST": ""} {
		t.Setenv(k, v)
	}
	must(t, os.MkdirAll(home+"/run", 0o700))
	must(t, os.MkdirAll(config.KeysDir(), 0o700))
	tvs := loudTVs(t)
	for _, kind := range device.Kinds() {
		if !device.About(kind).NoNetwork && tvs[kind].set == nil {
			t.Fatalf("no simulator here for %s TVs", kind)
		}
	}
	must(t, os.MkdirAll(config.ConfigDir(), 0o700))
	conf := ""
	for kind, tv := range tvs {
		conf += fmt.Sprintf("[tv.%s]\nkind = '%s'\nhost = '%s'\n", kind, kind, tv.Host)
	}
	must(t, os.WriteFile(config.ConfigFile(), []byte(conf), 0o600))

	const ceiling = 40
	for kind, tv := range tvs {
		t.Run(kind, func(t *testing.T) {
			ctx := device.WithVolumeCeiling(t.Context(), ceiling)
			try := func(do func(device.Session) error) error {
				t.Helper()
				d, err := device.Open(tv.Config)
				must(t, err)
				s, err := d.Connect(t.Context(), device.PairIfNeeded)
				must(t, err)
				defer s.Close()
				return do(s)
			}
			ways := map[string]func(device.Session) error{
				"a step":  func(s device.Session) error { return s.SetVolume(ctx, device.VolumeChange{Step: 1}) },
				"a level": func(s device.Session) error { return s.SetVolume(ctx, device.VolumeChange{To: ceiling + 1}) },
				"unmute":  func(s device.Session) error { return s.Mute(ctx, false) },
			}
			if device.About(kind).Remote {
				ways["the volume key"] = func(s device.Session) error { return s.Key(ctx, "VOLUMEUP") }
				ways["the mute key"] = func(s device.Session) error { return s.Key(ctx, "MUTE") }
			}
			for way, do := range ways {
				tv.set(60, true)
				err := try(do)
				if level, muted := tv.at(); level != 60 || !muted {
					t.Errorf("%s: a TV above the ceiling went to %d, muted %t (%v)", way, level, muted, err)
				}
				if way == "a level" && device.About(kind).NoLevel && err != nil {
					continue // it has no levels to set
				}
				if unsupported := way == "a step" && errors.Is(err, device.ErrUnsupported); !errors.Is(err, device.ErrVolumePolicy) && !unsupported {
					t.Errorf("%s: %v isn't the limits' refusal", way, err)
				}
			}
			tv.set(ceiling, false)
			if err := try(ways["a step"]); err == nil {
				t.Error("a step at the ceiling was taken")
			}
			if level, _ := tv.at(); level != ceiling {
				t.Errorf("a step at the ceiling went to %d", level)
			}
			if device.About(kind).NoLevel { // nobody knows how loud it is, so it can only go down
				tv.set(20, true)
				if err := try(ways["unmute"]); !errors.Is(err, device.ErrVolumePolicy) {
					t.Errorf("unmute, with an unknown level: %v", err)
				}
				must(t, try(func(s device.Session) error { return s.SetVolume(ctx, device.VolumeChange{Step: -1}) }))
				if level, _ := tv.at(); level != 19 {
					t.Errorf("a step down went to %d", level)
				}
				return
			}
			tv.set(20, true)
			must(t, try(ways["unmute"]))
			if _, muted := tv.at(); muted {
				t.Error("a TV below the ceiling stayed muted")
			}
			must(t, try(func(s device.Session) error { return s.Mute(ctx, true) }))
			if _, muted := tv.at(); !muted {
				t.Error("it isn't muted")
			}
			tv.set(60, false)
			must(t, try(func(s device.Session) error { return s.SetVolume(ctx, device.VolumeChange{To: 30}) }))
			if level, _ := tv.at(); level != 30 {
				t.Errorf("turned down to 30, it's at %d", level)
			}
			// Without one, the same TV goes as loud as it's told
			tv.set(ceiling, false)
			must(t, try(func(s device.Session) error { return s.SetVolume(t.Context(), device.VolumeChange{To: ceiling + 1}) }))
			if level, _ := tv.at(); level != ceiling+1 {
				t.Errorf("without a ceiling, it's at %d", level)
			}
		})
	}
}
