// Package drivers holds what's the same for every kind of TV: the tests here run each driver
// against its simulator.
package drivers

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/androidtv"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/cec"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/chromecast"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/dlnatv"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/lg"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/roku"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/samsung"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/cast"
	"github.com/eyadsibai/rimokon/core/internal/sim/cecclient"
	"github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "cec-client" { // the CEC driver runs this program under that name
		os.Exit(cecclient.Main(os.Args[1:]))
	}
	testguard.Main(m)
}

const noLevel = "volume limit is 25 right now; can't safely increase or unmute without a known level"

// aTV is a simulated TV: its fault, once a session is open, and what it has got since then
// ("" for nothing).
type aTV struct {
	device.Config
	fault func()
	got   func() string
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// level is what of a TV's volume a command would change.
func level(volume int, muted bool) string { return fmt.Sprintf("%d %t", volume, muted) }

func lgTV(t *testing.T, state string) aTV {
	s, err := lg.Start(lg.Options{})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	const uri = "ssap://audio/getVolume"
	return aTV{device.Config{Kind: "lg", Host: s.Host()}, func() {
		switch state {
		case "refused":
			must(t, s.Set(map[string]any{"errors": map[string]any{uri: "401 insufficient permissions"}}))
		case "silent":
			must(t, s.Set(map[string]any{"unanswered": []any{uri}}))
		default:
			s.Close()
		}
	}, func() string { return level(s.State().Volume, s.State().Muted) }}
}

func samsungTV(t *testing.T, state string) aTV {
	s, err := samsung.Start(samsung.Options{})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return aTV{device.Config{Kind: "samsung", Host: s.Host()}, func() {
		switch state {
		case "refused":
			must(t, s.Set(map[string]any{"fault": "no"}))
		case "silent": // in standby REST answers, and DLNA doesn't
			must(t, s.Set(map[string]any{"power": "standby"}))
		default:
			s.Close()
		}
	}, func() string { return level(s.State().Volume, s.State().Muted) }}
}

func rokuTV(t *testing.T, _ string) aTV {
	t.Helper()
	s, err := roku.Start(roku.Options{Port: roku.FreePort, SSDPPort: roku.FreePort})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	must(t, s.Set(map[string]any{"volume": 60, "muted": true}))
	return aTV{device.Config{Kind: "roku", Host: s.Host(), Fields: map[string]string{"api_port": fmt.Sprint(s.Port())}},
		func() {}, func() string { return level(s.State().Volume, s.State().Muted) }} // it never says its level
}

func androidTV(t *testing.T, state string) aTV {
	cert, key := filepath.Join(config.KeysDir(), "androidtv-cert.pem"), filepath.Join(config.KeysDir(), "androidtv-key.pem")
	_, err := remotev2.EnsureIdentity(cert, key, "Beam", config.WritePrivate)
	must(t, err)
	text, err := os.ReadFile(cert)
	must(t, err)
	block, _ := pem.Decode(text)
	mine, err := x509.ParseCertificate(block.Bytes)
	must(t, err)
	var s *atvremote.Sim
	must(t, simkit.OwnHost(func(host string) (err error) { // on one address they'd be one TV to the limits
		s, err = atvremote.Start(atvremote.Options{Host: host, Paired: []*x509.Certificate{mine}})
		return err
	}))
	t.Cleanup(func() { s.Close() })
	// It never says its level. Without pings, a session waiting for its turn here would count as lost
	must(t, s.Set(map[string]json.RawMessage{"volume": json.RawMessage("null"), "ping_every": json.RawMessage("1")}))
	return aTV{device.Config{Kind: "androidtv", Host: s.Host(), Fields: map[string]string{
		"api_port": strconv.Itoa(s.APIPort()), "pair_port": strconv.Itoa(s.PairPort()), "mac": s.MAC()}}, func() {
		if state == "unreachable" {
			s.Close()
		}
	}, func() string { return fmt.Sprint(s.State().Keys) }}
}

func chromecastTV(t *testing.T, state string) aTV {
	s, err := cast.Start(cast.Options{})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return aTV{device.Config{Kind: "chromecast", Host: s.Host()}, func() {
		if state == "silent" {
			must(t, s.Set(map[string]any{"silent": true}))
		} else {
			s.Close()
		}
	}, func() string { return "" }}
}

func dlnaTV(t *testing.T, state string) aTV {
	s, err := dlna.Start(dlna.Options{})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return aTV{device.Config{Kind: "dlna", Host: s.Host()}, func() {
		if state == "silent" {
			must(t, s.Set(map[string]any{"power": "off"}))
		} else {
			s.Close()
		}
	}, func() string { return "" }}
}

// A volume limit asks the TV for its level before it's made louder. A TV that doesn't say it is
// refused, whatever it said instead (#839); one that can't be reached is said to be that, as its
// driver says it. Turning it down and muting it go as they did without the limits.
func TestVolumeLimitsWithoutALevel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("each TV needs a loopback address of its own")
	}
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": home + "/config", "XDG_STATE_HOME": home + "/state",
		"XDG_CACHE_HOME": home + "/cache", "XDG_RUNTIME_DIR": home + "/run", "BEAM_TV": "", "BEAM_TEST_NO_WOL": "1",
		"LGTV_HOST": "", "SAMSUNGTV_HOST": "", "ROKUTV_HOST": "", "CAST_HOST": ""} {
		t.Setenv(k, v)
	}
	must(t, os.MkdirAll(home+"/run", 0o700))
	must(t, os.MkdirAll(config.KeysDir(), 0o700))
	wait := castv2.RequestTimeout
	castv2.RequestTimeout = 2 * time.Second
	t.Cleanup(func() { castv2.RequestTimeout = wait })

	type says struct{ up, down, mute, unmute string }
	refused := func(down, mute string) says { return says{noLevel, down, mute, noLevel} }
	const (
		cantStep = "can't step its volume"
		dlnaGone = "dlna: HOST didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n" +
			"probably dropping the reply. Fix it once with:  rimokon firewall"
		lgGone       = "lost the connection to the TV"
		lgUnsure     = "sent; the TV hasn't confirmed it yet" // it asks for the level after a mute
		samsungGone  = "TV at HOST not reachable. Is it on? Try: rimokon on"
		samsungKey   = "TV at HOST didn't take the key press (%s). Is it on and paired?"
		androidGone  = "the connection to the TV closed"
		androidAgain = "TV at HOST not reachable (Couldn't connect to HOST:PORT). Is it on? Try: rimokon on" // a mute connects anew
		castGone     = "the connection to the Cast device was lost"
		castMute     = "the Cast device didn't mute (%s)"
	)
	rows := []struct {
		kind, state string
		start       func(*testing.T, string) aTV
		want        says
	}{
		{"lg", "refused", lgTV, refused("", lgUnsure)},
		{"lg", "silent", lgTV, refused("", lgUnsure)},
		{"lg", "unreachable", lgTV, says{lgGone, lgGone, lgGone, lgGone}},
		{"samsung", "refused", samsungTV, refused("", "dlna: TV rejected SetMute: ...")},
		{"samsung", "silent", samsungTV, refused(fmt.Sprintf(samsungKey, "Handshake status 503 Service Unavailable"), dlnaGone)},
		{"samsung", "unreachable", samsungTV, says{samsungGone, fmt.Sprintf(samsungKey, "[Errno 111] Connection refused"), dlnaGone, samsungGone}},
		{"androidtv", "silent", androidTV, refused("", noLevel)}, // its only mute key might unmute
		{"androidtv", "unreachable", androidTV, says{androidGone, androidGone, androidAgain, androidAgain}},
		{"roku", "silent", rokuTV, refused("", noLevel)}, // nor has it a mute key that only mutes
		{"chromecast", "silent", chromecastTV, refused("no answer in 2s", fmt.Sprintf(castMute, "Execution of mute volume timed out after 2 s."))},
		{"chromecast", "unreachable", chromecastTV, says{castGone, castGone, fmt.Sprintf(castMute, "the connection to it was lost"), castGone}},
		// A silent DLNA TV and one that's off look the same: the limits hold for both
		{"dlna", "silent", dlnaTV, says{cantStep, cantStep, dlnaGone, noLevel}},
		{"dlna", "off", dlnaTV, says{cantStep, cantStep, dlnaGone, noLevel}},
	}
	ops := []struct {
		name string
		do   func(device.Session) error
		want func(says) string
	}{
		{"up", func(s device.Session) error { return s.SetVolume(t.Context(), device.VolumeChange{Step: 1}) }, func(w says) string { return w.up }},
		{"unmute", func(s device.Session) error { return s.Mute(t.Context(), false) }, func(w says) string { return w.unmute }},
		{"down", func(s device.Session) error { return s.SetVolume(t.Context(), device.VolumeChange{Step: -1}) }, func(w says) string { return w.down }},
		{"mute", func(s device.Session) error { return s.Mute(t.Context(), true) }, func(w says) string { return w.mute }},
	}
	check := func(t *testing.T, host, op, want string, err error) {
		t.Helper()
		got := ""
		if err != nil {
			got = strings.ReplaceAll(err.Error(), host, "HOST")
			got = regexp.MustCompile("HOST:[0-9]+").ReplaceAllString(got, "HOST:PORT")
			if said, _, ok := strings.Cut(got, "<?xml"); ok {
				got = said + "..."
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", op, got, want)
		}
		if limits := strings.HasPrefix(want, "volume limit"); errors.Is(err, device.ErrVolumePolicy) != limits {
			t.Errorf("%s: %v is the limits' refusal: %t, want %t", op, err, !limits, limits)
		}
		if raises := op == "up" || op == "unmute"; raises && want != noLevel && want != cantStep && !errors.Is(err, device.ErrUnreachable) {
			t.Errorf("%s: %v isn't said to be unreachable", op, err)
		}
	}

	conf := "[volume_limits]\ntimezone = 'UTC'\n"
	limited := func(name, kind, host string) {
		conf += fmt.Sprintf("[tv.%s]\nkind = '%s'\nhost = '%s'\n[volume_limits.tv.%[1]s]\n"+
			"quiet_hours = [{from = '00:00', to = '12:00', max = 25}, {from = '12:00', to = '00:00', max = 25}]\n", name, kind, host)
	}
	limited("cec", "cec", "auto")
	type started struct {
		aTV
		sessions []device.Session
	}
	tvs := make([]started, len(rows))
	for i, r := range rows {
		tvs[i].aTV = r.start(t, r.state)
		tvs[i].Name = r.kind + "_" + r.state
		limited(tvs[i].Name, r.kind, tvs[i].Host)
	}
	must(t, os.MkdirAll(config.ConfigDir(), 0o700))
	must(t, os.WriteFile(config.ConfigFile(), []byte(conf), 0o600))
	for i := range tvs {
		for range ops {
			d, err := device.Open(tvs[i].Config)
			must(t, err)
			s, err := d.Connect(t.Context(), device.PairIfNeeded)
			must(t, err)
			t.Cleanup(func() { s.Close() })
			tvs[i].sessions = append(tvs[i].sessions, s)
		}
	}

	bin := t.TempDir()
	exe, err := os.Executable()
	must(t, err)
	must(t, os.Symlink(exe, bin+"/cec-client"))
	t.Setenv("PATH", bin)
	t.Setenv("BEAM_TEST_CEC_WAIT", "1")
	for _, r := range []struct {
		state, env, value string
		want              says
	}{
		{"no audio system", "CEC_STUB_AUDIO", "7f", refused("", "")},
		{"silent", "CEC_STUB_HANG", "gas", refused("", "cec-client didn't answer (gas) within 1s")},
		{"unreachable", "CEC_STUB_END", "gas", says{"cec-client stopped (no output)", "", "cec-client stopped (no output)", "cec-client stopped (no output)"}},
	} {
		t.Run("cec/"+r.state, func(t *testing.T) {
			t.Setenv(r.env, r.value)
			for _, op := range ops {
				d, err := device.Open(device.Config{Kind: "cec", Name: "cec", Host: "auto"})
				must(t, err)
				s, err := d.Connect(t.Context(), device.PairIfNeeded)
				must(t, err)
				check(t, "HOST", op.name, op.want(r.want), op.do(s))
				s.Close()
			}
		})
	}

	for i, r := range rows {
		t.Run(r.kind+"/"+r.state, func(t *testing.T) {
			t.Parallel()
			tv := tvs[i]
			tv.fault()
			before := tv.got()
			for n, op := range ops {
				check(t, tv.Host, op.name, op.want(r.want), op.do(tv.sessions[n]))
				if op.name == "unmute" && tv.got() != before { // nothing louder was sent
					t.Errorf("the TV was at %s, and is at %s", before, tv.got())
				}
			}
		})
	}
}
