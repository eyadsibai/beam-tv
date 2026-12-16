//go:build linux || darwin

package samsung

// Pairing, and the token the TV gives Beam, which nothing Beam prints or logs may
// have. The tokens here are invented.

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func decode(t *testing.T, text string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), v); err != nil {
		t.Fatalf("%v, in %q", err, text)
	}
}

const deviceListHelp = "If the prompt didn't appear, remove Beam from the TV's Settings > General > External Device Manager > " +
	"Device Connect Manager > Device List, then pair again. Deleting Beam's token doesn't clear that list.\n"

func TestPairing_PairSavesAPrivateToken(t *testing.T) {
	h := newTV(t) // over the token it had
	h.sim.Set(to{"forget": true, "next_token": "12345678"})
	h.Beam("pair").Want(0, prompt+"paired.\n", "")
	h.wantTokens(map[string]string{"living.samsung-token": "12345678"})
	h.wantPrivate(token("living"))
	h.wantPrivate("config/beam/keys")
	h.wantPrompts(1)
	if c := h.state().Clients; !slices.Equal(c, []string{"Beam"}) {
		t.Errorf("the TV was asked by %q", c)
	}
	h.Beam("key", "up").Want(0, "", "") // and gets in with it, unasked
	h.wantPrompts(1)
}

func TestPairing_TheFirstConnectPairsToo(t *testing.T) {
	h := newUnpaired(t)
	h.sim.Set(to{"next_token": "23456789"})
	h.Beam("key", "up").Want(0, "", "")
	h.wantTokens(map[string]string{"living.samsung-token": "23456789"})
	h.wantPrivate(token("living"))
	h.Beam("key", "down").Want(0, "", "")
	h.wantPrompts(1)
}

func TestPairing_ASlowPromptThatClosesAfterTheToken(t *testing.T) {
	h := newUnpaired(t)
	h.sim.Set(to{"pairing_delay_ms": 11000, "single_pairing_prompt": true, "close_after_pair": true, "next_token": "39274615"})
	h.Beam("pair").Want(0, prompt+"paired.\n", "")
	h.wantTokens(map[string]string{"living.samsung-token": "39274615"})
	h.wantPrompts(1)
	if got := h.state().Clients; !slices.Equal(got, []string{"Beam"}) {
		t.Errorf("pairing opened more than one connection: %v", got)
	}
	h.Beam("key", "up").Want(0, "", "")
	h.wantKeys("KEY_UP")
	h.wantPrompts(1)
}

func TestPairing_TheFirstKeyUsesTheNewTokenAfterTheSocketCloses(t *testing.T) {
	h := newUnpaired(t)
	h.sim.Set(to{"single_pairing_prompt": true, "close_after_pair": true, "next_token": "60492183"})
	h.Beam("key", "up", "down").Want(0, "", "")
	h.wantTokens(map[string]string{"living.samsung-token": "60492183"})
	h.wantPrompts(1)
	h.wantKeys("KEY_UP", "KEY_DOWN")
	if got := h.state().Clients; !slices.Equal(got, []string{"Beam", "Beam"}) {
		t.Errorf("want one pairing and one authenticated connection, got %v", got)
	}
}

func TestPairing_AForgottenTokenAsksAgainAndIsSaved(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true, "next_token": "34567890"})
	h.Beam("key", "up").Want(0, "", "")
	h.wantTokens(map[string]string{"living.samsung-token": "34567890"})
	h.wantPrompts(1)
	h.wantKeys("KEY_UP")
}

