//go:build linux || darwin

package screensetup

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/contract/desktop"
)

// newPairs is a home for beam screen pair: Sunshine knows no Moonlight yet.
func newPairs(t *testing.T) *home {
	h := newHome(t)
	h.state(true)
	return h
}

// pair runs beam screen pair with these lines on stdin, and fails the test unless it exits so,
// having turned the screen on first. No secret is ever in what it prints, the log, or a
// command line. What it printed from the screen being on.
func (h *home) pair(code int, lines ...string) *contract.Result {
	h.t.Helper()
	r := h.fed(lines, "pair")
	if r.Code != code {
		h.t.Fatalf("exit %d, want %d; stdout %q, stderr %q", r.Code, code, r.Out, r.Err)
	}
	h.noSecrets(r.Out + r.Err)
	rest, ok := strings.CutPrefix(r.Out, opening+extended)
	if !ok {
		h.t.Fatalf("it didn't start with the screen on: stdout %q, stderr %q", r.Out, r.Err)
	}
	if strings.HasPrefix(rest, "Moonlight opened") {
		_, rest, _ = strings.Cut(rest, "\n")
	}
	r.Out = rest
	return r
}

// noSecrets fails the test if the password, the PIN or the login's header is in out, in what
// beam.log says, or on a command line while Sunshine was asked.
func (h *home) noSecrets(out string) {
	h.t.Helper()
	log, _ := os.ReadFile(h.Path("state", "beam", "beam.log"))
	for _, secret := range []string{password, pin, auth} {
		if strings.Contains(strings.ReplaceAll(out, desktop.Host, ""), secret) {
			h.t.Errorf("%q is in what it printed: %q", secret, out)
		}
		if strings.Contains(strings.ReplaceAll(said(string(log)), desktop.Host, ""), secret) {
			h.t.Errorf("%q is in the log: %q", secret, log)
		}
		for _, c := range h.sun.Cmdlines() {
			if onACommandLine(c, secret, temps) {
				h.t.Errorf("%q is on a command line: %q", secret, c)
			}
		}
	}
}

