//go:build linux || darwin

package androidtv

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

const prompt = "pairing with " + name + ". The TV shows a 6-character code.\ncode: "

// pairings are beam tv pair and beam pair: every pairing test is run with each.
var pairings = [][]string{{"tv", "pair"}, {"pair"}}

// eachPairing runs test as a subtest for each way to pair, each with a home of its own.
func eachPairing(t *testing.T, test func(t *testing.T, h *home, args []string)) {
	eachPairingWith(t, atvremote.Options{}, test)
}

// eachPairingWith is eachPairing with each home's simulator started with these options.
func eachPairingWith(t *testing.T, opts atvremote.Options, test func(t *testing.T, h *home, args []string)) {
	t.Parallel()
	for _, args := range pairings {
		t.Run(strings.Join(args, "_"), func(t *testing.T) { test(t, newPairedTV(t, opts), args) })
	}
}

func (h *home) wantPairings(want ...atvremote.Pairing) {
	h.t.Helper()
	if want == nil {
		want = []atvremote.Pairing{}
	}
	if got := h.state().Pairings; !reflect.DeepEqual(got, want) {
		h.t.Errorf("the TV paired with %+v, want %+v", got, want)
	}
}

var beam = atvremote.Pairing{Client: "Beam", Service: "atvremote"}

func TestPairing(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"clear": true})
		h.pair(nil, nil, args...).Want(0, prompt+"paired.\n", "")
		h.wantPairings(beam)
		h.Beam("status").Want(0, status, "")
	})
}

func TestPairing_LowerCase(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.pair(nil, []func(string) string{strings.ToLower}, args...).Want(0, prompt+"paired.\n", "")
		h.wantPairings(beam)
	})
}

func TestPairing_AWrongCodeThenTheRightOne(t *testing.T) {
	// The first byte is the secret's own check: a wrong one is refused before anything is sent
	flip := func(c string) string {
		b, err := strconv.ParseUint(c[:2], 16, 8)
		if err != nil {
			panic(err)
		}
		return fmt.Sprintf("%02X%s", (b+1)%256, c[2:])
	}
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.pair(nil, []func(string) string{flip, same}, args...).
			Want(0, prompt+"that code didn't match; try again\ncode: paired.\n", "")
		h.wantPairings(beam)
	})
}

func TestPairing_ThreeWrongCodes(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.input("12345\nGGGGGG\nzz\n").Beam(args...).Want(1,
			prompt+strings.Repeat("that code didn't match; try again\ncode: ", 2)+"that code didn't match; try again\n",
			errf("pairing didn't finish"))
		h.wantPairings()
	})
}

func TestPairing_NoCode(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.Beam(args...).Want(1, prompt, errf("no code given"))
		h.wantPairings()
	})
}

func TestPairing_TheTVClosesThePairing(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"close_pairing": true})
		h.pair(nil, nil, args...).Want(1, prompt, errf("the TV closed the pairing; try again: rimokon -t living pair")+
			"Likely: it was cancelled on the TV, or took too long.\n")
		h.wantPairings()
	})
}

func TestPairing_TheTVDropsThePairingAtOnce(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"drop_pairing": true})
		h.Beam(args...).Want(1, "", errf("can't reach an Android TV at %s (Connection has been lost). Is it on?", h.host))
	})
}

func TestPairing_TheTVRefusesToPair(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"refuse_pairing": 400})
		h.Beam(args...).Want(1, "", errf("can't reach an Android TV at %s (Received status: 400). Is it on?", h.host))
	})
}

func TestPairing_TheTVRefusesTheSecret(t *testing.T) {
	// Its status says which it is (#758)
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"reject_secret": true})
		h.pair(nil, nil, args...).Want(1, prompt, errf("the TV didn't take that code; try again: rimokon -t living pair"))
		h.wantPairings()
	})
}

func TestPairing_NothingThere(t *testing.T) {
	// On Linux its loopback address refuses. A Mac has only 127.0.0.1, and nothing answers at others.
	want := errf("can't reach an Android TV at %s (no answer). Is it on?", nowhere)
	if runtime.GOOS == "linux" {
		want = errf("can't reach an Android TV at %s (connection refused). Is it on?", nowhere) +
			"The TV's address answers, but refuses the port to pair at.\nLikely: the TV is in standby or still starting.\n" +
			"Try: turn it on, wait a minute, and run it again.\n"
	}
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.Beam(append(args, nowhere)...).Want(1, "", want)
	})
}

func TestPairing_ATVThatNeverAnswers(t *testing.T) {
	// androidtvremote2 waited 10 s for each step, and so does beam
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"silent": []string{"pair"}})
		h.Beam(args...).Want(1, "", errf("can't reach an Android TV at %s (No response from the Android TV within "+
			"10.0 seconds). Is it on?", h.host))
	})
}

func TestPairing_CtrlCAtThePrompt(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		p := h.Start(args...) // its stdin stays open
		h.Until("the code on the TV", func() bool { return h.state().Code != "" })
		h.Until("the prompt", func() bool { return p.Out() == prompt })
		p.CtrlC()
		p.Wait().Want(-int(syscall.SIGINT), prompt, "")
		h.wantPairings()
	})
}

