//go:build linux || darwin

package androidtv

import (
	"crypto/x509"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// playing13 is what plays in dumpsys-media_session-13.txt, as status prints it.
const playing13 = "title:   Stranger Things, Chapter One: The Vanishing\nchannel: Season 1\nstate:   paused\n" +
	"position: 30:34\n"

func TestStatus(t *testing.T) {
	h := newTV(t)
	h.Beam("status").Want(0, status, "")
	h.wantKeys()
}

func TestStatus_WithASpeaker(t *testing.T) {
	// Its line comes after the TV's (nothing answers at its address); beam tv status is the TV's alone
	h := newTV(t)
	h.ConfigTOML("default = 'living'\n" + h.table("living", line{}) + "speaker = 'den'\n[speaker.den]\nkind = 'heos'\nhost = '127.0.0.1'\nport = 1\n")
	h.Beam("status").Want(0, status+"heos:    volume ?\n", "")
	h.Beam("tv", "status").Want(0, status, "")
}

func TestStatus_TVStatus(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "status").Want(0, status, "")
}

func TestStatus_Standby(t *testing.T) {
	// beam tv status exits 1 in standby, after printing it (as androidtv did); beam status still exits 0
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("status").Want(0, standby, "")
	h.Beam("tv", "status").Want(1, standby, "")
}

func TestStatus_Unreachable(t *testing.T) {
	h := newTV(t)
	h.tv(line{host: nowhere})
	h.Beam("status").WantMatch(0, "", notReachable(nowhere))
	h.Beam("tv", "status").WantMatch(1, "", notReachable(nowhere))
}

func TestStatus_ATVThatNeverAnswers(t *testing.T) {
	// The connection is taken but nothing said: status gives it 4 s (androidtv gave it 10)
	// (timed from when the TV took the connection, so beam's own start isn't counted)
	h := newTV(t)
	h.sim.Set(to{"silent": []string{"api"}})
	p := h.Start("status")
	p.CloseInput()
	h.Until("the connection", func() bool { return h.state().Admitted > 0 })
	took := time.Now()
	p.Wait().Want(0, "", errf("TV at %s not reachable (no answer). Is it on? Try: rimokon on", h.host))
	if took := time.Since(took); took >= 6*time.Second {
		t.Errorf("status took %v after the TV took the connection", took)
	}
}

func TestStatus_ATVThatDoesntSayItsVolume(t *testing.T) {
	// It waits 2 s for the volume (as androidtv did), then leaves the line out
	h := newTV(t)
	h.sim.Set(to{"volume": nil})
	h.Beam("status").Want(0, strings.Replace(status, "volume:  25\n", "", 1), "")
}

func TestStatus_Muted(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"muted": true, "volume": 7})
	h.Beam("status").Want(0, strings.Replace(status, "volume:  25\n", "volume:  7 (muted)\n", 1), "")
}

func TestStatus_AnotherApp(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"app": "com.netflix.ninja"})
	h.Beam("status").Want(0, strings.Replace(status, launcher, "com.netflix.ninja", 1), "")
}

func TestStatus_ATVWithNoVendor(t *testing.T) {
	// The name is the vendor and model the TV gives, whichever it gives; none: the address
	h := newTV(t)
	h.sim.Set(to{"vendor": "", "model": "Chromecast"})
	h.Beam("status").Want(0, strings.Replace(status, "Sony BRAVIA 4K VH2", "Chromecast", 1), "")
	h.sim.Set(to{"vendor": "", "model": ""})
	h.Beam("status").Want(0, strings.Replace(status, "Sony BRAVIA 4K VH2", h.host, 1), "")
}

func TestStatus_NotPaired(t *testing.T) {
	h := newTV(t)
	must(t, os.Remove(h.Path(keys, "androidtv-cert.pem")))
	h.Beam("status").Want(0, "", errf("not paired yet. Run: rimokon -t living pair"))
	if n := h.state().Connections; n != 0 {
		t.Errorf("%d connections to the TV, want none", n)
	}
}

func TestStatus_ATVThatForgotThisMachine(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget_client": true})
	h.Beam("status").Want(0, "", errf("the TV doesn't know this machine any more; pair again: rimokon -t living pair"))
	if n := h.state().Refused; n != 1 {
		t.Errorf("the TV refused %d connections, want 1", n)
	}
}

func TestStatus_AndroidTVHostPointsItElsewhere(t *testing.T) {
	// ANDROIDTV_HOST is for one run: status doesn't save it as the TV's address (another TV
	// that answers: below)
	h := newTV(t)
	before := h.read(config)
	h.with("ANDROIDTV_HOST="+h.host).Beam("status").Want(0, status, "")
	h.with("ANDROIDTV_HOST="+nowhere).Beam("tv", "status").WantMatch(1, "", notReachable(nowhere))
	h.wantFile(config, before)
}

func TestStatus_AndroidTVHostNamesAnotherTV(t *testing.T) {
	// Another TV that answers, on a TV's own ports: status reaches it there, not at the ports
	// on the line, which are the set-up TV's alone; and its address isn't saved as the set-up TV's
	h := newTV(t)
	other := h.usualPorts(atvremote.Options{Paired: []*x509.Certificate{thisMachine(t)}})
	other.Set(to{"features": features})
	before := h.read(config)
	h.with("ANDROIDTV_HOST="+other.Host()).Beam("status").Want(0, status, "")
	h.wantFile(config, before)
	if n := h.state().Connections; n != 0 {
		t.Errorf("the set-up TV had %d connections, want none", n)
	}
}

