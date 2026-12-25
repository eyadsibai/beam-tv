package androidtv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

var bg = context.Background()

// quick makes every wait of the driver's short.
func quick(t *testing.T) {
	old := []time.Duration{connectWait, startPause, closeAfter, closeQuiet, settleWait, pollEvery, stepGap, roundWait, keyGap, stepTimeout}
	connectWait, startPause, closeAfter, closeQuiet, settleWait = 5*time.Second, time.Millisecond, 50*time.Millisecond, 5*time.Millisecond, 300*time.Millisecond
	pollEvery, stepGap, roundWait, keyGap, stepTimeout = 10*time.Millisecond, time.Millisecond, 100*time.Millisecond, time.Millisecond, 5*time.Second
	t.Cleanup(func() {
		connectWait, startPause, closeAfter, closeQuiet, settleWait = old[0], old[1], old[2], old[3], old[4]
		pollEvery, stepGap, roundWait, keyGap, stepTimeout = old[5], old[6], old[7], old[8], old[9]
	})
}

func set(t *testing.T, s *atvremote.Sim, changes map[string]any) {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range changes {
		b, _ := json.Marshal(v)
		raw[k] = b
	}
	if err := s.Set(raw); err != nil {
		t.Fatal(err)
	}
}

// unpaired is a simulated TV, the driver for it as set up, and an empty scratch config.
func unpaired(t *testing.T, fields map[string]string) (*atvremote.Sim, *Driver) {
	t.Helper()
	return unpairedWith(t, fields, atvremote.Options{})
}

func unpairedWith(t *testing.T, fields map[string]string, options atvremote.Options) (*atvremote.Sim, *Driver) {
	t.Helper()
	quick(t)
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	s, err := atvremote.Start(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := map[string]string{"api_port": strconv.Itoa(s.APIPort()), "pair_port": strconv.Itoa(s.PairPort()), "mac": s.MAC()}
	for k, v := range fields {
		f[k] = v
	}
	return s, New(device.Config{Name: "living", Kind: "androidtv", Host: s.Host(), Fields: f}).(*Driver)
}

// line sets up the TV unpaired gives, at host, without its MAC address: the settings' text.
func line(t *testing.T, host string) string {
	t.Helper()
	conf := "default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '" + host + "'\n"
	if err := config.WritePrivate(config.ConfigFile(), []byte(conf)); err != nil {
		t.Fatal(err)
	}
	return conf
}

// aTV is unpaired, then paired.
func aTV(t *testing.T, fields map[string]string) (*atvremote.Sim, *Driver) {
	t.Helper()
	return pairedWith(t, fields, atvremote.Options{})
}

func pairedWith(t *testing.T, fields map[string]string, options atvremote.Options) (*atvremote.Sim, *Driver) {
	t.Helper()
	s, d := unpairedWith(t, fields, options)
	if err := ensureIdentity(bg); err != nil {
		t.Fatal(err)
	}
	c, err := d.client()
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.StartPairing(bg, net.JoinHostPort(s.Host(), strconv.Itoa(s.PairPort())))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Finish(bg, s.State().Code); err != nil {
		t.Fatal(err)
	}
	return s, d
}

func open(t *testing.T, d *Driver) *session {
	t.Helper()
	s, err := d.open(bg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// pressed are the codes of the keys the TV got.
func pressed(s *atvremote.Sim) []int {
	out := []int{}
	for _, k := range s.State().Keys {
		out = append(out, k.Code)
	}
	return out
}

func codes(t *testing.T, names ...string) []int {
	out := []int{}
	for _, n := range names {
		k, ok := remotev2.Key(n)
		if !ok {
			t.Fatalf("no key %s", n)
		}
		out = append(out, int(k))
	}
	return out
}

func says(t *testing.T, err error, kind error, msg string) {
	t.Helper()
	if err == nil || err.Error() != msg || !errors.Is(err, kind) {
		t.Errorf("error %v (kind %v), want %q (%v)", err, device.KindOf(err), msg, kind)
	}
}

func TestKeyCodes(t *testing.T) {
	for name, want := range map[string]string{"up": "DPAD_UP", " OK ": "DPAD_CENTER", "volume_up": "VOLUME_UP",
		"KEYCODE_SETTINGS": "SETTINGS", "keycode_mute": "VOLUME_MUTE", "tv_input_hdmi_3": "TV_INPUT_HDMI_3", "7": "7",
		"dpad_left": "DPAD_LEFT", "power": "POWER"} {
		got, ok := keyCode(name)
		if want, _ := remotev2.Key(want); !ok || got != want {
			t.Errorf("%q: %v %v, want %v", name, got, ok, want)
		}
	}
	for _, bad := range []string{"nonsense", "", "KEYCODE_KEYCODE_UP"} {
		if k, ok := keyCode(bad); ok {
			t.Errorf("%q is %v", bad, k)
		}
	}
	for name, android := range keys {
		if _, ok := remotev2.Key(android); !ok {
			t.Errorf("%s: the protocol has no %s", name, android)
		}
	}
	for verb, name := range mediaVerbs {
		if _, ok := keys[name]; !ok {
			t.Errorf("%s: no key %s", verb, name)
		}
	}
}

func TestAddressAndPorts(t *testing.T) {
	d := New(device.Config{Kind: "androidtv"}).(*Driver)
	_, err := d.address()
	says(t, err, device.ErrCantDo, "no TV set up yet. Run: rimokon setup")
	if _, err := d.Connect(bg, device.PairIfNeeded); err == nil || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("connecting with no TV: %v", err)
	}
	if _, err := d.PairWithCode(bg, "", strings.NewReader(""), io.Discard); err == nil || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("pairing with no TV: %v", err)
	}
	with := func(f map[string]string) *Driver {
		return New(device.Config{Kind: "androidtv", Host: "127.0.0.9", Fields: f}).(*Driver)
	}
	for _, c := range []struct {
		fields    map[string]string
		h         string
		api, pair int
		err       string
	}{
		{nil, "127.0.0.9", 6466, 6467, ""},
		{map[string]string{"api_port": "1", "pair_port": "65535"}, "127.0.0.9", 1, 65535, ""},
		{map[string]string{"api_port": "", "pair_port": "7000"}, "127.0.0.9", 6466, 7000, ""},
		{map[string]string{"api_port": "7000", "pair_port": ""}, "127.0.0.9", 7000, 6467, ""},
		{map[string]string{"api_port": "7000"}, "127.0.0.8", 6466, 6467, ""}, // another TV's
		{map[string]string{"api_port": "0"}, "127.0.0.9", 0, 0, "api_port=0 in the config isn't a port number"},
		{map[string]string{"pair_port": "65536"}, "127.0.0.9", 0, 0, "pair_port=65536 in the config isn't a port number"},
		{map[string]string{"api_port": "+80"}, "127.0.0.9", 0, 0, "api_port=+80 in the config isn't a port number"},
		{map[string]string{"api_port": "x"}, "127.0.0.9", 0, 0, "api_port=x in the config isn't a port number"},
	} {
		api, pair, err := with(c.fields).ports(c.h)
		if api != c.api || pair != c.pair || (err == nil) != (c.err == "") || err != nil && err.Error() != c.err {
			t.Errorf("%v at %s: %d %d %v", c.fields, c.h, api, pair, err)
		}
	}
	t.Setenv("ANDROIDTV_HOST", "127.0.0.8")
	if h, _ := with(nil).address(); h != "127.0.0.8" || !with(nil).elsewhere() {
		t.Errorf("ANDROIDTV_HOST: %s", h)
	}
	t.Setenv("ANDROIDTV_HOST", "127.0.0.9")
	if with(nil).elsewhere() {
		t.Error("the TV set up is elsewhere")
	}
}

func TestAdbIsSetUp(t *testing.T) {
	with := func(adb string) *Driver {
		return New(device.Config{Host: "127.0.0.9", Fields: map[string]string{"adb": adb}}).(*Driver)
	}
	for adb, want := range map[string]bool{"1": true, "yes": true, "": false, "0": false, " NO ": false, "false": false, "off": false} {
		if got := with(adb).adb(); got != want {
			t.Errorf("adb=%q: %v", adb, got)
		}
	}
	if New(device.Config{Fields: map[string]string{"adb": "1"}}).(*Driver).adb() {
		t.Error("adb=1 with no address to reach")
	}
	t.Setenv("ANDROIDTV_HOST", "127.0.0.8")
	if with("1").adb() {
		t.Error("adb=1 is the TV set up's, not ANDROIDTV_HOST's")
	}
}

func TestStatus(t *testing.T) {
	sim, d := aTV(t, nil)
	d.info.Name = "" // none is set up yet: it becomes the first
	s := open(t, d)
	st, err := s.Status(bg)
	want := device.Status{Name: "Sony BRAVIA 4K VH2", Power: "Active", App: "com.google.android.tvlauncher",
		Volume: device.Volume{Level: 25, Known: true}, Answered: device.Answered{Power: true, App: true, Volume: true}}
	if err != nil || !reflect.DeepEqual(st, want) {
		t.Errorf("status %+v %v", st, err)
	}
	if a, err := s.Foreground(bg); err != nil || a.ID != want.App {
		t.Errorf("foreground %v %v", a, err)
	}
	s.Close()
	if b, _ := os.ReadFile(config.ConfigFile()); !strings.Contains(string(b), sim.Host()) {
		t.Errorf("the address wasn't saved: %q", b)
	}

	os.Remove(config.ConfigFile())
	t.Setenv("ANDROIDTV_HOST", sim.Host())
	set(t, sim, map[string]any{"power": "standby", "volume": nil, "vendor": "", "model": ""})
	s = open(t, d)
	st, err = s.Status(bg)
	want = device.Status{Name: sim.Host(), Power: "Standby", Answered: device.Answered{Power: true, App: true}}
	if !errors.Is(err, device.ErrOff) || !reflect.DeepEqual(st, want) {
		t.Errorf("standby %+v %v", st, err)
	}
	if v, err := s.Volume(bg); err != nil || v.Known {
		t.Errorf("volume %+v %v", v, err)
	}
	s.Close()
	if _, err := os.Stat(config.ConfigFile()); err == nil {
		t.Error("ANDROIDTV_HOST's address was saved")
	}
}

// An address that can't be saved never fails status; it's logged.
func TestStatusWithAConfigItCantSave(t *testing.T) {
	_, d := aTV(t, nil)
	os.MkdirAll(config.ConfigFile(), 0o700) // a folder where the config goes
	t.Setenv("BEAM_LOG_DEBUG", "1")
	s := open(t, d)
	defer s.Close()
	if _, err := s.Status(bg); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(config.StateDir(), "beam.log"))
	if !strings.Contains(string(b), "couldn't save the TV's address") {
		t.Errorf("log %q", b)
	}
}