func TestSetupChecksSamsungPairing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		changes  to
		override string
		code     int
		prompts  int
		token    string
		err      string
	}{
		{"known token", to{}, "", 0, 0, "10203040", ""},
		{"forgotten token prompts during the check", to{"forget": true, "next_token": "34567890"},
			"", 0, 1, "34567890", "accept the prompt on the TV"},
		{"replaced token", to{"forget": true, "reject_unknown_token": true, "next_token": "34567890"},
			"", 0, 1, "34567890", "accept the prompt on the TV"},
		{"replaced token with matching override", to{"forget": true, "reject_unknown_token": true, "next_token": "34567890"},
			"same TV", 0, 1, "34567890", "accept the prompt on the TV"},
		{"refused pairing", to{"forget": true, "reject_unknown_token": true, "pairing": "deny"},
			"", 1, 1, "10203040", "pairing failed"},
		{"refused pairing with matching override", to{"forget": true, "reject_unknown_token": true, "pairing": "deny"},
			"same TV", 1, 1, "10203040", "pairing failed"},
		{"different override", to{}, nowhere, 1, 0, "10203040", "SAMSUNGTV_HOST points at a different TV"},
		{"unanswered prompt", to{"forget": true, "pairing": "timeout"},
			"", 1, 1, "10203040", "timed out; run beam setup again and accept it on the TV"},
		{"closed remote", to{"power": "standby"}, "", 1, 0, "10203040", "couldn't check pairing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(tc.changes)
			override := tc.override
			if override == "same TV" {
				override = h.host
			}
			// The Bash dispatcher also runs setup through the Go beam.
			before := len(h.coreRuns())
			h.Home.With("SAMSUNGTV_HOST="+override).Beam("setup", h.host).WantMatch(tc.code, "(?s).*", "(?s).*"+regexp.QuoteMeta(tc.err)+".*")
			if ran := h.coreRuns()[before:]; !slices.Equal(ran, []string{"beam setup " + h.host}) {
				t.Errorf("beam setup ran beam-core as %q, want one Go setup", ran)
			}
			h.wantPrompts(tc.prompts)
			h.wantTokens(map[string]string{"living.samsung-token": tc.token})
			if tc.code == 0 {
				h.Beam("key", "up").Want(0, "", "")
				h.wantPrompts(tc.prompts)
			} else {
				h.wantFile(config, "BEAM_TV=living\nBEAM_TV_living=\"samsung "+h.host+" mac="+mac+"\"\n")
			}
		})
	}
}

func TestPairing_ARefusedPairingKeepsTheOldToken(t *testing.T) {
	const why = "{'event': 'ms.channel.unauthorized', 'from': 'host'}"
	h := newTV(t)
	before := h.tokens()
	h.sim.Set(to{"forget": true, "pairing": "deny"})
	h.Beam("pair").Want(1, prompt, "samsungtv: pairing failed: "+why+"\n"+deviceListHelp)
	h.Beam("key", "up").WantMatch(1, "", didntTake(h.host, regexp.QuoteMeta(why)))
	h.wantTokens(before)
}

func TestPairing_APromptNobodyAnswers(t *testing.T) {
	const why = "{'event': 'ms.channel.timeOut', 'from': 'host'}"
	h := newTV(t)
	before := h.tokens()
	h.sim.Set(to{"forget": true, "pairing": "timeout"})
	h.Beam("pair").Want(1, prompt, "samsungtv: pairing failed: "+why+"\n"+deviceListHelp)
	h.Beam("key", "up").WantMatch(1, "", didntTake(h.host, regexp.QuoteMeta(why)))
	h.wantTokens(before)
}

func TestPairing_ATVThatNeverAnswers(t *testing.T) {
	h := newTV(t)
	before := h.tokens()
	h.sim.Set(to{"silent": []string{"ws"}})
	h.Beam("pair").Want(1, prompt, "samsungtv: pairing failed: Connection timed out\n"+deviceListHelp)
	h.wantTokens(before)
}