// temps are where the runner and the tests keep temporary files, whose random names may hold
// the PIN's digits (CI's bash ran .../_temp/ae7294bf-....sh, and contract-twice failed on it).
var temps = func() (dirs []string) {
	for _, d := range []string{os.Getenv("RUNNER_TEMP"), os.TempDir()} {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	return dirs
}()

// onACommandLine is whether secret is in a process's arguments, leaving out the paths of
// temporary files.
func onACommandLine(cmdline []byte, secret string, temps []string) bool {
	for _, t := range temps {
		cmdline = regexp.MustCompile(regexp.QuoteMeta(strings.TrimRight(t, "/"))+`/[^\x00]*`).ReplaceAll(cmdline, nil)
	}
	return bytes.Contains(cmdline, []byte(secret))
}

func TestOnACommandLine_AnywhereButInATemporaryFilesPath(t *testing.T) {
	runner, tmp := "/home/runner/work/_temp", os.TempDir() // GitHub's RUNNER_TEMP
	for _, c := range []struct {
		cmdline, secret string
		on              bool
	}{
		{"beam\x00screen\x00pair\x00" + pin + "\x00", pin, true},
		{"curl\x00-d\x00pin=" + pin + "&x=1\x00", pin, true},
		{"tool\x00-p" + pin + "\x00", pin, true},
		{"tool\x00PIN" + pin + "\x00", pin, true},
		{"curl\x00https://x/?pin%3D" + pin + "\x00", pin, true},
		{"curl\x00https://x/?pin%3d" + pin + "\x00", pin, true},
		{"x\x00" + runner + "/pin=" + pin + "\x00" + pin + "\x00", pin, true},
		{"curl\x00-u\x00" + user + ":" + password + "\x00", password, true},
		// the password and the login are looked for anywhere: no random name holds them
		{"x\x00ab" + password + "cd\x00", password, true},
		{"x\x00" + strings.TrimPrefix(auth, "Basic ") + "\x00", strings.TrimPrefix(auth, "Basic "), true},
		// a runner's random path with the PIN's digits in it (CI, 2026-12-15)
		{"/usr/bin/bash\x00-e\x00" + runner + "/ae" + pin + "bf-f6ec-4fde.sh\x00", pin, false},
		{"cat\x00" + tmp + "/beam-contract-x" + pin + "y/z\x00", pin, false},
	} {
		if got := onACommandLine([]byte(c.cmdline), c.secret, []string{runner, tmp}); got != c.on {
			t.Errorf("%q: %v, want %v", c.cmdline, got, c.on)
		}
	}
}

// pinAsked is the PIN's question, as it shows on stdin that isn't a terminal.
const pinAsked = "type the PIN shown on the TV: \n"

func TestPairs_Pairs(t *testing.T) {
	h := newPairs(t)
	h.pair(0, user, password, pin).Want(0, signIn+"  username: \n  password: \n"+pick+pinAsked+paired, "")
	h.wantPins(desktop.Request{Method: "POST", Path: "/api/pin", Auth: auth,
		Body: map[string]any{"pin": pin, "name": "living", "pairing_id": desktop.TVPairing}})
	if !h.SunshineRuns() {
		t.Error("Sunshine isn't running")
	}
}

// wantPins fails the test unless Sunshine was given these PINs, and no others.
func (h *home) wantPins(want ...desktop.Request) {
	h.t.Helper()
	if got := h.sun.Pins(); fmt.Sprint(got) != fmt.Sprint(want) {
		h.t.Errorf("Sunshine was given\n%v\nwant\n%v", got, want)
	}
}

func TestPairs_InATerminalThePasswordIsntShown(t *testing.T) {
	h := newPairs(t)
	code, out := h.typed([]answer{a("  username: ", user), a("  password: ", password), a("type the PIN shown on the TV: ", pin)},
		"pair")
	if code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	wantIn(t, out, "  username: "+user+"\n  password: \n", "type the PIN shown on the TV: "+pin+"\n") // what's typed shows again
	if strings.Contains(out, password) {
		t.Errorf("the password is shown: %q", out)
	}
	wantEnd(t, out, paired)
}

// (typed fails the test unless the terminal shows what's typed again)
func TestPairs_ASignalAtThePasswordPutsTheTerminalBack(t *testing.T) {
	for _, c := range []struct {
		name string
		ans  answer
		code int
	}{{"Ctrl-C", key("  password: ", "\x03"), 130}, {"SIGTERM", sig("  password: ", syscall.SIGTERM), 143}} {
		t.Run(c.name, func(t *testing.T) {
			h := newPairs(t)
			if code, out := h.typed([]answer{a("  username: ", user), c.ans}, "pair"); code != c.code {
				t.Errorf("exit %d: %q", code, out)
			}
			h.wantPins()
		})
	}
}

func TestPairs_AnOlderSunshine(t *testing.T) {
	h := newPairs(t)
	h.sun.Change(func(c *desktop.SunshineConf) { c.Lists, c.Boost = false, true }) // no list of what waits, and "true" for true
	r := h.pair(0, user, password, "1111", pin)
	wantIn(t, r.Out, wrong+pinAsked+paired)
	var pins []any
	for _, p := range h.sun.Pins() {
		pins = append(pins, p.Body)
	}
	if want := fmt.Sprint([]any{map[string]any{"pin": "1111", "name": "living"}, map[string]any{"pin": pin, "name": "living"}}); fmt.Sprint(pins) != want {
		t.Errorf("Sunshine was given %v, want %v", pins, want)
	}
}

func TestPairs_SunshineTakesItsTimeWithThePIN(t *testing.T) {
	h := newPairs(t)
	h.sun.Change(func(c *desktop.SunshineConf) { c.Slow = 12 * time.Second }) // it answers once Moonlight has finished: longer than any other call may take
	wantEnd(t, h.pair(0, user, password, pin).Out, paired)
}

func TestPairs_SunshinesCertificateWhereItsConfSays(t *testing.T) {
	h := newPairs(t)
	if err := os.MkdirAll(h.Path("config", "sunshine", "mine"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/sunshine/mine/cert.pem", string(desktop.Certs()[0].PEM), 0o600)
	h.sunshine("cert = mine/cert.pem\n", desktop.Certs()[1]) // the usual file is another's
	h.state(true)
	wantEnd(t, h.pair(0, user, password, pin).Out, paired)
}

// How contract-go failed on #290: a line from process 87294, the PIN being 7294.
func TestPairs_ALogLineWhosePidHoldsThePIN(t *testing.T) {
	h := newPairs(t)
	if err := os.MkdirAll(h.Path("state", "beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("state/beam/beam.log", "2026-12-15T11:22:12.510+0300 beam INFO [8"+pin+"] screen on: exit 0 in 6.54s\n", 0o600)
	wantEnd(t, h.pair(0, user, password, pin).Out, paired)
}

func TestPairs_ItWaitsForSunshine(t *testing.T) {
	h := newPairs(t)
	h.sun.Change(func(c *desktop.SunshineConf) { c.Late = 8 * time.Second }) // its web API answers a while after it has started (after beam screen on is done)
	wantEnd(t, h.pair(0, user, password, pin).Out, paired)
}

func TestPairs_APINThatIsntOneIsAskedForAgain(t *testing.T) {
	h := newPairs(t)
	r := h.pair(0, user, password, "12", "abcd", "١٢٣٤", pin)
	if n := strings.Count(r.Out, "the PIN is the 4 digits Moonlight shows on the TV\n"); n != 3 {
		t.Errorf("said so %d times: %q", n, r.Out)
	}
	if n := len(h.sun.Pins()); n != 1 {
		t.Errorf("Sunshine was given %d PINs", n)
	}
}

func TestPairs_AWrongPIN(t *testing.T) {
	h := newPairs(t)
	r := h.pair(1, user, password, "1111", "2222", "3333")
	if n, pins := strings.Count(r.Out, wrong), len(h.sun.Pins()); n != 2 || pins != 3 || r.Err != "" {
		t.Errorf("wrong %d times, %d PINs, stderr %q", n, pins, r.Err)
	}
	wantEnd(t, r.Out, "not paired; run rimokon screen pair to try again\n")
}

func TestPairs_AWrongLogin(t *testing.T) {
	h := newPairs(t)
	r := h.pair(0, user, "nope", user, password, pin)
	if n := strings.Count(r.Out, "Sunshine turned those down; try again\n"); n != 1 {
		t.Errorf("said so %d times: %q", n, r.Out)
	}
	r = h.pair(1, user, "nope", user, "nope", user, "nope")
	if want := "beam screen pair: Sunshine turned down that username and password. Forgot them? Stop Sunshine " +
		"(rimokon screen off), then: sunshine --creds <username> <password>\n"; r.Err != want {
		t.Errorf("stderr %q", r.Err)
	}
}

func TestPairs_NothingWaiting(t *testing.T) {
	h := newPairs(t)
	h.sun.Change(func(c *desktop.SunshineConf) { c.Pending = []desktop.Pairing{} })
	r := h.pair(1, user, password, pin, pin, pin)
	if n := strings.Count(r.Out, "Sunshine has no pairing waiting: in Moonlight on the TV, pick this computer, then type the "+
		"PIN it shows\n"); n != 3 {
		t.Errorf("said so %d times: %q", n, r.Out)
	}
	h.wantPins()
}

func TestPairs_WhichIsTheTV(t *testing.T) {
	h := newPairs(t)
	other := desktop.Pairing{ID: strings.Repeat("f", 32), Address: "192.0.2.99"}
	h.sun.Change(func(c *desktop.SunshineConf) { c.Pending = append([]desktop.Pairing{other}, c.Pending...) }) // the one at the TV's address
	h.pair(0, user, password, pin)
	if got := h.sun.Pins()[0].Body["pairing_id"]; got != desktop.TVPairing {
		t.Errorf("the pairing given the PIN: %v", got)
	}
	h.sun.Change(func(c *desktop.SunshineConf) { // or the one that's picked
		c.Pending = []desktop.Pairing{other, {ID: desktop.TVPairing, Name: "den", Address: "192.0.2.98"}}
	})
	r := h.pair(0, user, password, pin, "3", "x", "2")
	wantIn(t, r.Out, "  1) Moonlight at 192.0.2.99\n  2) den at 192.0.2.98\n"+strings.Repeat("which is the TV? [1-2] \n", 3))
	if got := h.sun.Pins()[1].Body["pairing_id"]; got != desktop.TVPairing {
		t.Errorf("the pairing given the PIN: %v", got)
	}
}

func TestPairs_ANewLogin(t *testing.T) {
	// (made only in a terminal, where there's a yes: TestAsks_ItPairs)
	h := newPairs(t)
	h.sun.Change(func(c *desktop.SunshineConf) { c.Login = nil })
	for _, name := range []string{"beam", "rimokon"} { // the one that was run starts it; the advice has the new one
		r := h.Run(name, "screen", "pair")
		if want := name + " screen pair: Sunshine has no login yet: open https://localhost:47990 to make one, then: rimokon " +
			"screen pair\n"; r.Code != 1 || r.Err != want {
			t.Errorf("exit %d, stderr %q, want %q", r.Code, r.Err, want)
		}
	}
	if made := h.made(); len(made) > 0 {
		t.Errorf("a login was made: %v", made)
	}
	code, out := h.typed([]answer{a("make one now? [Y/n] ", "y"), a("  username [somebody]: ", ""), a("  password: ", ""),
		a("  password: ", "a"), a("  the same again: ", "b"), a("  password: ", password), a("  the same again: ", password),
		a("type the PIN shown on the TV: ", pin)}, "pair")
	if code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	wantIn(t, out, "the password can't be empty\n", "those don't match; again\n", "made Sunshine's login\n")
	want := fmt.Sprint([]desktop.Request{{Method: "POST", Path: "/api/password", Body: map[string]any{
		"newUsername": "somebody", "newPassword": password, "confirmNewPassword": password}}})
	if got := fmt.Sprint(h.made()); got != want {
		t.Errorf("Sunshine was asked to make\n%s\nwant\n%s", got, want)
	}
}

// made are the requests that made Sunshine's login.
func (h *home) made() (made []desktop.Request) {
	for _, r := range h.sun.Requests() {
		if r.Path == "/api/password" {
			made = append(made, r)
		}
	}
	return made
}

func TestPairs_SomethingElseOnThePortIsSentNothing(t *testing.T) {
	h := newPairs(t)
	pem := h.Path("config", "sunshine", "credentials", "cacert.pem")
	h.sunshine("", desktop.Certs()[1])
	h.state(true)
	port := strconv.Itoa(h.sun.Port)
	r := h.pair(1, user, password, pin)
	if want := "beam screen pair: what answers on port " + port + " isn't this Sunshine (its certificate isn't " + pem +
		"), so Rimokon sends it nothing\n"; r.Err != want {
		t.Errorf("stderr %q\nwant   %q", r.Err, want)
	}
	if err := os.Remove(pem); err != nil {
		t.Fatal(err)
	}
	r = h.pair(1, user, password, pin)
	if want := "beam screen pair: can't read Sunshine's certificate (" + pem + "), to check it's Sunshine answering on " +
		"port " + port + "; is Sunshine set up with another config folder?\n"; r.Err != want {
		t.Errorf("stderr %q\nwant   %q", r.Err, want)
	}
	if reqs := h.sun.Requests(); len(reqs) > 0 {
		t.Errorf("Sunshine was sent %v", reqs)
	}
}

func TestPairs_WhatSunshineSaysIsShownAndNotLogged(t *testing.T) {
	h := newPairs(t)
	port := strconv.Itoa(h.sun.Port)
	h.sun.Change(func(c *desktop.SunshineConf) {
		c.Says["/api/clients/list"] = desktop.Answer{Code: 500, Body: map[string]any{"error": "Bad refusal of hunter2"}}
	})
	if r := h.pair(1); r.Err != "beam screen pair: Sunshine answered 500: Bad refusal of hunter2\n" {
		t.Errorf("stderr %q", r.Err)
	}
	h.sun.Change(func(c *desktop.SunshineConf) { c.Garbage = "hunter2\r\n\r\n" })
	r := h.pair(1)
	if !regexp.MustCompile(`\Abeam screen pair: couldn't talk to Sunshine on port ` + port + `: .*hunter2.*\n+\z`).MatchString(r.Err) {
		t.Errorf("stderr %q", r.Err)
	}
	log, _ := os.ReadFile(h.Path("state", "beam", "beam.log"))
	if strings.Contains(string(log), "hunter2") {
		t.Errorf("the log has what Sunshine said: %q", log)
	}
	for _, reason := range []string{"Sunshine answered 500", "couldn't talk to Sunshine on port " + port} {
		line := regexp.MustCompile(`(?m)^screen pair: exit 1 in [^\n]+: ` + regexp.QuoteMeta(reason) + `$`)
		if !line.MatchString(said(string(log))) {
			t.Errorf("the log lacks a screen pair entry that ends with %q: %q", reason, log)
		}
	}
	h.sun.Change(func(c *desktop.SunshineConf) {
		c.Garbage = ""
		c.Says["/api/clients/list"] = desktop.Answer{Code: 403, Body: map[string]any{}}
	})
	if r := h.pair(1); r.Err != "beam screen pair: Sunshine refused this computer's own address (see origin_web_ui_allowed "+
		"in sunshine.conf)\n" {
		t.Errorf("stderr %q", r.Err)
	}
}

// A redirect isn't followed, with the login or without.
func TestPairs_ItStaysOnThisComputer(t *testing.T) {
	h := newPairs(t)
	h.sun.Change(func(c *desktop.SunshineConf) {
		c.Says["/api/clients/list"] = desktop.Answer{Code: 302, Headers: [][2]string{{"Location", "http://" + h.sim.Host() + ":1817/_sim/state"}}}
	})
	if r := h.pair(1); r.Err != "beam screen pair: Sunshine answered 302\n" {
		t.Errorf("stderr %q", r.Err)
	}
	var paths []string
	for _, r := range h.sun.Requests() {
		paths = append(paths, r.Path)
	}
	if fmt.Sprint(paths) != "[/api/clients/list]" {
		t.Errorf("Sunshine was asked %q", paths)
	}
}

func TestPairs_TheEndOfItsAnswers(t *testing.T) {
	h := newPairs(t)
	r := h.pair(130, user, password)
	wantEnd(t, r.Out, "type the PIN shown on the TV: ")
	if r.Err != "\n" {
		t.Errorf("stderr %q", r.Err)
	}
	h.wantPins()
}

func TestPairs_AScreenThatDoesntStart(t *testing.T) {
	h := newPairs(t)
	h.Set(func(st *desktop.State) { st.RunFails = true })
	r := h.fed([]string{user, password, pin}, "pair")
	if reqs := h.sun.Requests(); r.Code != 1 || len(reqs) > 0 {
		t.Errorf("exit %d, Sunshine was sent %v", r.Code, reqs)
	}
	wantEnd(t, r.Out, "rimokon screen pair: rimokon screen on didn't start; see what it said above\n")
}

func TestPairs_ATVThatCant(t *testing.T) {
	h := newPairs(t)
	box := *h
	box.Home = h.With("BEAM_TV=box")
	for _, name := range []string{"beam", "rimokon"} {
		box.Run(name, "screen", "pair").Want(1, "", name+" screen: box is a samsung TV; the wireless screen needs an LG or Android TV (pick "+
			"one: rimokon -t <tv> screen pair)\n")
	}
	if acts := h.Acts(); len(acts) > 0 {
		t.Errorf("done on the desktop: %q", acts)
	}
	h.ConfigTOML("# none yet\n")
	h.fed(nil, "pair").Want(1, "", "beam screen: no TV set up yet; run: rimokon setup\n")
}