func TestPower(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	s.Power(bg, true)
	s.Close()
	if k := pressed(sim); len(k) != 0 {
		t.Errorf("on when on pressed %v", k)
	}
	s = open(t, d)
	s.Power(bg, false)
	s.Close()
	if sim.State().Power != "standby" {
		t.Error("off didn't")
	}
	s = open(t, d)
	s.Power(bg, false)
	s.Close()
	if k := pressed(sim); !reflect.DeepEqual(k, codes(t, "POWER")) {
		t.Errorf("off twice pressed %v", k)
	}
	if msg, err := d.Wake(bg); msg != "on" || err != nil || sim.State().Power != "on" {
		t.Errorf("wake: %q %v", msg, err)
	}
	if msg, err := d.Wake(bg); msg != "on" || err != nil || len(pressed(sim)) != 2 {
		t.Errorf("wake when on: %q %v, %v", msg, err, pressed(sim))
	}
}

func TestWakeATVThatDoesntAnswer(t *testing.T) {
	sim, d := aTV(t, nil)
	h := sim.Host()
	sim.Close()
	_, err := d.Wake(bg)
	says(t, err, device.ErrCantDo, "the TV at "+h+" doesn't answer; it's on this machine, so there's nothing to wake over the network")
	_, err = d.wakePacket("localhost")
	says(t, err, device.ErrCantDo, "the TV at localhost doesn't answer; it's on this machine, so there's nothing to wake over the network")
	// (never dialled; BEAM_TEST_NO_WOL: the packet is made, and nothing is sent)
	if msg, err := d.wakePacket("192.0.2.7"); msg != wakeNote || err != nil {
		t.Errorf("wake packet: %q %v", msg, err)
	}
	t.Run("suppressed", func(t *testing.T) {
		// BEAM_NO_DISCOVERY is set, and the TV set up is past loopback: wol sends nothing
		t.Setenv("BEAM_TEST_NO_WOL", "")
		far := New(device.Config{Host: "192.0.2.7", Fields: d.fields}).(*Driver)
		_, err := far.wakePacket("192.0.2.7")
		says(t, err, device.ErrCantDo, "not waking the TV: BEAM_NO_DISCOVERY is set, and the wake packet would leave this machine")
	})
	delete(d.fields, "mac")
	_, err = d.Wake(bg)
	says(t, err, device.ErrCantDo, "the TV doesn't answer and no MAC address is saved for Wake-on-LAN")
	t.Setenv("ANDROIDTV_HOST", "127.0.0.9")
	_, err = d.wakePacket("127.0.0.9")
	says(t, err, device.ErrCantDo, "the TV at 127.0.0.9 doesn't answer, and Wake-on-LAN needs its MAC address, which is only saved "+
		"for the configured TV (ANDROIDTV_HOST points elsewhere)")
}

// A TV that answers but refuses isn't asleep: no wake packet, its own words.
func TestWakeATVThatRefuses(t *testing.T) {
	sim, d := aTV(t, nil)
	set(t, sim, map[string]any{"forget_client": true})
	_, err := d.Wake(bg)
	says(t, err, device.ErrNotPaired, "the TV doesn't know this machine any more; pair again: rimokon -t living pair")
}

const notPairedLiving = "not paired yet. Run: rimokon -t living pair"