func TestPairing_CtrlCStopsAScriptToo(t *testing.T) {
	// A Ctrl-C typed in the terminal where a script runs beam pair in a loop: beam pair ends by
	// the signal, not only with exit 130, so the script ends as well
	h := newTV(t)
	before := h.tokens()
	h.sim.Set(to{"silent": []string{"ws"}})
	tm := h.ScriptInTerminal(`for i in 1 2 3; do beam pair; echo "went on: $?"; done`)
	tm.WaitFor(strings.TrimSpace(prompt))
	tm.Type("\x03")
	if r := tm.End(); r.Code != 0 {
		t.Errorf("exit %d", r.Code)
	}
	if s := tm.Screen(); strings.Contains(s, "went on") || !strings.Contains(s, "ended -2\r\n") {
		t.Errorf("the terminal shows %q, want the script ended by SIGINT (ended -2)", s)
	}
	h.wantTokens(before) // and no file it paired into
}

// Ctrl-C while the TV shows its prompt, which pairing waits on for up to 45 seconds:
// beam ends at once, by the signal, and keeps no token (#391).
func TestPairing_CtrlCWhileThePromptIsUp(t *testing.T) {
	h := newTV(t) // over the token it had, which it keeps
	before := h.tokens()
	h.sim.Set(to{"forget": true, "pairing_delay_ms": 60000})
	p := h.Start("pair")
	p.CloseInput()
	h.Until("the prompt on the TV", func() bool { return p.Out() == prompt && h.state().Prompts == 1 })
	began := time.Now()
	p.CtrlC()
	p.Wait().Want(-int(syscall.SIGINT), prompt, "")
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it took %v to stop", took)
	}
	h.wantTokens(before)
	if got := h.state().Paired; got != 0 {
		t.Errorf("%d tokens were issued", got)
	}
}

func TestPairing_SigtermAndSighupLeaveNoFile(t *testing.T) {
	t.Parallel()
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(s.String(), func(t *testing.T) {
			h := newTV(t)
			before := h.tokens()
			h.sim.Set(to{"silent": []string{"ws"}})
			p := h.Start("pair")
			p.CloseInput()
			h.Until("the prompt", func() bool { return p.Out() == prompt })
			h.Until("the file it pairs into", func() bool { return len(h.tokens()) == 2 })
			p.Signal(s)
			p.Wait().Want(-int(s), prompt, "")
			h.wantTokens(before)
		})
	}
}

func TestPairing_AnIgnoredCtrlC(t *testing.T) {
	// Ignored since its start, as a script ignores SIGINT for what it runs in the background:
	// beam pair goes on, and gives up when it would have
	h := newTV(t)
	h.sim.Set(to{"pairing": "timeout", "pairing_delay_ms": 1500})
	p := h.Script(`trap '' INT; exec beam pair`)
	p.CloseInput()
	h.Until("the prompt", func() bool { return p.Out() == prompt })
	p.CtrlC()
	time.Sleep(700 * time.Millisecond)
	if p.Ended() {
		t.Error("it ended by a signal ignored since its start")
	}
	p.Wait().Want(1, prompt, "samsungtv: pairing failed: {'event': 'ms.channel.timeOut', 'from': 'host'}\n"+deviceListHelp)
}

func TestPairing_ATVThatIssuesNoToken(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true, "issue_token": false})
	h.Beam("pair").Want(0, prompt+"connected (this TV didn't issue a token).\n", "")
	h.wantTokens(map[string]string{}) // the old token is gone too
	h.Beam("key", "up").Want(0, "", "")
	h.wantPrompts(1)
	h.wantKeys("KEY_UP")
}

func doesntLookOn(host string) string {
	return "samsungtv: " + host + " doesn't look like a Samsung TV that's on\n"
}

func TestPairing_NotATV(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	h.Beam("pair").Want(1, "", doesntLookOn(nowhere))
}

func TestPairing_PairSavesTheMAC(t *testing.T) {
	h := newTV(t)
	h.noMAC()
	h.Beam("pair").Want(0, prompt+"paired.\n", "")
	h.wantFile(config, "BEAM_TV=living\nBEAM_TV_living='samsung "+h.host+" mac="+mac+"'\n")
}

