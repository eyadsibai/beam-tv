//go:build linux || darwin

package lg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const (
	notifyTarget = "beam: notify --stdin needs an explicit, exact TV name (-t NAME)\n"
	notifyUsage  = "lgtv: usage: rimokon tv notify [--wake] <message> | --stdin\n"
	notifyText   = "lgtv: notification must be one non-blank line of printable UTF-8 text\n"
	notifyLong   = "lgtv: notification must be at most 160 characters\n"
	notifyOff    = "lgtv: the living TV is off, so the message wasn't shown. To turn it on: rimokon -t living on\n"
	notifyDark   = "lgtv: the living TV has its picture off, so the message wasn't shown. To turn it on: rimokon -t living tv screen on\n"
	notifyGone   = "lgtv: the living TV is off or can't be reached, so the message wasn't shown. To turn it on: rimokon -t living on\n"
	notifyPair   = "lgtv: not paired with the TV; pair it first with rimokon pair\n"
)

func TestNotifyStdinExactTarget(t *testing.T) {
	h := newTwoTVs(t)
	msg := "Dinner ✓"
	h.input(msg+"\n").Beam("-t", "bedroom", "notify", "--stdin").Want(0, "", "")
	if got := stateOf(t, h.sim2).Toasts; !slices.Equal(got, []string{msg}) {
		t.Errorf("selected TV toasts = %q, want %q", got, msg)
	}
	if got := h.state().Toasts; len(got) != 0 {
		t.Errorf("default TV got %q", got)
	}
	before, other := h.state(), stateOf(t, h.sim2)
	for _, args := range [][]string{
		{"notify", "--stdin"},
		{"bed", "notify", "--stdin"},
		{"-t", "bed", "tv", "notify", "--stdin"},
		{"-t", "lg", "notify", "--stdin"},
	} {
		h.input(msg).with("BEAM_TV=bedroom").Beam(args...).Want(2, "", notifyTarget)
	}
	h.input(msg).with("LGTV_HOST="+h.host).Beam("-t", "bedroom", "notify", "--stdin").
		Want(1, "", "lgtv: LGTV_HOST points at a different TV; no notification sent\n")
	if h.state().Registrations != before.Registrations || stateOf(t, h.sim2).Registrations != other.Registrations ||
		len(h.state().Toasts) != 0 || !slices.Equal(stateOf(t, h.sim2).Toasts, []string{msg}) {
		t.Error("an implicit, partial or conflicting target contacted a TV")
	}
	// The named-TV command form is explicit too.
	h.input(msg).Beam("bedroom", "tv", "notify", "--stdin").Want(0, "", "")
	if got := stateOf(t, h.sim2).Toasts; !slices.Equal(got, []string{msg, msg}) {
		t.Errorf("named target toasts = %q", got)
	}
	// Main now supports the explicit exact-name selector. It is also valid
	// for a private notification, without making a prefix valid.
	h.input(msg).Beam("-t", "=bedroom", "notify", "--stdin").Want(0, "", "")
	if got := stateOf(t, h.sim2).Toasts; !slices.Equal(got, []string{msg, msg, msg}) {
		t.Errorf("exact selector target toasts = %q", got)
	}
}