func TestConnectErrors(t *testing.T) {
	sim, d := unpaired(t, nil)
	_, err := d.open(bg)
	says(t, err, device.ErrNotPaired, notPairedLiving)
	ensureIdentity(bg)
	os.Remove(keyFile())
	_, err = d.open(bg)
	says(t, err, device.ErrNotPaired, notPairedLiving)
	ensureIdentity(bg)

	set(t, sim, map[string]any{"silent": []string{"api"}})
	connectWait = 200 * time.Millisecond
	// (unpaired still, so the simulator refuses; a listener that says nothing stands in)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	quiet := New(device.Config{Host: "127.0.0.1", Fields: map[string]string{
		"api_port": strconv.Itoa(l.Addr().(*net.TCPAddr).Port)}}).(*Driver)
	_, err = quiet.open(bg)
	says(t, err, device.ErrUnreachable, "TV at 127.0.0.1 not reachable (no answer). Is it on? Try: rimokon on")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := quiet.open(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, device.ErrUnreachable) {
		t.Errorf("stopped by the user: %v", err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	_, err = quiet.open(bg)
	says(t, err, device.ErrUnreachable, "TV at 127.0.0.1 not reachable (Couldn't connect to 127.0.0.1:"+port+"). Is it on? Try: rimokon on")
	if w := why("h", 1, remotev2.ErrClosed); w != "Connection closed" {
		t.Errorf("closed: %q", w)
	}
	quiet.fields["api_port"] = "0"
	_, err = quiet.open(bg)
	says(t, err, device.ErrCantDo, "api_port=0 in the config isn't a port number")
	quiet.fields = map[string]string{"pair_port": "0"}
	_, err = quiet.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	says(t, err, device.ErrCantDo, "pair_port=0 in the config isn't a port number")
}

// A TV that says nothing (off) holds status for statusConnectWait, and any other command for
// connectWait.
func TestStatusWaitsLessForATVThatsOff(t *testing.T) {
	unpaired(t, nil)
	ensureIdentity(bg)
	old := statusConnectWait
	t.Cleanup(func() { statusConnectWait = old })
	if old >= 5*time.Second {
		t.Errorf("status waits %s, and the bar asks every 5 s", old)
	}
	connectWait, statusConnectWait = 1500*time.Millisecond, 100*time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	quiet := New(device.Config{Host: "127.0.0.1", Fields: map[string]string{
		"api_port": strconv.Itoa(l.Addr().(*net.TCPAddr).Port)}}).(*Driver)
	for name, c := range map[string]struct {
		connect   func() (device.Session, error)
		from, til time.Duration
	}{"status": {func() (device.Session, error) { return quiet.ConnectForStatus(bg) }, 100 * time.Millisecond, 1400 * time.Millisecond},
		"another": {func() (device.Session, error) { return quiet.Connect(bg, device.PairIfNeeded) }, 1500 * time.Millisecond, time.Minute}} {
		began := time.Now()
		_, err := c.connect()
		says(t, err, device.ErrUnreachable, "TV at 127.0.0.1 not reachable (no answer). Is it on? Try: rimokon on")
		if took := time.Since(began); took < c.from || took > c.til {
			t.Errorf("%s waited %s", name, took)
		}
	}
}

// What went wrong with a connection is in the debug log, for a TV certificate Go can't
// read, say.
func TestAFailedConnectionIsLogged(t *testing.T) {
	sim, d := aTV(t, nil)
	t.Setenv("BEAM_LOG_DEBUG", "1")
	set(t, sim, map[string]any{"forget_client": true})
	d.open(bg)
	b, _ := os.ReadFile(filepath.Join(config.StateDir(), "beam.log"))
	if !strings.Contains(string(b), "the connection failed") || !strings.Contains(string(b), "tls: ") {
		t.Errorf("log %q", b)
	}
}

func TestSameDevice(t *testing.T) {
	sim, d := aTV(t, map[string]string{"mac": "02:00:00:00:00:99"})
	h := sim.Host()
	_, err := d.open(bg)
	says(t, err, device.ErrNotPaired, "a different device answers at "+h+" than the one saved for living. "+
		"If it's the right TV, pair it again with: rimokon -t living pair")
	for end := time.Now().Add(5 * time.Second); sim.State().Open > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the connection was left open")
		}
	}
	for _, mac := range []string{"", "garbled", strings.ReplaceAll(sim.MAC(), ":", "-"), strings.ToUpper(sim.MAC())} {
		d.fields["mac"] = mac
		s, err := d.open(bg)
		if err != nil {
			t.Errorf("mac=%q: %v", mac, err)
			continue
		}
		s.Close()
	}
	d.fields["mac"] = "02:00:00:00:00:99"
	if err := d.theTV(h, remotev2.Peer{Key: "another"}); err != nil {
		t.Errorf("no MAC address in the certificate: %v", err)
	}
	if err := d.theTV("127.0.0.9", remotev2.Peer{MAC: sim.MAC()}); err != nil {
		t.Errorf("another address: %v", err)
	}
	if a, b := config.NormMAC("AA-BB-CC-DD-EE-0f"), config.NormMAC("aa:bb:cc:dd:ee:0F"); a != "aabbccddee0f" || a != b {
		t.Errorf("%q %q", a, b)
	}
}

// ANDROIDTV_HOST's TV isn't the one whose MAC is saved.
func TestSameDeviceIsTheTVSetUp(t *testing.T) {
	sim, d := aTV(t, map[string]string{"mac": "02:00:00:00:00:99"})
	s := open(t, &Driver{host: sim.Host(), fields: map[string]string{"api_port": d.fields["api_port"]}})
	defer s.Close()
	d.host = "127.0.0.9"
	if err := d.theTV(sim.Host(), s.r.Peer()); err != nil {
		t.Error(err)
	}
}