func TestPairing_PairWithAnAddressPairsThatTV(t *testing.T) {
	t.Parallel()
	// The TV at the address, not the one beam picked: added as a new TV called samsung, made
	// the current one, and paired with a token of its own
	for _, c := range []struct {
		beam string
		args []string
	}{{"go", []string{"tv", "pair"}}, {"go", []string{"pair"}}, {"bash", []string{"pair"}}} {
		t.Run(c.beam+" "+name(c.args), func(t *testing.T) {
			h := newTV(t)
			h.tv(nowhere)
			tokens := h.tokens()
			h.sim.Set(to{"next_token": "56789012"})
			h.beams()[c.beam].Beam(append(c.args, h.host)...).Want(0, prompt+"paired.\n", "")
			h.wantFile(config, "BEAM_TV=samsung\nBEAM_TV_living=\"samsung "+nowhere+" mac="+mac+"\"\nBEAM_TV_samsung='samsung "+h.host+" mac="+mac+"'\n")
			tokens["samsung.samsung-token"] = "56789012"
			h.wantTokens(tokens)
			h.wantPrivate(token("samsung"))
		})
	}
}

// wantUnchanged runs what's to fail, and checks that it leaves the config and the tokens alone.
func (h *home) wantUnchanged(fails func()) {
	h.t.Helper()
	before, tokens := h.read(config), h.tokens()
	fails()
	h.wantFile(config, before)
	h.wantTokens(tokens)
}

func TestPairing_PairWithAnAddressWhereNoTVAnswers(t *testing.T) {
	// Nothing is added, and the TV beam picked isn't paired instead
	h := newTV(t)
	h.wantUnchanged(func() { h.Beam("tv", "pair", nowhere).Want(1, "", doesntLookOn(nowhere)) })
	h.wantPrompts(0)
}

func TestPairing_PairWithAnAddressChangesNothingWhenItFails(t *testing.T) {
	t.Parallel()
	// The TV is added only once it has paired
	for what, c := range map[string]struct {
		changes  to
		out, err string // "": it doesn't look on
	}{
		"in standby":   {to{"power": "standby"}, "", ""},
		"not a device": {to{"garbled": "no_device"}, "", ""},
		"refused":      {to{"pairing": "deny"}, prompt, "samsungtv: pairing failed: {'event': 'ms.channel.unauthorized', 'from': 'host'}\n" + deviceListHelp},
	} {
		t.Run(what, func(t *testing.T) {
			h := newTV(t)
			h.tv(nowhere)
			h.sim.Set(to{"forget": true})
			h.sim.Set(c.changes)
			if c.err == "" {
				c.err = doesntLookOn(h.host)
			}
			h.wantUnchanged(func() { h.Beam("tv", "pair", h.host).Want(1, c.out, c.err) })
		})
	}
}

// notRoot skips a test of a file that can't be written to: root can.
func notRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes to what's read-only")
	}
}

func TestPairing_PairWithAnAddressThatCantBeSaved(t *testing.T) {
	notRoot(t)
	t.Parallel()
	// Neither the config nor what Beam learned can be written: no token is left behind, and
	// one that was there stays
	for what, old := range map[string]string{"no token": "", "an old one": "87654321"} {
		t.Run(what, func(t *testing.T) {
			h := newTV(t)
			h.tv(nowhere)
			if old != "" {
				h.File(token("samsung"), old, 0o600)
			}
			must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
			modes := map[string]os.FileMode{config: 0o600, "config/beam": 0o700, "state/beam": 0o700}
			h.wantUnchanged(func() {
				for path := range modes {
					must(t, os.Chmod(h.Path(path), 0o500))
				}
				defer func() {
					for path, mode := range modes {
						must(t, os.Chmod(h.Path(path), mode))
					}
				}()
				h.Beam("pair", h.host).WantMatch(1, regexp.QuoteMeta(prompt), "samsungtv: can't save the TV in Beam's settings: .+\n")
			})
		})
	}
}