func TestPairing_ASIGTERMOrSIGHUPAtThePrompt(t *testing.T) {
	// as for a Ctrl-C: it ends by the signal, with its line in the log (exit 143 or 129)
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			eachPairing(t, func(t *testing.T, h *home, args []string) {
				p := h.Start(args...)
				h.Until("the prompt", func() bool { return p.Out() == prompt })
				p.Signal(sig)
				p.Wait().Want(-int(sig), prompt, "")
				h.wantPairings()
				logged := regexp.MustCompile(fmt.Sprintf(` ERROR \[\d+\] (tv )?pair: exit %d in \S+(: stopped by a signal)?\n\z`, 128+int(sig)))
				if log := h.read("state/beam/beam.log"); !logged.MatchString(log) {
					t.Errorf("%s: beam.log ends %q", sig, log[max(0, len(log)-200):])
				}
			})
		})
	}
}

func TestPairing_CtrlCStopsAScriptToo(t *testing.T) {
	// A Ctrl-C typed in the terminal where a script pairs in a loop: the pairing ends by the
	// signal, not only with exit 130, so the script ends as well.
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		tm := h.ScriptInTerminal(`for i in 1 2 3; do beam ` + strings.Join(args, " ") + `; echo "went on: $?"; done`)
		tm.WaitFor("code: ")
		tm.Type("\x03")
		if r := tm.End(); r.Code != 0 {
			t.Errorf("exit %d", r.Code)
		}
		if s := tm.Screen(); strings.Contains(s, "went on") || !strings.Contains(s, "ended -2\r\n") {
			t.Errorf("the terminal shows %q, want the script ended by SIGINT (ended -2)", s)
		}
		h.wantPairings()
	})
}

func TestPairing_AnIgnoredCtrlCAtThePrompt(t *testing.T) {
	// Ignored since its start, as a script ignores SIGINT for what it runs in the background:
	// the pairing goes on
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		p := h.Script(`trap '' INT; exec beam ` + strings.Join(args, " "))
		h.Until("the prompt", func() bool { return p.Out() == prompt })
		p.CtrlC()
		time.Sleep(700 * time.Millisecond)
		if p.Ended() {
			t.Error("it ended by a signal ignored since its start")
		}
		p.Write(h.state().Code + "\n")
		p.CloseInput()
		p.Wait().Want(0, prompt+"paired.\n", "")
		h.wantPairings(beam)
	})
}

func TestPairing_ItSavesTheMAC(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.tv(line{noMAC: true})
		h.pair(nil, nil, args...).Want(0, prompt+"paired.\n", "")
		h.wantFile(config, "default = 'living'\n"+h.table("living", line{}))
	})
}

func TestPairing_ItMakesTheCertificate(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		must(t, os.RemoveAll(h.Path(keys)))
		h.pair(nil, nil, args...).Want(0, prompt+"paired.\n", "")
		if c := h.read(keys + "/androidtv-cert.pem"); !strings.HasPrefix(c, "-----BEGIN CERTIFICATE-----\n") {
			t.Errorf("the certificate is %q", c)
		}
		if k := h.read(keys + "/androidtv-key.pem"); !strings.HasPrefix(k, "-----BEGIN RSA PRIVATE KEY-----\n") {
			t.Errorf("the key starts %.40q", k)
		}
		for path, want := range map[string]os.FileMode{keys: 0o700, keys + "/androidtv-key.pem": 0o600} {
			if f, err := os.Stat(h.Path(path)); err != nil || f.Mode().Perm() != want {
				t.Errorf("%s: %v, %v; want mode %v", path, f.Mode().Perm(), err, want)
			}
		}
		h.Beam("status").Want(0, status, "") // the TV knows the new one
	})
}

func TestPairing_AfterTheTVForgotThisMachine(t *testing.T) {
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"forget_client": true})
		h.pair(nil, nil, args...).Want(0, prompt+"paired.\n", "")
		h.Beam("status").Want(0, status, "")
	})
}

func TestPairing_AShieldNamesItselfInItsCommonName(t *testing.T) {
	// The home's own TV is the Shield: a second simulator would need a second loopback address
	eachPairingWith(t, atvremote.Options{CertStyle: "shield", Name: "SHIELD Android TV"}, func(t *testing.T, h *home, args []string) {
		h.sim.Set(to{"forget_client": true}) // a TV new to this machine
		h.tv(line{noMAC: true})
		h.pair(nil, nil, args...).Want(0, "pairing with SHIELD Android TV. The TV shows a 6-character code.\ncode: "+
			"paired.\n", "")
		h.wantFile(config, "default = 'living'\n"+h.table("living", line{}))
	})
}

func TestPairing_PairAnAddress(t *testing.T) {
	// beam pair <address>: the TV at that address (its ports from its line) is adopted, its
	// name and fields kept, and its MAC saved
	h := newTV(t)
	h.tv(line{noMAC: true})
	h.pair(nil, nil, "pair", h.host).Want(0, prompt+"paired.\n", "")
	h.wantFile(config, "default = 'living'\n"+h.table("living", line{}))
}