func TestStatus_WithADBWhatsPlaying(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt")})
	h.Beam("status").Want(0, status+playing13, "")
	h.wantADB(append(h.connectCalls(), h.shell("cat /proc/uptime; dumpsys media_session"))...)
}

func TestStatus_WithADBNothingPlaying(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt")})
	h.Beam("status").Want(0, status, "")
	h.wantADB(append(h.connectCalls(), h.shell("cat /proc/uptime; dumpsys media_session"))...)
}

func TestStatus_WithADBOnASlowTV(t *testing.T) {
	// What plays has 4 s, so an adb that hangs doesn't hold the bar up; the log says it's left out
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt"), "slow": "5"})
	h.with("BEAM_LOG_DEBUG=1").Beam("status").Want(0, status, "")
	if log := h.read("state/beam/beam.log"); !strings.Contains(log, "androidtv: status leaves out what plays: no answer over adb in time") {
		t.Errorf("beam.log says %q", log)
	}
}

func TestStatus_WithADBThatCantReachTheTV(t *testing.T) {
	// adb never fails status
	h := newTV(t)
	h.withADB(map[string]string{"connect": "failed to connect to '127.0.0.1:5555': Connection refused"})
	h.Beam("status").Want(0, status, "")
	h.wantADB([]string{"devices"}, []string{"connect", h.serial()})
}

func TestStatus_WithADBInStandby(t *testing.T) {
	// adb isn't asked when the TV is in standby
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/dumpsys-media_session-13.txt")})
	h.sim.Set(to{"power": "standby"})
	h.Beam("status").Want(0, standby, "")
	h.wantADB()
}

// noSpeaker is the speaker part of status --json when there's none.
func noSpeaker() obj {
	return obj{{"id", ""}, {"kind", ""}, {"host", ""}, {"reachable", false}, {"volume", nil}, {"muted", false},
		{"playback", ""}, {"can_play_pause", false}}
}

// statusJSON is beam status --json, with these changes to the TV's part (and host the TV's
// address in the list of TVs).
func (h *home) statusJSON(host string, tv ...field) string {
	want := obj{{"id", "living"}, {"backend", "androidtv"}, {"reachable", true}, {"power", "Active"},
		{"app", launcher}, {"name", "Sony BRAVIA 4K VH2"}, {"app_name", "Tvlauncher"}, {"app_builtin", ""},
		{"on", true}, {"screen_off", false}, {"volume", 25}, {"muted", false}, {"sleep_at", nil},
		{"sleep_in", nil}, {"playing", nil}, {"kind_name", "Android TV"}, {"can_cast", true}, {"can_keys", true},
		{"can_type", true}, {"can_youtube", true}, {"can_youtube_search", false}, {"can_level", true}}
	for _, f := range tv {
		want = want.set(f.k, f.v)
	}
	return jq(obj{{"tv", want}, {"speaker", noSpeaker()}, {"screen", contract.InactiveScreenJSON()}, {"setup", obj{{"configured", true}}},
		{"tvs", []obj{{{"id", "living"}, {"kind", "androidtv"}, {"can_cast", true}, {"host", cmpOr(host, h.host)}, {"speaker", ""},
			{"sonos", ""}, {"current", true}, {"default", true}, {"sleep_at", nil}, {"sleep_in", nil}}}},
		{"speakers", []any{}}, {"scenes", []any{}}, {"sonos", noSpeaker()}})
}

func TestStatus_JSON(t *testing.T) {
	h := newTV(t)
	h.Beam("status", "--json").Want(0, h.statusJSON(""), "")
}

func TestStatus_JSONKnownApp(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"app": "com.netflix.ninja"})
	h.Beam("status", "--json").Want(0, h.statusJSON("", field{"app", "com.netflix.ninja"}, field{"app_name", "Netflix"}), "")
}

func TestStatus_JSONInStandby(t *testing.T) {
	// The name and power, but not reachable (beam tv status exits 1), so not on
	h := newTV(t)
	h.sim.Set(to{"power": "standby"})
	h.Beam("status", "--json").Want(0, h.statusJSON("", field{"reachable", false}, field{"power", "Standby"},
		field{"app", "?"}, field{"app_name", ""}, field{"on", false}), "")
}

func TestStatus_JSONUnreachable(t *testing.T) {
	h := newTV(t)
	h.tv(line{host: nowhere})
	h.Beam("status", "--json").Want(0, h.statusJSON(nowhere, field{"reachable", false}, field{"power", ""},
		field{"app", ""}, field{"name", ""}, field{"app_name", ""}, field{"on", false}, field{"volume", nil}), "")
}

func TestStatus_JSONWithADBPlaying(t *testing.T) {
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-12.txt")})
	r := h.Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	// Today: the foreground app (the remote's), not the app that plays; no duration
	var got struct {
		TV struct{ Playing json.RawMessage } `json:"tv"`
	}
	must(t, json.Unmarshal([]byte(r.Out), &got))
	want := compact(obj{{"app", launcher}, {"title", "Never Gonna Give You Up"}, {"channel", "Rick Astley"},
		{"state", "playing"}, {"position", 75}, {"duration", nil}})
	var a, b any
	must(t, json.Unmarshal(got.TV.Playing, &a))
	must(t, json.Unmarshal([]byte(want), &b))
	if !reflect.DeepEqual(a, b) {
		t.Errorf("playing is %s, want %s", got.TV.Playing, want)
	}
}