func TestVolume(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	for _, c := range []struct{ to, got int }{{28, 28}, {28, 28}, {26, 26}, {0, 0}, {3, 3}} {
		if got, err := s.SetLevel(bg, c.to); got != c.got || err != nil || *sim.State().Volume != c.got {
			t.Errorf("vol %d: %d %v", c.to, got, err)
		}
	}
	if n := len(pressed(sim)); n != 3+2+26+3 {
		t.Errorf("%d keys", n)
	}
	set(t, sim, map[string]any{"clear": true, "volume": 18, "max": 20})
	time.Sleep(50 * time.Millisecond)
	if err := s.SetVolume(bg, device.VolumeChange{To: 50}); err != nil || *sim.State().Volume != 20 || len(pressed(sim)) != 2 {
		t.Errorf("past the most: %v, %d after %v", err, *sim.State().Volume, pressed(sim))
	}
	if v, _ := s.Volume(bg); v != (device.Volume{Level: 20, Known: true}) {
		t.Errorf("volume %+v", v)
	}
	set(t, sim, map[string]any{"clear": true})
	s.SetVolume(bg, device.VolumeChange{Step: -1})
	s.SetVolume(bg, device.VolumeChange{Step: 1})
	s.Mute(bg, false)
	s.Mute(bg, true)
	time.Sleep(50 * time.Millisecond)
	s.Mute(bg, true)
	s.Mute(bg, false)
	time.Sleep(50 * time.Millisecond)
	if k := pressed(sim); !reflect.DeepEqual(k, codes(t, "VOLUME_DOWN", "VOLUME_UP", "VOLUME_MUTE", "VOLUME_MUTE")) {
		t.Errorf("keys %v", k)
	}
	// stopped partway: the rest of the keys don't rush out
	set(t, sim, map[string]any{"clear": true})
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := s.SetLevel(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(pressed(sim)); n != 1 {
		t.Errorf("stopped, %d keys went", n)
	}
}

func TestATVThatDoesntSayItsVolume(t *testing.T) {
	sim, d := aTV(t, nil)
	set(t, sim, map[string]any{"volume": nil})
	s := open(t, d)
	defer s.Close()
	_, err := s.SetLevel(bg, 5)
	says(t, err, device.ErrCantDo, "the TV didn't say its volume, so it can't be set to a number; use vol up / down")
	s.Mute(bg, false)
	time.Sleep(50 * time.Millisecond)
	if k := pressed(sim); !reflect.DeepEqual(k, codes(t, "VOLUME_MUTE")) {
		t.Errorf("keys %v", k)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	settleWait = time.Hour
	s.Volume(ctx) // returns: a wait ends with ctx
}

func TestKeysAndInputs(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	keyGap = 80 * time.Millisecond
	start := time.Now()
	if err := s.Key(bg, "up"); err != nil || time.Since(start) < keyGap {
		t.Errorf("key: %v after %v", err, time.Since(start))
	}
	says(t, s.Key(bg, "it's"), device.ErrCantDo, `unknown key "it's"`)
	says(t, s.Key(bg, "text:my secret"), device.ErrCantDo, `unknown key 'text:...'`)
	for _, k := range []device.Key{"TEXT:my secret", " text:my secret", "KEYCODE_text:my secret", "keycode_keycode_Text:my secret"} {
		says(t, s.Key(bg, k), device.ErrCantDo, `unknown key 'text:...'`)
	}
	if err := s.Media(bg, "ff"); err != nil {
		t.Error(err)
	}
	if err := s.Media(bg, "eject"); !errors.Is(err, device.ErrUnsupported) {
		t.Errorf("eject: %v", err)
	}
	s.InputMenu(bg)
	for _, n := range []string{"1", "4"} {
		if err := s.SetInput(bg, device.Input{ID: "HDMI_" + n}); err != nil {
			t.Errorf("input %s: %v", n, err)
		}
	}
	for _, bad := range []string{"HDMI_0", "HDMI_5", "HDMI_x", "3", "HDMI_18446744073709551619"} {
		says(t, s.SetInput(bg, device.Input{ID: bad}), device.ErrCantDo, "usage: rimokon tv input [1-4]")
	}
	says(t, s.SetInput(bg, device.Input{ID: "HDMI_02"}), device.ErrCantDo, "unknown key 'TV_INPUT_HDMI_02'")
	time.Sleep(50 * time.Millisecond)
	want := codes(t, "DPAD_UP", "MEDIA_FAST_FORWARD", "TV_INPUT", "TV_INPUT_HDMI_1", "TV_INPUT_HDMI_4")
	if k := pressed(sim); !reflect.DeepEqual(k, want) {
		t.Errorf("keys %v, want %v", k, want)
	}
	for what, err := range map[string]error{"apps": second(s.Apps(bg)), "inputs": second(s.Inputs(bg)), "close": s.Quit(bg, device.App{})} {
		if !errors.Is(err, device.ErrUnsupported) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

// A connection that goes away under a command says so.
func TestALostConnection(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	sim.Close()
	<-s.r.Done()
	for what, err := range map[string]error{"key": s.Key(bg, "up"), "app": s.Open(bg, "https://example.com/x"),
		"vol": second(s.SetLevel(bg, 3)), "media": s.Media(bg, "play")} {
		if err == nil || err.Error() != "the connection to the TV closed" {
			t.Errorf("%s: %v", what, err)
		}
	}
	s.Close()
}

// Closing waits longer after keys, then says what the TV reported, its fields alone.
func TestClose(t *testing.T) {
	// The length itself, as quick shortens it below: a TV drops input it hasn't handled by then
	if closeAfter != 600*time.Millisecond {
		t.Errorf("after input, closing waits %v, where androidtv waited 600ms", closeAfter)
	}
	sim, d := aTV(t, nil)
	closeAfter = 250 * time.Millisecond
	took := func(s *session) time.Duration { start := time.Now(); s.Close(); return time.Since(start) }
	if got := took(open(t, d)); got >= closeAfter {
		t.Errorf("with nothing pressed, closing took %v", got)
	}
	typed := open(t, d)
	if err := typed.text(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	if got := took(typed); got < closeAfter {
		t.Errorf("after text, closing took %v", got)
	}
	set(t, sim, map[string]any{"refuse_keys": true})
	var said bytes.Buffer
	d.PromptTo(&said)
	s := open(t, d)
	s.Key(bg, "up")
	if got := took(s); got < closeAfter {
		t.Errorf("after a key, closing took %v", got)
	}
	if said.String() != "androidtv: the TV reported an error (it refused remote_key_inject)\n" {
		t.Errorf("said %q", said.String())
	}
	d.PromptTo(nil)
	s = open(t, d)
	s.Key(bg, "up")
	s.Close() // nowhere to say it
}

func TestFindAppDottedDisplayName(t *testing.T) {
	// The static catalogue currently has no dotted display names. Add a
	// fixture proving that a literal-looking substring can name an app.
	old := apps.Catalog
	apps.Catalog = append(append([]apps.App(nil), old...),
		apps.App{Label: "Watcha.TV Films", AndroidTV: "com.example.watcha"})
	t.Cleanup(func() { apps.Catalog = old })
	for query, want := range map[string]string{
		"watcha.tv":           "com.example.watcha",
		"WATCHA.TV":           "com.example.watcha",
		"com.Example.Missing": "com.Example.Missing",
		"Prime.Video":         "Prime.Video",
	} {
		a, err := (&Driver{}).findApp([]string{query})
		if err != nil || a.ID != want {
			t.Errorf("%q: got %v, %v; want %q", query, a, err, want)
		}
	}
}

func TestFindApp(t *testing.T) {
	for words, want := range map[string]device.App{"netflix": {ID: "com.netflix.ninja"}, "Prime Video": {ID: "com.amazon.amazonvideo.livingroom"},
		"jelly": {ID: "org.jellyfin.androidtv"}, "Prime V": {ID: "com.amazon.amazonvideo.livingroom"},
		"com.example.app": {ID: "com.example.app"}, "spotify:track:x": {ID: "spotify:track:x", Name: "the link"},
		"Prime.Video": {ID: "Prime.Video"}, "spotify:": {ID: "spotify:", Name: "the link"},
		"youtube.leanback.v4":      {ID: "com.google.android.youtube.tv"},
		"1.x:y":                    {ID: "1.x:y"},
		"https://example.com/?t=s": {ID: "https://example.com/?t=s", Name: "the link"}} {
		if a, err := (&Driver{}).findApp(strings.Fields(words)); err != nil || a != want {
			t.Errorf("%s: %+v %v", words, a, err)
		}
	}
	for _, words := range []string{"you", "peacock", "nothing"} { // several; not on Android TV; none
		_, err := (&Driver{}).findApp([]string{words})
		says(t, err, device.ErrCantDo, "no app called '"+words+"' that Rimokon knows; give its package name (e.g. com.example.app; "+
			"see: rimokon tv apps), or set up network debugging (rimokon tv adb setup) so any installed app opens by name")
	}
	for link, want := range map[string]bool{"https://x": true, "spotify:x": true, "a+b-c.1:x": true, "com.example.app": false,
		":x": false, "1a:x": false, " https://x": true, "\x00\thttps://x": true, "ht\ttp\r\ns://x": true, " com.example.app": false, "a b:x": false, "": false} {
		if hasScheme(link) != want {
			t.Errorf("scheme of %q", link)
		}
	}
}

func TestLaunch(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	const link = "https://example.com/watch?token=s3cr3t"
	const hint = "; Android TV opens apps by package through the Play Store, so it has to be there and know the app"
	if err := s.Launch(bg, device.App{ID: "com.example.app"}, nil); err != nil {
		t.Error(err)
	}
	if err := s.Open(bg, link); err != nil {
		t.Error(err)
	}
	if got := sim.State().Launches; !reflect.DeepEqual(got, []string{"market://launch?id=com.example.app", link}) {
		t.Errorf("launches %v", got)
	}
	set(t, sim, map[string]any{"refuse_link": 1})
	says(t, s.Launch(bg, device.App{ID: "com.example.app"}, nil), device.ErrCantDo, "the TV couldn't open com.example.app"+hint)
	says(t, s.Open(bg, link), device.ErrCantDo, "the TV couldn't open the link")
	says(t, s.Launch(bg, device.App{ID: "market://details?id=x", Name: "the link"}, nil), device.ErrCantDo, "the TV couldn't open the link"+hint)
	// an earlier launch's refusal isn't this one's
	set(t, sim, map[string]any{"refuse_link": 0})
	if err := s.Open(bg, link); err != nil {
		t.Errorf("after a refusal: %v", err)
	}
}

func TestPlayYouTube(t *testing.T) {
	sim, d := aTV(t, nil)
	for _, arg := range []string{"dQw4w9WgXcQ", "https://youtu.be/dQw4w9WgXcQ?t=1m5s"} {
		if err := d.PlayYouTube(bg, arg, nil); err != nil {
			t.Error(err)
		}
	}
	if got := sim.State().Launches; !reflect.DeepEqual(got, []string{"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=65s"}) {
		t.Errorf("launches %v", got)
	}
	conns := sim.State().Connections
	says(t, d.PlayYouTube(bg, "notalink!!", nil), device.ErrCantDo, "can't find a YouTube video id in the link")
	if sim.State().Connections != conns {
		t.Error("a bad link reached the TV")
	}
	set(t, sim, map[string]any{"refuse_link": 1})
	says(t, d.PlayYouTube(bg, "dQw4w9WgXcQ", nil), device.ErrCantDo, "the TV couldn't open the YouTube link")
	os.Remove(certFile())
	says(t, d.PlayYouTube(bg, "dQw4w9WgXcQ", nil), device.ErrNotPaired, notPairedLiving)
}

// ---------- pairing ----------

// typing answers each prompt on the returned writer with the next of answers (a function
// of the code on the TV's screen).
func typing(s *atvremote.Sim, answers ...func(string) string) (io.Reader, *prompts) {
	r, w := io.Pipe()
	return r, &prompts{w: w, sim: s, answers: answers}
}

type prompts struct {
	bytes.Buffer
	w       *io.PipeWriter
	sim     *atvremote.Sim
	answers []func(string) string
}

func (p *prompts) Write(b []byte) (int, error) {
	if string(b) == "code: " {
		if len(p.answers) == 0 {
			p.w.Close()
		} else {
			line := p.answers[0](p.sim.State().Code) + "\n"
			p.answers = p.answers[1:]
			go p.w.Write([]byte(line))
		}
	}
	return p.Buffer.Write(b)
}

func right(c string) string { return " " + strings.ToLower(c) + " " }
func wrong(string) string   { return "12345" }

func TestPairWithCode(t *testing.T) {
	const asks = "pairing with BRAVIA 4K VH2. The TV shows a 6-character code.\ncode: "
	const again = "that code didn't match; try again\ncode: "
	for name, c := range map[string]struct {
		answers  []func(string) string
		set      map[string]any
		out, err string
	}{
		"right":         {answers: []func(string) string{right}, out: asks},
		"at the second": {answers: []func(string) string{wrong, right}, out: asks + again},
		"three wrong":   {answers: []func(string) string{wrong, wrong, wrong, right}, out: asks + again + again + "that code didn't match; try again\n", err: "pairing didn't finish"},
		"none":          {out: asks, err: "no code given"},
		"closed":        {answers: []func(string) string{right}, set: map[string]any{"close_pairing": true}, out: asks, err: "the TV closed the pairing; try again: rimokon -t living pair"},
	} {
		t.Run(name, func(t *testing.T) {
			sim, d := unpaired(t, nil)
			if c.set != nil {
				set(t, sim, c.set)
			}
			was := line(t, sim.Host())
			in, out := typing(sim, c.answers...)
			line, err := d.PairWithCode(bg, "", in, out)
			if out.String() != c.out {
				t.Errorf("said %q", out.String())
			}
			conf, _ := os.ReadFile(config.ConfigFile())
			if c.err != "" {
				if err == nil || err.Error() != c.err || string(conf) != was || line != "" {
					t.Errorf("%q, %v, config %q", line, err, conf)
				}
				return
			}
			if line != "paired." || err != nil || !strings.Contains(string(conf), "[tv.living]\nkind = 'androidtv'\nhost = '"+sim.Host()+"'\nmac = '"+sim.MAC()+"'") {
				t.Errorf("%q, %v, config %q", line, err, conf)
			}
			s := open(t, d) // and the TV takes it
			s.Close()
		})
	}
}

func TestPairingWontReach(t *testing.T) {
	sim, d := unpaired(t, nil)
	stepTimeout = 300 * time.Millisecond
	h := sim.Host()
	nobody := "connection refused"
	if runtime.GOOS != "linux" { // a Mac has only 127.0.0.1: nothing answers at the others
		nobody = "no answer"
	}
	_, err := d.PairWithCode(bg, "127.0.0.9", strings.NewReader(""), io.Discard)
	says(t, err, device.ErrUnreachable, "can't reach an Android TV at 127.0.0.9 ("+nobody+"). Is it on?")
	set(t, sim, map[string]any{"silent": []string{"pair"}})
	_, err = d.PairWithCode(bg, h, strings.NewReader(""), io.Discard)
	says(t, err, device.ErrUnreachable, "can't reach an Android TV at "+h+" (No response from the Android TV within 0.3 seconds). Is it on?")
	// the TV goes away between a wrong code and the next pairing
	set(t, sim, map[string]any{"silent": []string{}})
	in, out := typing(sim, func(string) string { sim.Close(); return "12345" })
	_, err = d.PairWithCode(bg, h, in, out)
	if !errors.Is(err, device.ErrUnreachable) {
		t.Errorf("gone after a wrong code: %v", err)
	}
}

// ANDROIDTV_HOST's TV is paired for this command alone, unless it's the one set up.
func TestPairingElsewhereIsntSaved(t *testing.T) {
	sim, d := unpaired(t, nil)
	t.Setenv("ANDROIDTV_HOST", sim.Host())
	line(t, sim.Host())
	in, out := typing(sim, right)
	if line, err := d.PairWithCode(bg, "", in, out); line != "paired." || err != nil {
		t.Errorf("the TV set up: %q %v", line, err)
	}
	os.Remove(config.ConfigFile())
	// elsewhere, the ports are the usual ones: so listen there, on an address of our own
	s2, err := atvremote.Start(atvremote.Options{Host: "127.0.0.1", PairPort: pairPort})
	if err != nil {
		t.Skip("the pairing port is in use:", err)
	}
	defer s2.Close()
	t.Setenv("ANDROIDTV_HOST", s2.Host())
	d.host = "127.0.0.9"
	in, out = typing(s2, right)
	line, err := d.PairWithCode(bg, "", in, out)
	if err != nil || line != "paired; not saved, since ANDROIDTV_HOST names a TV other than the one set up (rimokon setup <ip> sets it up)" {
		t.Errorf("elsewhere: %q %v", line, err)
	}
	if _, err := os.Stat(config.ConfigFile()); err == nil {
		t.Error("saved")
	}
	in, out = typing(s2, right) // its address given: set up
	if line, err := d.PairWithCode(bg, s2.Host(), in, out); line != "paired." || err != nil {
		t.Errorf("by address: %q %v", line, err)
	}
}

// Ctrl-C ends pairing wherever it waits.
func TestPairingStopped(t *testing.T) {
	sim, d := unpaired(t, nil)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := d.PairWithCode(ctx, "", strings.NewReader(""), io.Discard); err != context.Canceled {
		t.Errorf("before it starts: %v", err)
	}
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel = context.WithCancel(bg)
	stop := writerFunc(func(b []byte) {
		if string(b) == "code: " {
			cancel()
		}
	})
	if _, err := d.PairWithCode(ctx, "", r, stop); err != context.Canceled {
		t.Errorf("at the prompt: %v", err)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0") // takes the connection, says nothing
	defer l.Close()
	ctx, cancel = context.WithTimeout(bg, 200*time.Millisecond)
	defer cancel()
	q := New(device.Config{Host: "127.0.0.1", Fields: map[string]string{"pair_port": strconv.Itoa(l.Addr().(*net.TCPAddr).Port)}}).(*Driver)
	if _, err := q.PairWithCode(ctx, "", strings.NewReader(""), io.Discard); err != context.DeadlineExceeded {
		t.Errorf("reading its certificate: %v", err)
	}
	set(t, sim, map[string]any{"silent": []string{"pair"}})
	ctx, cancel = context.WithTimeout(bg, 500*time.Millisecond)
	defer cancel()
	if _, err := d.PairWithCode(ctx, "", strings.NewReader(""), io.Discard); err != context.DeadlineExceeded {
		t.Errorf("in the first steps: %v", err)
	}
}

type writerFunc func([]byte)

func (f writerFunc) Write(b []byte) (int, error) { f(b); return len(b), nil }

func TestReadLine(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("one\ntwo"))
	for _, want := range []string{"one", "two"} { // the last with no line end
		if s, ok := readLine(bg, r); s != want || !ok {
			t.Errorf("%q %v, want %q", s, ok, want)
		}
	}
	if s, ok := readLine(bg, r); s != "" || ok {
		t.Errorf("at the end: %q %v", s, ok)
	}
}

// ---------- the identity's files ----------

func TestTighten(t *testing.T) {
	_, d := aTV(t, nil)
	mode := func(p string) os.FileMode { st, _ := os.Stat(p); return st.Mode().Perm() }
	loosen := func() {
		os.Chmod(config.KeysDir(), 0o755)
		os.Chmod(certFile(), 0o644)
		os.Chmod(keyFile(), 0o640)
	}
	check := func(when string) {
		if a, b, c := mode(config.KeysDir()), mode(certFile()), mode(keyFile()); a != 0o700 || b != 0o600 || c != 0o600 {
			t.Errorf("%s: %v %v %v", when, a, b, c)
		}
	}
	loosen()
	open(t, d).Close()
	check("connecting")
	loosen()
	d.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	check("pairing")
	os.Chmod(config.KeysDir(), 0o500) // nobody else's already: left as they are
	os.Chmod(keyFile(), 0o400)
	tighten()
	if a, b := mode(config.KeysDir()), mode(keyFile()); a != 0o500 || b != 0o400 {
		t.Errorf("made looser: %v %v", a, b)
	}
	os.Chmod(config.KeysDir(), 0o700)
	elsewhere := filepath.Join(t.TempDir(), "key") // a link's target is someone else's to mind
	os.Rename(keyFile(), elsewhere)
	os.Chmod(elsewhere, 0o644)
	os.Symlink(elsewhere, keyFile())
	tighten()
	if m := mode(elsewhere); m != 0o644 {
		t.Errorf("a link's target: %v", m)
	}
}

// The identity is made under a lock, so two pairings at once end up with one.
func TestTheIdentityLock(t *testing.T) {
	_, d := unpaired(t, nil)
	unlock, err := config.LockState(bg, identityLock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
	defer cancel()
	if _, err := d.PairWithCode(ctx, "", strings.NewReader(""), io.Discard); err != context.DeadlineExceeded {
		t.Errorf("while another holds it: %v", err)
	}
	if _, err := os.Stat(certFile()); err == nil {
		t.Error("made without the lock")
	}
	unlock()
	if err := ensureIdentity(bg); err != nil { // and let go of after
		t.Fatal(err)
	}
	if err := ensureIdentity(bg); err != nil {
		t.Fatal(err)
	}
	os.Remove(certFile()) // a certificate that can't be read says so
	os.Mkdir(certFile(), 0o700)
	_, err = d.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	says(t, err, device.ErrCantDo, "can't make this machine's certificate: [Errno 21] Is a directory")
}

// Pairing that works but can't be saved says so.
func TestPairedButNotSaved(t *testing.T) {
	sim, d := unpaired(t, nil)
	os.MkdirAll(config.ConfigFile(), 0o700)
	in, out := typing(sim, right)
	_, err := d.PairWithCode(bg, "", in, out)
	if err == nil || !strings.HasPrefix(err.Error(), "paired, but the TV couldn't be saved: ") {
		t.Errorf("%v", err)
	}
}

// ---------- what each wait and check is for ----------

// The volume comes a moment after connecting: each command waits for its own.
func TestWhatTheTVSaysLate(t *testing.T) {
	sim, d := aTV(t, nil)
	late := func(changes map[string]any) {
		go func() {
			time.Sleep(100 * time.Millisecond)
			raw := map[string]json.RawMessage{}
			for k, v := range changes {
				raw[k], _ = json.Marshal(v)
			}
			sim.Set(raw)
		}()
	}
	settleWait = 5 * time.Second
	quiet := func() *session {
		set(t, sim, map[string]any{"volume": nil, "app": ""})
		return open(t, d)
	}
	s := quiet()
	late(map[string]any{"app": "com.late", "volume": 7, "muted": true})
	st, err := s.Status(bg)
	if err != nil || st.App != "com.late" || st.Volume != (device.Volume{Level: 7, Known: true, Muted: true}) {
		t.Errorf("status %+v %v", st, err)
	}
	s.Close()
	s = quiet()
	late(map[string]any{"volume": 8, "muted": true})
	if v, _ := s.Volume(bg); v != (device.Volume{Level: 8, Known: true, Muted: true}) {
		t.Errorf("volume %+v", v)
	}
	s.Close()
	s = quiet()
	late(map[string]any{"app": "com.late"})
	if a, err := s.Foreground(bg); a.ID != "com.late" || err != nil {
		t.Errorf("foreground %v %v", a, err)
	}
	s.Close()
	// an app it never says is waited for by foreground, and not by the status
	set(t, sim, map[string]any{"volume": 5, "app": ""})
	s = open(t, d)
	waitVolume(t, s)
	start := time.Now()
	if st, err := s.Status(bg); err != nil || st.App != "" || !st.Answered.App || time.Since(start) >= settleWait {
		t.Errorf("no app: %+v %v after %v", st, err, time.Since(start))
	}
	start, settleWait = time.Now(), 200*time.Millisecond
	if a, err := s.Foreground(bg); a.ID != "" || err != nil || time.Since(start) < settleWait {
		t.Errorf("foreground %v %v after %v", a, err, time.Since(start))
	}
	s.Close()
}

// Keys a TV drops are made up for in the next round, once it has said where it got to.
func TestVolumeRounds(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	s.volume(bg)
	set(t, sim, map[string]any{"refuse_keys": true})
	if got, err := s.SetLevel(bg, 27); got != 25 || err != nil || len(pressed(sim)) != 3*2 {
		t.Errorf("a TV that drops every key: %d %v after %d keys, want three rounds of 2", got, err, len(pressed(sim)))
	}
	set(t, sim, map[string]any{"clear": true})
	roundWait = 400 * time.Millisecond
	go func() {
		time.Sleep(200 * time.Millisecond) // the first round's keys are out: the next one's work
		sim.Set(map[string]json.RawMessage{"refuse_keys": json.RawMessage("false")})
	}()
	stepGap = 0
	if got, err := s.SetLevel(bg, 28); got != 28 || err != nil {
		t.Errorf("after a round dropped: %d %v", got, err)
	}
	if n := len(pressed(sim)); n != 6 {
		t.Errorf("%d keys, want 3 dropped and 3 taken", n)
	}
	start := time.Now()
	if got, err := s.SetLevel(bg, 28); got != 28 || err != nil || time.Since(start) >= roundWait {
		t.Errorf("there already: %d %v after %v", got, err, time.Since(start))
	}
	if got, err := s.SetLevel(bg, -2); got != 0 || err != nil || len(pressed(sim)) != 6+28 {
		t.Errorf("below none: %d %v, %d keys", got, err, len(pressed(sim)))
	}
}

func TestWaits(t *testing.T) {
	sim, d := aTV(t, nil)
	startPause = 200 * time.Millisecond
	start := time.Now()
	s := open(t, d)
	if time.Since(start) < startPause {
		t.Errorf("connecting took %v: no pause", time.Since(start))
	}
	s.Close()
	ctx, cancel := context.WithCancel(bg)
	cancel()
	start = time.Now()
	if sleep(ctx, time.Hour); time.Since(start) > time.Minute {
		t.Error("a wait went on past ctx")
	}
	d.PlayYouTube(bg, "dQw4w9WgXcQ", nil)
	for end := time.Now().Add(5 * time.Second); sim.State().Open > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("youtube left its connection open")
		}
	}
	// the TV goes away between its answer and the POWER key
	set(t, sim, map[string]any{"power": "standby"})
	startPause = 400 * time.Millisecond
	go func() { time.Sleep(200 * time.Millisecond); sim.Close() }()
	if msg, err := d.Wake(bg); msg != "" || err == nil || err.Error() != "the connection to the TV closed" {
		t.Errorf("waking a TV that went away: %q %v", msg, err)
	}
}

func TestAnAppsNameThatStartsAnothers(t *testing.T) {
	// YouTube, though YouTube Music starts so too
	if a, err := (&Driver{}).findApp([]string{"YouTube"}); err != nil || a.ID != "com.google.android.youtube.tv" {
		t.Errorf("%+v %v", a, err)
	}
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	says(t, s.SetInput(bg, device.Input{ID: "HDMI_x2"}), device.ErrCantDo, "usage: rimokon tv input [1-4]")
	if k := pressed(sim); len(k) != 0 {
		t.Errorf("pressed %v", k)
	}
}

// A TV whose certificate has no name is called by its address; one that isn't an Android
// TV at all is given up on at once; each pairing's connection is closed before the next.
func TestPairingConnections(t *testing.T) {
	quick(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var mu sync.Mutex
	taken := 0
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			taken++
			mu.Unlock()
			c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
			c.Close()
		}
	}()
	d := New(device.Config{Host: "127.0.0.1", Fields: map[string]string{"pair_port": strconv.Itoa(l.Addr().(*net.TCPAddr).Port)}}).(*Driver)
	_, err := d.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	says(t, err, device.ErrUnreachable, "can't reach an Android TV at 127.0.0.1 (no answer). Is it on?")
	mu.Lock()
	if taken != 1 {
		t.Errorf("%d connections", taken)
	}
	mu.Unlock()

	sim, d := unpaired(t, nil)
	set(t, sim, map[string]any{"drop_pairing": true})
	_, err = d.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	says(t, err, device.ErrUnreachable, "can't reach an Android TV at "+sim.Host()+" (Connection has been lost). Is it on?")
	set(t, sim, map[string]any{"drop_pairing": false, "refuse_pairing": 401})
	_, err = d.PairWithCode(bg, "", strings.NewReader(""), io.Discard)
	says(t, err, device.ErrUnreachable, "can't reach an Android TV at "+sim.Host()+" (Received status: 401). Is it on?")
	set(t, sim, map[string]any{"refuse_pairing": 0})

	set(t, sim, map[string]any{"drop_pairing": false})
	idle := func(string) string { // (when the next code is asked for, the last one's connection is gone)
		for end := time.Now().Add(5 * time.Second); sim.State().PairOpen != 1; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("%d pairing connections open", sim.State().PairOpen)
				break
			}
		}
		return "12345"
	}
	in, out := typing(sim, idle, idle, idle)
	d.PairWithCode(bg, "", in, out)
	for end := time.Now().Add(5 * time.Second); sim.State().PairOpen != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("pairing left its connection open")
		}
	}
}