func TestNotifyValidatesBeforeConnecting(t *testing.T) {
	h := newTV(t)
	before := h.state()
	for _, c := range []struct{ input, want string }{
		{"", notifyText}, {"   ", notifyText}, {"line\nline", notifyText},
		{"line\n\n", notifyText}, {"a\tb", notifyText}, {"a\x1bb", notifyText},
		{"\u202eb", notifyText}, {"\xff", notifyText}, {strings.Repeat("界", 161), notifyLong},
		{strings.Repeat("a", 100000), notifyLong},
	} {
		h.input(c.input).Beam("-t", "living", "notify", "--stdin").Want(1, "", c.want)
	}
	// Reject a mixed argv and stdin message and preserve old argv words.
	h.input("message").Beam("-t", "living", "notify", "--stdin", "extra").Want(1, "", notifyUsage)
	h.input("message").Beam("-t", "living", "notify", "extra", "--stdin").Want(1, "", notifyUsage)
	h.Beam("notify").Want(1, "", notifyUsage)
	if got := h.state(); got.Registrations != before.Registrations || len(got.Toasts) != 0 {
		t.Error("invalid notification reached the TV")
	}
	msg := strings.Repeat("界", 160)
	h.input(msg+"\r\n").Beam("-t", "living", "notify", "--stdin").Want(0, "", "")
	h.Beam("notify", "dinner", "is", "ready").Want(0, "", "")
	var wants = []string{msg, "dinner is ready"}
	for _, text := range []string{"العربية\u200f مرحبا", "می\u200cتوانم", "👩\u200d👧", "hello\u00a0world"} {
		h.input(text+"\n").Beam("-t", "living", "notify", "--stdin").Want(0, "", "")
		wants = append(wants, text)
	}
	for _, text := range []string{"line one\nline two", strings.Repeat("a", 161)} {
		h.Beam("notify", text).Want(0, "", "")
		wants = append(wants, text)
	}
	if got := h.state().Toasts; !slices.Equal(got, wants) {
		t.Errorf("valid messages = %q", got)
	}
}

func TestNotifyRequiresVisiblePowerAndExistingPairing(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	for power, why := range map[string]string{"Active Standby": notifyOff, "Screen Off": notifyDark} {
		h.sim.Set(to{"power": power})
		h.with(noWOL).Beam("notify", "hello").Want(3, "", why)
		h.wantPower(power)
		if len(h.state().Toasts) != 0 {
			t.Errorf("notification sent in %s", power)
		}
		// BEAM_TEST_NO_WOL suppresses the packet but a wake still writes
		// its readiness marker. That would be an unwanted wake attempt.
		if markers, err := filepath.Glob(h.Path("state/beam/lg-wake-*")); err != nil || len(markers) != 0 {
			t.Error("notification attempted Wake-on-LAN")
		}
	}
	h.sim.Set(to{"power": "Active", "errors": to{"ssap://com.webos.service.tvpower/power/getPowerState": "401 insufficient permissions"}})
	h.Beam("notify", "hello").Want(0, "", "")
	h.sim.Set(to{"errors": to{"ssap://com.webos.service.tvpower/power/getPowerState": "404 unavailable"}})
	h.input("hello\n").Beam("-t", "living", "notify", "--stdin").Want(0, "", "")
	if len(h.state().Toasts) != 2 {
		t.Error("unknown power state refused a notification")
	}
	h.sim.Set(to{"errors": to{}})
	before := h.state()
	must(t, os.Remove(h.Path(key)))
	h.Beam("notify", "hello").Want(1, "", notifyPair)
	h.File(key, "\n", 0o600)
	h.Beam("notify", "hello").Want(1, "", notifyPair)
	if got := h.state(); got.Registrations != before.Registrations || got.Prompts != before.Prompts ||
		got.Paired != before.Paired || len(got.Toasts) != len(before.Toasts) || got.Power != "Active" {
		t.Error("an unpaired notification contacted or paired the TV")
	}
}

func TestNotifyDoesNotRePairForgottenKey(t *testing.T) {
	h := newTV(t)
	saved := h.read(key)
	h.sim.Set(to{"forget": true, "pairing": "deny"})
	h.Beam("notify", "hello").Want(1, "", notifyPair)
	// A saved key can be forgotten by webOS. Its protocol first replies with
	// a pairing prompt: the command must close without completing registration.
	if got := h.state(); got.Paired != 0 || len(got.Toasts) != 0 || h.read(key) != saved {
		t.Error("forgotten key was re-paired or notified")
	}
}

