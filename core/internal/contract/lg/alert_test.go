//go:build linux || darwin

package lg

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAlertOwnExpiryAndCancel(t *testing.T) {
	h := newTV(t)
	h.Beam("alert", "First alert").Want(0, "", "")
	first := h.state().Alerts
	if len(first) != 1 || first[0].Message != "First alert" || first[0].Button != "OK" {
		t.Fatalf("first alert: %+v", first)
	}
	p := h.Start("-t", "=living", "alert", "--title", "Kitchen", "--for", "2s", "--stdin")
	p.Write("العشاء جاهز\n")
	h.Within(5*time.Second, "second alert is open", func() bool {
		return len(h.state().Alerts) == 2
	})
	second := h.state().Alerts[1]
	if second.Title != "Kitchen" || second.Message != "العشاء جاهز" || second.Button != "موافق" || second.ID == first[0].ID {
		t.Errorf("second alert: %+v", second)
	}
	p.CloseInput()
	p.Wait().Want(0, "", "")
	if !reflect.DeepEqual(h.state().Alerts, first) {
		t.Fatal("expiry changed another alert")
	}
	p = h.start("alert", "--for", "1m", "--", "--stdin")
	h.Within(5*time.Second, "literal alert is open", func() bool {
		return len(h.state().Alerts) == 2
	})
	if h.state().Alerts[1].Message != "--stdin" {
		t.Fatal("literal flag mistaken for private input")
	}
	p.Signal(syscall.SIGINT)
	if code := p.Wait().Code; code != -int(syscall.SIGINT) {
		t.Errorf("interrupted alert exit %d", code)
	}
	if !reflect.DeepEqual(h.state().Alerts, first) || len(h.state().Keys) != 0 {
		t.Fatal("cancellation changed another alert or sent a key")
	}
}

func TestAlertRefusesBeforeAnyDeviceMutation(t *testing.T) {
	h := newTV(t)
	before := h.state()
	for _, args := range [][]string{
		{"alert", "bad\ntext"}, {"alert", "--title", "bad\x1btitle", "hello"},
		{"alert", "--for", "0s", "hello"}, {"alert", "--for", "-1s", "hello"},
		{"alert", "--for", "invalid", "hello"}, {"alert", "--action", "arbitrary"},
		{"alert", "--stdin"}, {"-t", "liv", "alert", "--stdin"},
		{"-t", "living", "alert", "--stdin", "extra"},
		{"alert", "hello", "--stdin"},
		{"alert", strings.Repeat("界", 161)}, {"alert", "--title", " ", "hello"},
	} {
		if r := h.input("private\n").Beam(args...); r.Code == 0 {
			t.Errorf("invalid alert accepted: %v", args)
		}
	}
	if got := h.state(); got.Registrations != before.Registrations || len(got.Alerts) != 0 {
		t.Fatal("invalid alerts contacted TV")
	}
	h.sim.Set(to{"power": "Screen Off"})
	h.Beam("alert", "hello").Want(1, "", "lgtv: the TV's screen is not on; no notification sent\n")
	if got := h.state(); got.Power != "Screen Off" || len(got.Alerts) != 0 {
		t.Fatal("alert woke the screen")
	}
	h.sim.Set(to{"power": "Active"})
	before = h.state()
	must(t, os.Remove(h.Path(key)))
	h.Beam("alert", "hello").Want(1, "", notifyPair)
	if got := h.state(); got.Registrations != before.Registrations || got.Prompts != before.Prompts || len(got.Alerts) != 0 {
		t.Fatal("alert paired or connected without a saved key")
	}
}

func TestAlertPrivateRefusalAndOtherTVs(t *testing.T) {
	h := newTV(t)
	msg, title := "Synthetic private alert", "Synthetic title"
	h.sim.Set(to{"errors": to{"ssap://system.notifications/createAlert": "rejected " + msg + " " + title}})
	r := h.input(msg+"\n").with("BEAM_DEBUG=1", "LGTV_DEBUG=1").Beam("-t", "living", "alert", "--stdin", "--title", title)
	r.Want(1, "", "lgtv: alert failed: the TV refused the alert\n")
	for _, s := range []string{msg, title} {
		if strings.Contains(r.Out+r.Err+h.read("state/beam/beam.log"), s) {
			t.Error("alert text escaped")
		}
	}
	h.sim.Set(to{"errors": to{}})
	before := h.state()
	h.tvs("box", tvSettings("box", "androidtv", h.host))
	r = h.Beam("alert", "hello")
	if r.Code != 2 || !strings.Contains(r.Err, "message") || !strings.Contains(r.Err, "can't") {
		t.Errorf("unsupported alert: %d %q", r.Code, r.Err)
	}
	if h.state().Registrations != before.Registrations {
		t.Fatal("unsupported alert contacted a TV")
	}
}