func TestPairingATVWithNoName(t *testing.T) {
	_, d := unpaired(t, nil)
	blank, err := atvremote.Start(atvremote.Options{Name: "sim/"}) // its name's last part is empty
	if err != nil {
		t.Fatal(err)
	}
	defer blank.Close()
	d.host, d.fields["pair_port"] = blank.Host(), strconv.Itoa(blank.PairPort())
	var out bytes.Buffer
	d.PairWithCode(bg, "", strings.NewReader(""), &out)
	if !strings.HasPrefix(out.String(), "pairing with "+blank.Host()+". ") {
		t.Errorf("%q", out.String())
	}
}

// Ctrl-C once the code is typed, and as a new pairing starts after a wrong one.
func TestPairingStoppedLater(t *testing.T) {
	sim, d := unpaired(t, nil)
	stepTimeout = 10 * time.Second
	for name, code := range map[string]func(string) string{"the code's answer": right, "a new pairing": wrong} {
		set(t, sim, map[string]any{"silent": []string{}, "mute_secret": true})
		ctx, cancel := context.WithCancel(bg)
		in, out := typing(sim, func(c string) string {
			set(t, sim, map[string]any{"silent": []string{"pair"}})
			time.AfterFunc(300*time.Millisecond, cancel)
			return code(c)
		})
		if _, err := d.PairWithCode(ctx, "", in, out); err != context.Canceled {
			t.Errorf("%s: %v", name, err)
		}
		cancel()
	}
}