func TestPairing_PairWithAnAddressWhenTheConfigIsReadOnly(t *testing.T) {
	notRoot(t)
	// What Beam learned says the new TV, but the config's own BEAM_TV wins: it says so
	h := newTV(t)
	h.tv(nowhere)
	must(t, os.Chmod(h.Path(config), 0o400))
	h.Beam("pair", h.host).Want(0, prompt+"paired.\nyour config ("+h.Path(config)+
		") is read-only and still picks living: set BEAM_TV=samsung there, or name the TV (beam -t samsung ...)\n", "")
	h.Beam("-t", "samsung", "vol").Want(0, "15\n", "")
}

func TestPairing_PairWithAnAddressAndSamsungtvHostIsRefused(t *testing.T) {
	h := newTV(t)
	h.wantUnchanged(func() {
		h.with("SAMSUNGTV_HOST="+h.host).Beam("tv", "pair", h.host).Want(1, "", "samsungtv: SAMSUNGTV_HOST and an address to pair both "+
			"name a TV; unset SAMSUNGTV_HOST, or run beam pair without an address\n")
	})
	h.wantPrompts(0)
}

func TestPairing_SamsungtvHostHasItsOwnToken(t *testing.T) {
	h := newTV(t)
	h.tv(nowhere)
	before, tokens := h.read(config), h.tokens()
	h.sim.Set(to{"next_token": "45678901"})
	there := h.with("SAMSUNGTV_HOST=" + h.host)
	there.Beam("pair").Want(0, prompt+"paired.\n", "")
	own := "override-" + h.host + ".token"
	tokens[own] = "45678901"
	h.wantTokens(tokens)
	h.wantPrivate("config/beam/keys/" + own)
	h.wantFile(config, before)
	there.Beam("key", "up").Want(0, "", "")
	h.wantPrompts(1)
	// Once the address is set up, its token moves to the TV's own file
	must(t, os.Remove(h.Path(token("living"))))
	h.tv(h.host)
	h.Beam("key", "down").Want(0, "", "")
	h.wantTokens(map[string]string{"living.samsung-token": "45678901"})
	h.wantPrompts(1)
}

func TestPairing_LooseModesAreTightened(t *testing.T) {
	h := newTV(t)
	must(t, os.Chmod(h.Path(token("living")), 0o644))
	must(t, os.Chmod(h.Path("config/beam/keys"), 0o755))
	h.Beam("vol").Want(0, "15\n", "")
	h.wantPrivate(token("living"))
	h.wantPrivate("config/beam/keys")
}

const log = "state/beam/beam.log"

func TestLog_NothingSecretIsLogged(t *testing.T) {
	// Neither the log nor stderr has the token, the MAC, a link or a video id, even with
	// BEAM_LOG_DEBUG=1: the redactor wouldn't catch an 8-digit token
	const secret = "31415926"
	h := newTV(t)
	var stderr strings.Builder
	beams := map[string]*home{"go": h.inGo().with("BEAM_LOG_DEBUG=1"), "bash": h.inBash().with("BEAM_LOG_DEBUG=1")}
	for _, which := range []string{"go", "bash"} {
		h.sim.Set(to{"power": "on", "forget": true, "next_token": secret})
		for _, args := range [][]string{{"pair"}, {"status"}, {"status", "--json"}, {"key", "up"}, {"app", "netflix"},
			{"youtube", "https://youtu.be/" + video}, {"open", "https://example.com/private-page"}, {"play"}, {"vol", "20"}, {"on"},
			{"tv", "pair", h.host}, {"off"}} {
			h.sim.Set(to{"next_token": secret}) // for whichever pairs
			r := beams[which].Home.Beam(args...)
			if r.Code != 0 {
				t.Errorf("%s: beam %s: exit %d, %q", which, name(args), r.Code, r.Err)
			}
			stderr.WriteString(r.Err)
		}
	}
	// nor on a command line: what the bash beam ran beam-core with
	if ran := h.CoreRuns(); strings.Contains(strings.Join(ran, "\n"), secret) {
		t.Errorf("beam-core ran as %q", ran)
	}
	h.wantFile(token("living"), secret)
	h.sim.Set(to{"power": "standby"}) // a refused connection, whose link has the token in it
	for _, h := range beams {
		r := h.Home.Beam("tv", "key", "up")
		r.WantMatch(1, "", contains("didn't take the key press"))
		stderr.WriteString(r.Err)
	}
	h.sim.Set(to{"power": "on", "forget": true, "pairing": "deny"})
	stderr.WriteString(beams["go"].Home.Beam("key", "up").Err)
	text := h.read(log)
	if !strings.Contains(text, "samsungtv") { // it did log
		t.Errorf("the log is %q", text)
	}
	for _, s := range []string{secret, mac, strings.ReplaceAll(mac, ":", ""), video, "example.com", "private-page"} {
		if strings.Contains(text, s) {
			t.Errorf("the log has %q", s)
		}
		if strings.Contains(stderr.String(), s) {
			t.Errorf("stderr has %q", s)
		}
	}
}