func TestNotifyNeverEchoesMessage(t *testing.T) {
	h := newTV(t)
	msg := "Synthetic private message"
	h.input(msg+"\n").with("BEAM_DEBUG=1", "LGTV_DEBUG=1").Beam("-t", "living", "notify", "--stdin").Want(0, "", "")
	h.sim.Set(to{"errors": to{"ssap://system.notifications/createToast": "rejected " + msg}})
	r := h.input(msg+"\n").with("BEAM_DEBUG=1", "LGTV_DEBUG=1").Beam("-t", "living", "notify", "--stdin")
	r.Want(1, "", "lgtv: notify failed: the TV refused the notification\n")
	argv := h.with("BEAM_DEBUG=1").Beam("notify", msg)
	argv.Want(1, "", "lgtv: notify failed: the TV refused the notification\n")
	if strings.Contains(r.Out+r.Err+argv.Out+argv.Err+h.read("state/beam/beam.log"), msg) {
		t.Error("notification text escaped the private message")
	}
}

func TestNotifyUnsupportedDriversNeverConnect(t *testing.T) {
	h := newTV(t)
	before := h.state()
	for _, kind := range []string{"androidtv", "samsung", "chromecast", "dlna", "cec"} {
		h.tvs("box", tvSettings("box", kind, h.host))
		for _, args := range [][]string{{"notify", "hello"}, {"tv", "notify", "hello"}, {"-t", "box", "notify", "--stdin"}} {
			h.input("hello").Beam(args...).Want(2, "", "beam: the box ("+kind+") can't show a message\n")
		}
	}
	if got := h.state(); got.Registrations != before.Registrations || len(got.Toasts) != 0 {
		t.Error("unsupported device got a notification")
	}
}

// A dropped private stdin handshake must not try another connection or send a late toast.
func TestNotifyDoesNotRetryAStalledHandshake(t *testing.T) {
	h := newTV(t)
	before := h.state()
	h.sim.Set(to{"stall_handshakes": 1})
	h.input("hello\n").Beam("-t", "living", "notify", "--stdin").Want(3, "", notifyGone)
	if got := h.state(); got.Stalled != 1 || got.Registrations != before.Registrations ||
		got.Prompts != before.Prompts || len(got.Toasts) != 0 {
		t.Error("a stalled notification was retried")
	}
}

func TestNotifyHelpDoesNotContactTV(t *testing.T) {
	h := newTV(t)
	before := h.state()
	for _, args := range [][]string{{"notify", "--help"}, {"tv", "notify", "--help"}, {"help", "notify"}} {
		got := h.Beam(args...)
		if got.Code != 0 || got.Err != "" || !strings.Contains(got.Out, "--stdin") || !strings.Contains(got.Out, "--stdin reads one line (up to 160 characters)") {
			t.Errorf("notify help: exit %d, stdout %q stderr %q", got.Code, got.Out, got.Err)
		}
	}
	if got := h.state(); got.Registrations != before.Registrations || len(got.Toasts) != 0 {
		t.Error("notify help contacted the TV")
	}
}

func TestNotifyMissingTargetNeverFallsBack(t *testing.T) {
	h := newTV(t)
	before := h.state()
	empty := contract.New(t)
	empty.With("LGTV_HOST="+h.host).Beam("-t", "missing", "notify", "--stdin").
		Want(2, "", notifyTarget)
	empty.Beam("notify", "hello").Want(1, "", "beam: no TV is set up yet; run: rimokon setup\n")
	if got := h.state(); got.Registrations != before.Registrations || len(got.Toasts) != 0 {
		t.Error("missing notification target reached another TV")
	}
}

// The target refusal must finish with the pipe still open, before reading a
// potentially untrusted input stream or contacting any TV.
func TestNotifyImplicitTargetDoesNotWaitForStdin(t *testing.T) {
	h := newTV(t)
	before := h.state()
	p := h.Start("notify", "--stdin")
	h.Within(5*time.Second, "the implicit target refusal", p.Ended)
	p.CloseInput()
	p.Wait().Want(2, "", notifyTarget)
	if got := h.state(); got.Registrations != before.Registrations || len(got.Toasts) != 0 {
		t.Error("a notification with no explicit target reached a TV")
	}
}