func waitVolume(t *testing.T, s *session) {
	t.Helper()
	if s.volume(bg) == nil {
		t.Fatal("the TV never said its volume")
	}
}

// The identity's files are written with the lock held, not only after it was free once.
func TestTheIdentityLockIsHeldWhileItsMade(t *testing.T) {
	unpaired(t, nil)
	old := writePrivate
	defer func() { writePrivate = old }()
	written := 0
	writePrivate = func(p string, b []byte) error {
		written++
		ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
		defer cancel()
		if unlock, err := config.LockState(ctx, identityLock); err == nil {
			unlock()
			t.Errorf("%s was written without the lock", filepath.Base(p))
		}
		return old(p, b)
	}
	if err := ensureIdentity(bg); err != nil || written != 2 {
		t.Errorf("%d files, %v", written, err)
	}
}

// Pairing by address saves the MAC on that TV's line, whichever TV this command was for
// ($BEAM_TV, as beam exports it), and on both lines when two are that TV's.
func TestTheMACGoesToTheTVPaired(t *testing.T) {
	sim, d := unpaired(t, nil)
	h := sim.Host()
	line := "api_port = " + d.fields["api_port"] + "\npair_port = " + d.fields["pair_port"] + "\n"
	conf := "default = 'other'\n[tv.other]\nkind = 'androidtv'\nhost = '127.0.0.9'\nmac = '02:00:00:00:00:09'\n" +
		"[tv.first]\nkind = 'androidtv'\nhost = '" + h + "'\n" + line +
		"[tv.living]\nkind = 'androidtv'\nhost = '" + h + "'\n" + line + "mac = '02:00:00:00:00:99'\n"
	for _, address := range []string{h, ""} {
		os.MkdirAll(config.ConfigDir(), 0o700)
		os.WriteFile(config.ConfigFile(), []byte(conf), 0o600)
		t.Setenv("BEAM_TV", "other")
		in, out := typing(sim, right)
		if _, err := d.PairWithCode(bg, address, in, out); err != nil {
			t.Fatal(err)
		}
		s, err := config.Settings()
		if err != nil {
			t.Fatal(err)
		}
		_, all := config.TVs(s)
		if all["other"].Value("mac") != "02:00:00:00:00:09" || all["first"].Value("mac") != sim.MAC() || all["living"].Value("mac") != sim.MAC() ||
			s.Value("BEAM_TV") != "living" { // (the one it was for, not the first there)
			b, _ := os.ReadFile(config.ConfigFile())
			t.Errorf("pair %q: %s", address, b)
		}
	}
}