// A TV that repeats the token it was sent, anywhere it can: neither stdout, stderr nor the log
// has it, saved or not, from any command, whichever beam does it.

const echoed = "27182818"

// wantNoEcho runs a command both ways with the token saved or not, each of which is to fail
// saying this, and checks that the token is in nothing it printed or logged.
func (h *home) wantNoEcho(saved bool, says string, args ...string) {
	h.t.Helper()
	for which, beam := range h.beams() {
		if saved {
			h.File(token("living"), echoed, 0o600)
		} else {
			must(h.t, os.RemoveAll(h.Path(token("living"))))
		}
		must(h.t, os.RemoveAll(h.Path(log)))
		r := beam.with("BEAM_LOG_DEBUG=1").Home.Beam(args...)
		logged := h.read(log)
		if r.Code != 1 || !strings.Contains(r.Err, says) || !strings.Contains(logged, "exit 1 in") {
			h.t.Errorf("%s: beam %s: exit %d, %q, want it to say %q; the log has %q", which, name(args), r.Code, r.Err, says, logged)
		}
		for what, text := range map[string]string{"stdout": r.Out, "stderr": r.Err, "the log": logged} {
			if strings.Contains(text, echoed) {
				h.t.Errorf("%s: beam %s: the token is in %s: %q", which, name(args), what, text)
			}
		}
	}
}

func TestTokenEchoed_TheRemoteChannel(t *testing.T) {
	t.Parallel()
	// what the TV does, and the part of it Beam says
	places := map[string]struct {
		changes to
		says    string
	}{
		"the event":            {to{"refusal": to{"event": echoed, "from": "host"}}, "{'from': 'host'}"},
		"the end of the event": {to{"refusal": to{"event": "ms.channel.unauthorized." + echoed, "from": "host"}}, "{'from': 'host'}"},
		"from":                 {to{"refusal": to{"event": "ms.channel.unauthorized", "from": echoed}}, "{'event': 'ms.channel.unauthorized'}"},
		"the HTTP reason":      {to{"reason": "Forbidden " + echoed}, "Handshake status 403 Forbidden"},
	}
	for _, place := range slices.Sorted(maps.Keys(places)) {
		for _, saved := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, saved %v", place, saved), func(t *testing.T) {
				h := newTV(t)
				h.sim.Set(places[place].changes)
				for _, args := range [][]string{{"tv", "key", "up"}, {"key", "up"}, {"tv", "open", "https://example.com/"}, {"play"}, {"tv", "pair"},
					{"pair"}, {"pair", h.host}, {"tv", "pair", h.host}} {
					h.wantNoEcho(saved, places[place].says, args...)
				}
			})
		}
	}
}

func TestTokenEchoed_DLNA(t *testing.T) {
	// dlna says what the TV answered, so here only the second guard keeps it in
	h := newTV(t)
	h.sim.Set(to{"fault": "no " + echoed + " here"})
	for _, args := range [][]string{{"vol", "20"}, {"tv", "vol", "20"}, {"mute"}} {
		h.wantNoEcho(true, "no a key here", args...)
	}
}