func TestAlertCloseRefusalLeavesOtherAlert(t *testing.T) {
	h := newTV(t)
	h.Beam("alert", "existing alert").Want(0, "", "")
	if len(h.state().Alerts) != 1 {
		t.Fatal("existing alert was not opened")
	}
	first := h.state().Alerts[0].ID
	h.sim.Set(to{"errors": to{"ssap://system.notifications/closeAlert": "401 refused private text"}})
	r := h.Beam("alert", "--for", "10ms", "private text")
	if r.Code != 1 || !strings.Contains(r.Err, "may still be open") || strings.Contains(r.Err, "private text") {
		t.Errorf("close refusal: %d %q", r.Code, r.Err)
	}
	if got := h.state(); len(got.Alerts) != 2 || got.Alerts[0].ID != first || len(got.Keys) != 0 {
		t.Error("closing failed alert touched another alert or sent a key")
	}
}

func TestAlertExactTargetAndHelp(t *testing.T) {
	h := newTwoTVs(t)
	msg := "private"
	for _, args := range [][]string{
		{"-t", "bed", "alert", "hello"}, {"bed", "alert", "hello"}, {"-t", "missing", "alert", "hello"},
	} {
		if r := h.Beam(args...); r.Code != 2 {
			t.Errorf("inexact target: %d %q", r.Code, r.Err)
		}
	}
	other := stateOf(t, h.sim2)
	h.with("LGTV_HOST="+h.host).Beam("-t", "bedroom", "alert", msg).Want(1, "", "lgtv: LGTV_HOST points at a different TV; no notification sent\n")
	if stateOf(t, h.sim2).Registrations != other.Registrations || len(h.state().Alerts) != 0 {
		t.Fatal("an inexact or overridden alert contacted a TV")
	}
	for _, args := range [][]string{{"alert", "--help"}, {"help", "alert"}, {"tv", "alert", "--help"}, {"bedroom", "alert", "--help"}} {
		r := h.Beam(args...)
		for _, option := range []string{"--title", "--for", "--stdin"} {
			if r.Code != 0 || !strings.Contains(r.Out, option) {
				t.Errorf("help %v: %d %q %q", args, r.Code, r.Out, r.Err)
			}
		}
	}
	h.with("LC_ALL=ar_SA.UTF-8").input("--stdin\n").Beam("-t", "bedroom", "alert", "--stdin").Want(0, "", "")
	if got := stateOf(t, h.sim2).Alerts; len(got) != 1 || got[0].Message != "--stdin" || got[0].Button != "موافق" {
		t.Errorf("exact target or locale: %+v", got)
	}
	if len(h.state().Alerts) != 0 {
		t.Fatal("alert reached default TV")
	}
}

func TestAlertDoesNotMigrateAnOverrideKey(t *testing.T) {
	h := newTV(t)
	old := filepath.Join(filepath.Dir(key), "override-"+h.host+".lg-client-key")
	saved := h.read(key)
	h.File(old, saved, 0600)
	must(t, os.Remove(h.Path(key)))
	before := h.state()
	h.Beam("alert", "hello").Want(0, "", "")
	if _, err := os.Stat(h.Path(key)); !os.IsNotExist(err) {
		t.Error("alert wrote a named key")
	}
	if h.read(old) != saved {
		t.Fatal("alert changed the override key")
	}
	if got := h.state(); got.Registrations != before.Registrations+1 || got.Prompts != before.Prompts || len(got.Alerts) != 1 {
		t.Error("alert did not reuse the same-host saved override key")
	}
}

func TestAlertPrivateSuccessAndLostConnection(t *testing.T) {
	h := newTV(t)
	msg, title := "Private message", "Private caption"
	r := h.input(msg+"\n").with("BEAM_DEBUG=1", "LGTV_DEBUG=1").Beam("-t", "living", "alert", "--title", title, "--stdin")
	r.Want(0, "", "")
	if len(h.state().Alerts) != 1 {
		t.Fatal("alert was not created")
	}
	for _, text := range []string{msg, title} {
		if strings.Contains(r.Out+r.Err+h.read("state/beam/beam.log"), text) {
			t.Error("alert text escaped a successful invocation")
		}
	}
	p := h.start("alert", "--for", "1m", "Timed")
	h.Within(5*time.Second, "timed alert is open", func() bool { return len(h.state().Alerts) == 2 })
	before := h.state()
	h.sim.Set(to{"power": "off"})
	h.Within(5*time.Second, "an abandoned timer reports lost connection", p.Ended)
	r = p.Wait()
	if r.Code != 1 || !strings.Contains(r.Err, "may still be open") || strings.Contains(r.Err, "Timed") {
		t.Errorf("lost connection: %d %q", r.Code, r.Err)
	}
	if got := h.state(); got.Power != "off" || got.Registrations != before.Registrations || len(got.Keys) != 0 {
		t.Error("expiry woke, reconnected to, or sent a key to the TV")
	}
}