// A TV with no name in the config (none that beam makes) is this TV.
func TestADifferentDeviceWithNoName(t *testing.T) {
	sim, d := aTV(t, map[string]string{"mac": "02:00:00:00:00:99"})
	d.info.Name = ""
	_, err := d.open(bg)
	says(t, err, device.ErrNotPaired, "a different device answers at "+sim.Host()+" than the one saved for this TV. "+
		"If it's the right TV, pair it again with: rimokon pair")
}

// What a TV without a feature lacks is said in the library's fixed words, once closed.
func TestATVWithoutAFeature(t *testing.T) {
	sim, d := aTV(t, nil)
	var said bytes.Buffer
	d.PromptTo(&said)
	const storage = " Try clearing the storage of the Android TV Remote Service system app. On the Android TV device, go to " +
		"Settings > Apps > See all apps > Show system apps. Then, select Android TV Remote Service > Storage > Clear data/storage.\n"
	const keys = "androidtv: the TV reported an error: Device doesn't support sending keys." + storage
	const links = "androidtv: the TV reported an error: Device doesn't support sending app links." + storage
	all := remotev2.ClientFeatures
	for features, want := range map[int]string{all: "", all &^ remotev2.FeatureKey: keys, all &^ remotev2.FeatureAppLink: links,
		all &^ remotev2.FeatureKey &^ remotev2.FeatureAppLink: keys + links} {
		said.Reset()
		set(t, sim, map[string]any{"features": features})
		open(t, d).Close()
		if said.String() != want {
			t.Errorf("features %b: %q", features, said.String())
		}
	}
}

// On a fresh remote connection the app can be open before Android's input
// method has handed over its focused editor. The saved pairing changes nothing.
func TestTypingWaitsForTheFocusedEditor(t *testing.T) {
	sim, d := aTV(t, nil)
	settleWait = 2 * time.Second
	set(t, sim, map[string]any{"app": "com.example.search", "ime_field": false})
	// Signal after two absent-editor observations, proving the sender
	// entered the wait loop. One observation could be an immediate send.
	observed := make(chan struct{})
	absent := 0
	previous := editorReady
	t.Cleanup(func() { editorReady = previous })
	editorReady = func(st remotev2.State) bool {
		ready := previous(st)
		if !ready {
			absent++
			if absent == 2 {
				close(observed)
			}
		}
		return ready
	}
	ctx, cancel := context.WithTimeout(bg, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.TypeText(ctx, "rimokon test", false, false) }()
	defer func() {
		cancel()
		if done != nil {
			<-done
		}
	}()
	select {
	case <-observed:
	case err := <-done:
		done = nil
		t.Fatalf("typing returned before observing an absent editor: %v", err)
	case <-ctx.Done():
		t.Fatal("typing never observed an absent editor")
	}
	if got := sim.State().Edits; len(got) != 0 {
		t.Fatalf("edit sent before editor handover: %+v", got)
	}
	set(t, sim, map[string]any{"app": "com.example.search.editor", "ime_field": true})
	if err := <-done; err != nil {
		done = nil
		t.Fatal(err)
	}
	done = nil
	state := sim.State()
	if len(state.Edits) != 1 || state.Edits[0].Text != "rimokon test" || state.Edits[0].FieldCounter != 1 || state.Edits[0].ImeCounter != state.IMECounter {
		t.Fatalf("expected one edit with the announced counters: %+v (IME %d)", state.Edits, state.IMECounter)
	}
}

// A wrong code on a pairing the TV has closed meanwhile starts another: never more than
// three prompts.
func TestWrongCodesOnClosedPairingsEnd(t *testing.T) {
	sim, d := unpaired(t, nil)
	asked := 0
	closed := func(string) string { asked++; set(t, sim, map[string]any{"end_pairings": true}); return "12345" }
	in, out := typing(sim, closed, closed, closed, closed, closed)
	_, err := d.PairWithCode(bg, "", in, out)
	if err == nil || err.Error() != "pairing didn't finish" || asked != 3 {
		t.Errorf("asked %d times, %v", asked, err)
	}
}