func TestNotifyArgvRetriesStalledHandshake(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"stall_handshakes": 1})
	h.Beam("notify", "hello").Want(0, "", "")
	if got := h.state(); got.Stalled != 1 || !slices.Equal(got.Toasts, []string{"hello"}) {
		t.Error("ordinary notification did not recover from a stalled handshake")
	}
}

func TestNotifyStdinFinishesOnLineWhilePipeRemainsOpen(t *testing.T) {
	h := newTV(t)
	p := h.Start("-t", "living", "notify", "--stdin")
	p.Write("hello\n")
	h.Within(5*time.Second, "notification completes at the line ending", p.Ended)
	p.CloseInput()
	p.Wait().Want(0, "", "")
	if !slices.Equal(h.state().Toasts, []string{"hello"}) {
		t.Error("notification did not deliver the first line")
	}
}

func TestNotifyArgvExplicitHostUsesItsOwnPairing(t *testing.T) {
	h := newTV(t)
	h.tvs("living", tvSettings("living", "lg", nowhere))
	override := h.with("LGTV_HOST=" + h.host)
	override.Beam("tv", "vol").Want(0, "volume:  12 \n", prompt)
	before := h.state()
	override.Beam("notify", "hello").Want(0, "", "")
	if got := h.state(); got.Prompts != before.Prompts || !slices.Equal(got.Toasts, []string{"hello"}) {
		t.Error("argument notification ignored LGTV_HOST or paired again")
	}
	// With no saved TVs, the ordinary selection path still uses LGTV_HOST,
	// including an explicit name when there is no saved inventory to resolve.
	h.tvs("")
	override.Beam("-t", "missing", "notify", "second").Want(0, "", "")
	if got := h.state(); got.Prompts != before.Prompts || !slices.Equal(got.Toasts, []string{"hello", "second"}) {
		t.Error("ordinary notification did not retain the explicit-host fallback")
	}
}

func TestNotifyStdinRefusesBufferedSecondLineWhilePipeRemainsOpen(t *testing.T) {
	h := newTV(t)
	before := h.state()
	p := h.Start("-t", "living", "notify", "--stdin")
	p.Write("hello\nsecond line\n")
	h.Within(5*time.Second, "notification refuses buffered extra input", p.Ended)
	p.CloseInput()
	p.Wait().Want(1, "", notifyText)
	if got := h.state(); got.Registrations != before.Registrations || len(got.Toasts) != 0 {
		t.Error("multi-line private notification reached the TV")
	}
}

// Exit code 3 is a TV that's off or can't be reached, so a script can tell that from the rest.
func TestAMessageToATVThatsOffExits3(t *testing.T) {
	h := newTV(t)
	ways := [][]string{{"notify", "hello"}, {"tv", "notify", "hello"}, {"-t", "living", "notify", "--stdin"},
		{"alert", "hello"}, {"-t", "living", "alert", "--stdin", "--for", "1s"}}
	for _, tc := range []struct{ power, why string }{{"Active Standby", notifyOff}, {"Screen Off", notifyDark}, {"off", notifyGone}} {
		h.sim.Set(to{"power": tc.power})
		for _, args := range ways {
			h.input("hello\n").Beam(args...).Want(3, "", tc.why)
		}
		h.wantPower(tc.power)
	}
	// LGTV_HOST at the TV's own address is still that TV; at another it's one without a name.
	h.with("LGTV_HOST="+h.host).Beam("notify", "hello").Want(3, "", notifyGone)
	h.sim.Set(to{"power": "Active"})
	h.tvs("living", tvSettings("living", "lg", "127.0.0.9"))
	h.with("LGTV_HOST="+h.host).Beam("vol").Want(0, "volume:  12 \n", prompt)
	h.sim.Set(to{"power": "Active Standby"})
	h.with("LGTV_HOST="+h.host).Beam("notify", "hello").
		Want(3, "", "lgtv: the TV is off, so the message wasn't shown. To turn it on: rimokon on\n")
	if s := h.state(); len(s.Toasts) != 0 || len(s.Alerts) != 0 {
		t.Errorf("shown: %q, %v", s.Toasts, s.Alerts)
	}
}