func TestAlertEmptyOrConflictingSelectorCannotUseDefault(t *testing.T) {
	h := newTwoTVs(t)
	one, two := h.state(), stateOf(t, h.sim2)
	for _, args := range [][]string{
		{"-t", "=", "alert", "hello"}, {"-t", "", "alert", "hello"},
		{"--tv=", "alert", "hello"}, {"-t", "living", "bedroom", "alert", "hello"},
	} {
		if r := h.Beam(args...); r.Code != 2 {
			t.Errorf("inexact or conflicting selector %v: %d %q", args, r.Code, r.Err)
		}
	}
	if r := h.with("BEAM_TV==").Beam("alert", "hello"); r.Code != 2 {
		t.Errorf("empty exact environment selector: %d %q", r.Code, r.Err)
	}
	if a, b := h.state(), stateOf(t, h.sim2); a.Registrations != one.Registrations || b.Registrations != two.Registrations ||
		len(a.Alerts) != 0 || len(b.Alerts) != 0 {
		t.Error("an empty or conflicting selector contacted a TV")
	}
}

func TestAlertForgottenPairingDoesNotAcceptNewKey(t *testing.T) {
	h := newTV(t)
	saved := h.read(key)
	h.sim.Set(to{"forget": true, "pairing": "deny"})
	h.Beam("alert", "hello").Want(1, "", notifyPair)
	if got := h.state(); got.Paired != 0 || len(got.Alerts) != 0 || h.read(key) != saved {
		t.Fatal("alert paired anew or sent a message with a forgotten key")
	}
}

func TestAlertUsesTheActualConfiguredRecordName(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("default = 'living'\n")
	// The learned record's old-format words may include a name= field.
	// That field must not change which saved pairing belongs to this TV.
	h.File("state/beam/learned", "BEAM_TV_living='lg "+h.host+" name=other'\n", 0600)
	saved := h.read(key)
	h.Beam("-t", "living", "alert", "hello").Want(0, "", "")
	if len(h.state().Alerts) != 1 || h.read(key) != saved {
		t.Fatal("alert failed to use the configured TV's saved key")
	}
}

func TestAlertLateHelpDoesNotContactTV(t *testing.T) {
	h := newTV(t)
	before := h.state()
	for _, args := range [][]string{
		{"alert", "hello", "--help"},
		{"tv", "alert", "hello", "-h"},
		{"living", "alert", "hello", "--help"},
		{"alert", "--title", "Kitchen", "hello", "-h"},
		{"tv", "alert", "--title", "Kitchen", "-h", "hello"},
	} {
		r := h.Beam(args...)
		if r.Code != 0 || !strings.Contains(r.Out, "--title") || !strings.Contains(r.Out, "--for") || r.Err != "" {
			t.Errorf("late alert help: %d %q %q", r.Code, r.Out, r.Err)
		}
	}
	if got := h.state(); got.Registrations != before.Registrations || len(got.Alerts) != 0 {
		t.Fatal("asking for help contacted the TV")
	}
	h.Beam("alert", "--", "--help").Want(0, "", "")
	if got := h.state(); len(got.Alerts) != 1 || got.Alerts[0].Message != "--help" {
		t.Fatal("literal help text did not display")
	}
}

func TestAlertPreservesScenePrecedence(t *testing.T) {
	h := newTV(t)
	h.scene("living", "key HOME\n")
	h.Beam("living", "alert", "Private example").Want(0, "> beam key HOME\n", "")
	if got := h.state(); len(got.Alerts) != 0 || len(got.Keys) != 1 || got.Keys[0] != "HOME" {
		t.Fatalf("scene precedence changed: keys=%v alerts=%d", got.Keys, len(got.Alerts))
	}
	h.Beam("-t", "living", "alert", "Private example").Want(0, "", "")
	if got := h.state(); len(got.Alerts) != 1 || len(got.Keys) != 1 {
		t.Fatal("explicit alert target ran a scene")
	}
}

func TestTimedAlertDismissedByViewerIsSuccessful(t *testing.T) {
	h := newTV(t)
	h.Beam("alert", "Keep this alert").Want(0, "", "")
	first := h.state().Alerts
	if len(first) != 1 {
		t.Fatal("first alert did not appear")
	}
	msg := "Private timed message"
	p := h.Start("-t", "=living", "alert", "--for", "5s", "--stdin")
	p.Write(msg + "\n")
	h.Within(5*time.Second, "timed alert appears before its deadline", func() bool {
		return len(h.state().Alerts) == 2
	})
	timed := h.state().Alerts[1]
	h.sim.Set(to{"dismiss_alert": timed.ID})
	if !reflect.DeepEqual(h.state().Alerts, first) {
		t.Fatal("simulated viewer did not dismiss only the timed alert")
	}
	p.CloseInput()
	r := p.Wait()
	r.Want(0, "", "")
	if !reflect.DeepEqual(h.state().Alerts, first) || len(h.state().Keys) != 0 {
		t.Fatal("timer touched the remaining alert or sent a key")
	}
	if strings.Contains(r.Out+r.Err+h.read("state/beam/beam.log"), msg) {
		t.Fatal("timed alert text escaped")
	}
}