// A MAC that can't be saved isn't "paired.": the TV would be refused again.
func TestAMACAReadOnlyConfigSets(t *testing.T) {
	sim, d := unpaired(t, nil)
	conf := "default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '" + sim.Host() + "'\nmac = '02:00:00:00:00:99'\n"
	os.MkdirAll(config.ConfigDir(), 0o700)
	store := t.TempDir() // as home-manager's: the config links into a folder that's read-only
	os.WriteFile(filepath.Join(store, "config"), []byte(conf), 0o400)
	os.Remove(config.ConfigFile())
	if err := os.Symlink(filepath.Join(store, "config"), config.ConfigFile()); err != nil {
		t.Fatal(err)
	}
	os.Chmod(store, 0o500)
	defer os.Chmod(store, 0o700)
	if config.ConfigWritable() {
		t.Skip("root writes what's read-only")
	}
	in, out := typing(sim, right)
	msg, err := d.PairWithCode(bg, "", in, out)
	says(t, err, device.ErrCantDo, "paired, but the TV's MAC address couldn't be saved: your config ("+config.ConfigFile()+
		") is read-only (e.g. managed by home-manager) and sets mac = '02:00:00:00:00:99' on [tv.living]; set mac = '"+sim.MAC()+"' there")
	if msg != "" {
		t.Errorf("said %q", msg)
	}
}

// Info is a long press of OK, as on Google's own remotes, which have no Info key ("Long press
// the select button to view details and actions"). Android's KEYCODE_INFO, which few apps
// act on, is still sent by that name.
func TestInfoIsALongPressOfOK(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	hold := infoHold
	infoHold = 300 * time.Millisecond
	t.Cleanup(func() { infoHold = hold })
	center := codes(t, "DPAD_CENTER")[0]
	for _, name := range []device.Key{"INFO", "info", " Info "} {
		before := len(sim.State().Keys)
		if err := s.Key(bg, name); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		eventually(t, "the long press", func() bool { return len(sim.State().Keys) >= before+2 })
		ks := sim.State().Keys[before:]
		if len(ks) != 2 || ks[0].Code != center || ks[0].Direction != int(remotev2.StartLong) ||
			ks[1].Code != center || ks[1].Direction != int(remotev2.EndLong) {
			t.Fatalf("%q: the TV got %+v, want OK held (StartLong, then EndLong)", name, ks)
		}
		if held := ks[1].At - ks[0].At; held < 0.25 {
			t.Errorf("%q: OK held %.3f s, want %v", name, held, infoHold)
		}
	}
	before := len(sim.State().Keys)
	if err := s.Key(bg, "KEYCODE_INFO"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "KEYCODE_INFO", func() bool { return len(sim.State().Keys) > before })
	if k := sim.State().Keys[before:]; len(k) != 1 || k[0].Code != codes(t, "INFO")[0] || k[0].Direction != int(remotev2.Short) {
		t.Errorf("KEYCODE_INFO: the TV got %+v", k)
	}
}

func TestVolumePolicyMuteDoesNotTrustAnOldSession(t *testing.T) {
	sim, d := aTV(t, nil)
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`[tv.living]
kind="androidtv"
host=%q
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`, sim.Host())
	if err := os.WriteFile(config.ConfigFile(), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []bool{false, true} {
		set(t, sim, map[string]any{"clear": true, "volume": 25, "muted": false})
		s := open(t, d)
		v, err := s.Volume(bg)
		if err != nil || !v.Known || v.Muted {
			t.Fatalf("initial volume: %+v %v", v, err)
		}
		// The old session retains its report while the TV changes its mute
		// state and stops reporting volume. A toggle would now unmute it.
		set(t, sim, map[string]any{"volume": nil, "muted": true})
		if raw {
			err = s.Key(bg, "MUTE")
		} else {
			err = s.Mute(bg, true)
		}
		s.Close()
		if !errors.Is(err, device.ErrVolumePolicy) || !sim.State().Muted || len(pressed(sim)) != 0 {
			t.Errorf("raw=%t sent a toggle from an old report: %v, muted=%t keys=%v", raw, err, sim.State().Muted, pressed(sim))
		}
	}
}

func TestVolumePolicyAndroidStopsAnIncreaseWhenQuietHoursStart(t *testing.T) {
	sim, d := aTV(t, nil)
	s := open(t, d)
	defer s.Close()
	stepGap = time.Second
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	settings := fmt.Sprintf(`[tv.living]
kind="androidtv"
host=%q
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
`, sim.Host())
	write := func(windows string) {
		path := config.ConfigFile() + ".test"
		if err := os.WriteFile(path, []byte(settings+windows), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, config.ConfigFile()); err != nil {
			t.Fatal(err)
		}
	}
	write(fmt.Sprintf(`quiet_hours=[{from=%q,to=%q,max=25}]`, now.Add(time.Hour).Format("15:04"), now.Add(2*time.Hour).Format("15:04")))
	ctx, cancel := context.WithTimeout(bg, 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.SetLevel(ctx, 29); done <- err }()
	end := time.Now().Add(3 * time.Second)
	for len(pressed(sim)) == 0 && time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	if len(pressed(sim)) == 0 {
		cancel()
		<-done
		t.Fatal("first permitted key did not arrive")
	}
	write(`quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]`)
	if err := <-done; !errors.Is(err, device.ErrVolumePolicy) {
		t.Errorf("want policy refusal at next upward key: %v", err)
	}
	if keys := pressed(sim); len(keys) != 1 {
		t.Errorf("sent %v: later keys crossed the new cap", keys)
	}
}

func TestVolumePolicyMuteRefusesAStaleReportWhenLimitsAppear(t *testing.T) {
	sim, d := aTV(t, nil)
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	set(t, sim, map[string]any{"clear": true, "volume": 25, "muted": false})
	s := open(t, d)
	defer s.Close()
	v, err := s.Volume(bg)
	if err != nil || !v.Known || v.Muted {
		t.Fatalf("initial volume: %+v %v", v, err)
	}
	// The route selected the existing connection before the limit was
	// configured. Its report is now stale; a toggle would unmute the TV.
	set(t, sim, map[string]any{"volume": nil, "muted": true})
	settings := fmt.Sprintf("[tv.living]\nkind=\"androidtv\"\nhost=%q\n[volume_limits]\ntimezone=\"UTC\"\n[volume_limits.tv.living]\nquiet_hours=[{from=\"00:00\",to=\"12:00\",max=20},{from=\"12:00\",to=\"00:00\",max=20}]\n", sim.Host())
	if err := os.WriteFile(config.ConfigFile(), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	err = s.mute(bg, true, 0, false, false)
	if err == nil {
		eventually(t, "the unsafe mute toggle", func() bool { return len(pressed(sim)) > 0 })
	}
	if !errors.Is(err, device.ErrVolumePolicy) || !sim.State().Muted || len(pressed(sim)) != 0 {
		t.Errorf("stale policy decision allowed a toggle: %v, muted=%t keys=%v", err, sim.State().Muted, pressed(sim))
	}
}

// A TV that's removed, or replaced by another under its name, while this computer pairs with it or uses it
// gets nothing saved, and the one that has its name now gets none of its keys.
func TestNothingsSavedForATVThatsGone(t *testing.T) {
	const den = "[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.9'\n"
	const another = den + "[tv.living]\nkind = 'androidtv'\nhost = '127.0.0.8'\nadb = true\n"
	for name, now := range map[string]string{"removed": den, "another has its name": another} {
		t.Run(name, func(t *testing.T) {
			sim, d := unpaired(t, nil)
			line(t, sim.Host())
			gone := func(code string) string {
				if err := config.WritePrivate(config.ConfigFile(), []byte(now)); err != nil {
					t.Error(err)
				}
				return right(code)
			}
			in, out := typing(sim, gone)
			_, err := d.PairWithCode(bg, "", in, out)
			says(t, err, device.ErrCantDo, errGone.Error())
			s := open(t, d) // the TV has let this computer in, and its key is learned from here on
			s.Status(bg)
			s.Close()
			if set, err := config.SetOpenedTVFields(d.opened(sim.Host()), "adb", config.Field{Key: "adbport", Value: "41111"}); set || err != nil {
				t.Errorf("its port was saved: %v", err)
			}
			if conf, _ := os.ReadFile(config.ConfigFile()); string(conf) != now {
				t.Errorf("the settings are now\n%s", conf)
			}
			if _, err := os.Stat(fingerprintFile("living")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("its fingerprint was kept: %v", err)
			}
		})
	}
}
