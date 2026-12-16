//go:build linux || darwin

// Package androidtv is beam's contract on an Android TV: what every command prints, its exit
// code, what the TV got (a simulated one, internal/sim/atvremote, of each test's own) and
// what adb was run with (a stand-in, contract/adb).
//
// Beam ran a Python tool, androidtv, for these once. It's gone (#100, part 5), and what it
// said is kept here byte for byte, but for the commands its hints name, which are beam's now,
// and the places the Go driver differs on purpose (differences_test.go).
// Messages carrying a library's or the OS's words are pinned by their shape.
//
// The bash beam has beam-core do the TV's part (beam-core tv), and says and does the same:
// BEAM_IMPL=python holds it to every test here. The tests that compare the two beams, or say
// what each does itself, run both whatever BEAM_IMPL is.
//
// This file is what the tests share. Nothing here reaches past loopback.
package androidtv

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/contract/adb"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

func TestMain(m *testing.M) { contract.Main(m, contract.Programs{"adb": adb.Main, "mpv": mpv}) }

const (
	mac      = atvremote.DefaultMAC
	name     = atvremote.DefaultName // the name in the TV's certificate
	launcher = "com.google.android.tvlauncher"
	nowhere  = "127.0.0.9" // a loopback address nothing answers on
	// features are what the TV says it supports: ping, key, IME, power, volume, app links (the
	// simulator says more by itself)
	features = 0x1 | 0x2 | 0x4 | 0x20 | 0x40 | 0x200
	status   = "tv:      Sony BRAVIA 4K VH2\npower:   Active\napp:     " + launcher + "\nvolume:  25\n"
	standby  = "tv:      Sony BRAVIA 4K VH2\npower:   Standby\napp:     ?\nvolume:  25\n"
	market   = "market://launch?id="
	// A link with a secret in it, which beam must never print
	tokenLink = "https://example.com/watch?token=s3cr3t-t0ken"
	config    = "config/beam/config"
	keys      = "config/beam/keys"
)

// to is changes to the simulator (atvremote.Sim.Set says what there is).
type to = map[string]any

// identity is a client's certificate and key, as beam makes one when it pairs: one for the
// run, which every test's TV knows from its start (so a test needn't pair first).
var identity = sync.OnceValues(func() (pems [2][]byte, err error) {
	pems[0], pems[1], err = remotev2.MakeIdentity("Beam")
	return pems, err
})

// home is a home whose TV, called living, is a simulator of the test's own.
type home struct {
	*contract.Home
	sim  *contract.Sim
	host string
	t    *testing.T
	bash bool // the bash beam does it all (BEAM_NO_CORE=1)
}

// newTV is a home whose only TV is a simulator, on and showing its launcher, paired with this
// machine long ago, with adb on the PATH (a stand-in that knows of no device yet).
func newTV(t *testing.T) *home {
	t.Helper()
	return newPairedTV(t, atvremote.Options{})
}

// newPairedTV is newTV with a simulator started with these options.
func newPairedTV(t *testing.T, opts atvremote.Options) *home {
	t.Helper()
	t.Parallel()
	pems, err := identity()
	must(t, err)
	opts.Paired = []*x509.Certificate{thisMachine(t)}
	h := newHome(t, opts)
	h.File(keys+"/androidtv-cert.pem", string(pems[0]), 0o600)
	h.File(keys+"/androidtv-key.pem", string(pems[1]), 0o600)
	return h
}

// newUnpaired is a home with a simulator that knows no client, and no certificate saved.
func newUnpaired(t *testing.T, opts atvremote.Options) *home {
	t.Helper()
	t.Parallel()
	return newHome(t, opts)
}

func newHome(t *testing.T, opts atvremote.Options) *home {
	t.Helper()
	h := &home{Home: contract.New(t), t: t, bash: !contract.InGo()}
	h.sim = h.newSim(opts)
	h.host = h.sim.Host()
	h.sim.Set(to{"features": features}) // as the Python tests' TV had it
	must(t, os.MkdirAll(h.Path(keys), 0o700))
	h.Install("adb")
	h.Home = h.With("ADB_STUB=" + h.Path("adb"))
	must(t, os.Mkdir(h.Path("adb"), 0o700))
	h.tv(line{})
	return h
}

// newSim is another simulated TV, on a loopback address of its own.
func (h *home) newSim(opts atvremote.Options) *contract.Sim {
	h.t.Helper()
	return contract.NewSim(h.t, func() (contract.Simulator, error) {
		var ports []int // a TV's own, which need an address they're free on
		for _, p := range []int{opts.APIPort, opts.PairPort} {
			if p != 0 {
				ports = append(ports, p)
			}
		}
		opts.Host = contract.Loopback(h.t, ports...)
		return atvremote.Start(opts)
	})
}

// usualPorts is another TV, on a TV's own ports (6466 and 6467), as beam pair <address> and
// setup find one, started with these options.
func (h *home) usualPorts(opts atvremote.Options) *contract.Sim {
	h.t.Helper()
	if contract.OneLoopback() { // not a test's want: the system's (as Python's skipUnless was)
		h.t.Skip(contract.TwoSimulators)
	}
	opts.APIPort, opts.PairPort = 6466, 6467
	return h.newSim(opts)
}

// thisMachine is the certificate this machine pairs with (identity's), for a TV that knows it.
func thisMachine(t *testing.T) *x509.Certificate {
	t.Helper()
	pems, err := identity()
	must(t, err)
	b, _ := pem.Decode(pems[0])
	cert, err := x509.ParseCertificate(b.Bytes)
	must(t, err)
	return cert
}

// line is a TV's line in the config: the simulator, at its ports, with its MAC address saved,
// unless these say otherwise.
type line struct {
	host    string // "": the simulator's
	noMAC   bool   // no MAC address saved
	mac     string // "": the simulator's own
	adb     bool   // adb=1: network debugging set up
	noPorts bool   // no api_port= and pair_port= (a TV's own)
	sim     *contract.Sim
}

func (h *home) line(l line) string {
	sim := cmpOr(l.sim, h.sim)
	words := []string{"androidtv", cmpOr(l.host, sim.Host())}
	if !l.noPorts {
		s := sim.Simulator.(*atvremote.Sim)
		words = append(words, "api_port="+strconv.Itoa(s.APIPort()), "pair_port="+strconv.Itoa(s.PairPort()))
	}
	if !l.noMAC {
		words = append(words, "mac="+cmpOr(l.mac, sim.Simulator.(*atvremote.Sim).MAC()))
	}
	if l.adb {
		words = append(words, "adb=1")
	}
	return strings.Join(words, " ")
}

func cmpOr[T comparable](a, b T) T {
	var zero T
	if a != zero {
		return a
	}
	return b
}

// tv is the config: one Android TV, living, the current one.
func (h *home) tv(l line) {
	h.t.Helper()
	h.Config("BEAM_TV=living", `BEAM_TV_living="`+h.line(l)+`"`)
}

// with is the home with these variables set too, inGo with the Go beam doing what it can,
// inBash with the bash beam doing it all, and input with this to read on stdin.
func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

func (h *home) inGo() *home {
	with := h.with("BEAM_NO_CORE=")
	with.bash = false
	return with
}

func (h *home) inBash() *home {
	with := h.with("BEAM_NO_CORE=1")
	with.bash = true
	return with
}

func (h *home) input(text string) *home {
	with := *h
	with.Home = h.Input(text)
	return &with
}

// Beam runs beam with these arguments, and fails the test unless the Go beam did it itself
// when inGo says it's the Go beam's (or, in bash, the bash beam did, with no more of
// beam-core than the TV's part). Use h.Home.Beam for what the Go beam hands back.
func (h *home) Beam(args ...string) *contract.Result {
	h.t.Helper()
	return h.checked(args, func() *contract.Result { return h.Home.Beam(args...) })
}

// checked is run, which runs beam with these arguments, checked as Beam checks it.
func (h *home) checked(args []string, run func() *contract.Result) *contract.Result {
	h.t.Helper()
	before := len(h.coreRuns())
	r := run()
	h.wantCore(args, h.coreRuns()[before:])
	return r
}

// wantCore checks what beam-core ran as for beam <args>, as Beam does.
func (h *home) wantCore(args, ran []string) {
	h.t.Helper()
	if h.bash {
		if slices.ContainsFunc(ran, func(s string) bool { return !strings.HasPrefix(s, "tv") }) {
			h.t.Errorf("beam %s, in bash: beam-core ran as %q", strings.Join(args, " "), ran)
		}
	} else if inGo(args) && (len(ran) != 1 || !strings.HasPrefix(ran[0], "beam ")) {
		h.t.Errorf("beam %s: beam-core ran as %q, want once, as beam", strings.Join(args, " "), ran)
	}
}

// coreRuns is what beam-core has been run with (Home.CoreRuns), but the sleep timers and, in
// bash, the speaker, which the bash beam's status asks beam-core for besides the TV's half.
func (h *home) coreRuns() []string {
	return slices.DeleteFunc(h.CoreRuns(), func(s string) bool {
		return strings.HasPrefix(s, "beam --sleep-timer status") || h.bash && strings.HasPrefix(s, "speaker ")
	})
}

// beamWords are the bash beam's own command words: a first word that isn't one may name a TV.
var beamWords = []string{"status", "on", "off", "vol", "volume", "mute", "unmute", "key", "input", "app", "apps",
	"tv", "pipe", "remote", "close", "notify", "open", "type", "gridtype", "shot", "peek", "play", "pause", "stop",
	"ff", "rew", "pair", "youtube", "cast", "screen", "devmode", "wait-tv"}

// inGo is whether the Go beam does beam <args> on an Android TV itself (the rest it hands
// back, or the bash beam keeps).
func inGo(args []string) bool {
	words := args
	for len(words) > 0 && (words[0] == "-t" || words[0] == "--tv" || strings.HasPrefix(words[0], "--tv=")) {
		if words[0] == "-t" || words[0] == "--tv" {
			words = words[min(2, len(words)):]
		} else {
			words = words[1:]
		}
	}
	if len(words) > 1 && !slices.Contains(beamWords, words[0]) { // a TV's name, or the start of one
		words = words[1:]
	}
	if len(words) > 0 && words[0] == "apps" { // plain beam apps is the favourites, the bash beam's
		return slices.Contains(words, "--all")
	}
	return len(words) > 0 && slices.Contains(beamWords, words[0]) &&
		!slices.Contains([]string{"devmode", "cast", "screen"}, words[0]) &&
		!(len(words) > 1 && words[0] == "youtube" && words[1] == "search")
}

// reset is the TV as just turned on, showing its launcher, all going well, and nothing sent
// to it yet. It keeps its pairings.
func (h *home) reset() {
	h.sim.Set(to{"clear": true, "power": "on", "volume": 25, "max": 100, "muted": false, "app": launcher,
		"vendor": atvremote.DefaultVendor, "model": atvremote.DefaultModel, "ime_field": false, "refuse_link": 0,
		"refuse_gap": 0, "refuse_text": false, "refuse_keys": false, "silent": []string{}, "close_pairing": false,
		"drop_pairing": false, "refuse_pairing": 0, "reject_secret": false, "ping_every": 0, "features": features})
}

// state is what the TV shows, and what it was sent.
func (h *home) state() atvremote.State { return state(h.t, h.sim) }

func state(t *testing.T, sim *contract.Sim) (s atvremote.State) {
	t.Helper()
	sim.State(&s)
	return s
}

// keycodes are Android's key names by their numbers, without KEYCODE_.
var keycodes = sync.OnceValue(func() map[int]string {
	b, err := os.ReadFile(contract.Repo("tests/fixtures/atvremote/keycodes.json"))
	if err != nil {
		panic(err)
	}
	var byName map[string]int
	if err := json.Unmarshal(b, &byName); err != nil {
		panic(err)
	}
	names := map[int]string{}
	for n, code := range byName {
		names[code] = strings.TrimPrefix(n, "KEYCODE_")
	}
	return names
})

// keys are the keys the TV got, by name (DPAD_UP, POWER, ...): name/direction for any
// that isn't a SHORT press.
func (h *home) keys() []string {
	got := []string{}
	for _, k := range h.state().Keys {
		name, ok := keycodes()[k.Code]
		if !ok {
			name = strconv.Itoa(k.Code)
		}
		if k.Direction != 3 {
			name += "/" + strconv.Itoa(k.Direction)
		}
		got = append(got, name)
	}
	return got
}

// wantKeys checks every key the TV was sent.
func (h *home) wantKeys(keys ...string) {
	h.t.Helper()
	if keys == nil {
		keys = []string{}
	}
	if got := h.keys(); !slices.Equal(got, keys) {
		h.t.Errorf("the TV was sent the keys %q, want %q", got, keys)
	}
}

// wantLaunches checks every link the TV was asked to open.
func (h *home) wantLaunches(links ...string) {
	h.t.Helper()
	if links == nil {
		links = []string{}
	}
	if got := h.state().Launches; !slices.Equal(got, links) {
		h.t.Errorf("the TV was asked to open %q, want %q", got, links)
	}
}

// pair runs beam with these arguments, a pairing, typing the code the simulator (sim, nil:
// the home's) shows when it shows it. codes: what to type for each code shown, a function of
// the code (none: the code itself, once).
func (h *home) pair(sim *contract.Sim, codes []func(string) string, args ...string) *contract.Result {
	h.t.Helper()
	sim = cmpOr(sim, h.sim)
	if len(codes) == 0 {
		codes = []func(string) string{same}
	}
	return h.checked(args, func() *contract.Result { return h.typeCodes(sim, codes, args) })
}

func (h *home) typeCodes(sim *contract.Sim, codes []func(string) string, args []string) *contract.Result {
	h.t.Helper()
	before := state(h.t, sim).PairConnections
	p := h.Start(args...)
	for i, answer := range codes {
		var code string
		h.Until("the code on the TV", func() bool {
			st := state(h.t, sim)
			code = st.Code
			return st.PairConnections >= before+1+i && code != "" || p.Ended()
		})
		if p.Ended() {
			break
		}
		p.Write(answer(code) + "\n")
		if i+1 < len(codes) { // the next code comes from a new pairing connection
			h.Until("the next pairing", func() bool { return state(h.t, sim).Code != code || p.Ended() })
		}
	}
	p.CloseInput()
	return p.Wait()
}

func same(code string) string { return code }

// read is a file of the home's.
func (h *home) read(path string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(path))
	must(h.t, err)
	return string(b)
}

func (h *home) wantFile(path, want string) {
	h.t.Helper()
	if got := h.read(path); got != want {
		h.t.Errorf("%s is %q, want %q", path, got, want)
	}
}

// ---------- the stand-in adb ----------

// withADB is the TV's line with adb=1, and these files for adb (contract/adb says what each
// does; "" for screen.png's bytes too).
func (h *home) withADB(files map[string]string) {
	h.t.Helper()
	h.tv(line{adb: true})
	h.adb(files)
}

// adb puts these files in adb's folder.
func (h *home) adb(files map[string]string) {
	h.t.Helper()
	for name, text := range files {
		must(h.t, os.WriteFile(h.Path("adb", name), []byte(text), 0o600))
	}
}

// serial is the TV's, as beam connects adb to it.
func (h *home) serial() string { return h.host + ":5555" }

// connectCalls are a first adb call: not connected yet, so connect, then check it's listed.
func (h *home) connectCalls() [][]string {
	return [][]string{{"devices"}, {"connect", h.serial()}, {"devices"}}
}

func (h *home) shell(cmd string) []string { return []string{"-s", h.serial(), "shell", cmd} }

// adbLines are the lines the adb stub has written to one of its files so far: one it's still
// writing (the file made, its line not yet all there) isn't one yet.
func (h *home) adbLines(name string) []string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path("adb", name))
	if os.IsNotExist(err) {
		return nil
	}
	must(h.t, err)
	lines := strings.Split(string(b), "\n")
	return lines[:len(lines)-1]
}

// adbCalls are what adb was run with, one list a run.
func (h *home) adbCalls() [][]string {
	calls := [][]string{}
	for _, l := range h.adbLines("log") {
		var call []string
		must(h.t, json.Unmarshal([]byte(l), &call))
		calls = append(calls, call)
	}
	return calls
}

// The adb stub makes its log and then writes the line: a test that polls adbCalls meanwhile
// finds the file empty, or the line half written, which isn't a run yet (#371).
func TestADBCalls_ALineStillBeingWritten(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct {
		log  string
		want [][]string
	}{
		{"", [][]string{}},
		{`["connect", "1`, [][]string{}},
		{"[\"connect\"]\n[\"-s\", \"x\", \"sh", [][]string{{"connect"}}},
		{"[\"connect\"]\n[\"-s\", \"x\"]\n", [][]string{{"connect"}, {"-s", "x"}}},
	} {
		must(t, os.WriteFile(h.Path("adb", "log"), []byte(c.log), 0o600))
		if got := h.adbCalls(); !slices.EqualFunc(got, c.want, slices.Equal) {
			t.Errorf("%q: adbCalls is %q, want %q", c.log, got, c.want)
		}
	}
}

// wantADB checks every adb run, and that each had ADB_MDNS=0 (under BEAM_NO_DISCOVERY).
func (h *home) wantADB(calls ...[]string) {
	h.t.Helper()
	if calls == nil {
		calls = [][]string{}
	}
	if got := h.adbCalls(); !slices.EqualFunc(got, calls, slices.Equal) {
		h.t.Errorf("adb was run with %q, want %q", got, calls)
	}
	for _, l := range h.adbLines("env") {
		if l != "ADB_MDNS=0" {
			h.t.Errorf("adb ran with %s, want ADB_MDNS=0 under BEAM_NO_DISCOVERY", l)
		}
	}
}

// fixture is a file of tests/fixtures.
func fixture(path string) string {
	b, err := os.ReadFile(contract.Repo("tests/fixtures", path))
	if err != nil {
		panic(err)
	}
	return string(b)
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// ---------- words beam says in more than one test ----------

func errf(format string, a ...any) string { return "androidtv: " + fmt.Sprintf(format, a...) + "\n" }

func needsADB(what string) string {
	return errf("%s needs network debugging (ADB) on the TV. Set it up once with: beam -t living tv adb setup", what)
}

// notReachable is a pattern: the reason is the OS's.
func notReachable(host string) string {
	return `androidtv: TV at ` + regexp.QuoteMeta(host) + ` not reachable \(.+\)\. Is it on\? Try: beam on\n`
}

func anotherDevice(host, tv string) string {
	return errf("a different device answers at %s than the one saved for %s. If it's the right TV, pair it again "+
		"with: beam -t %s pair", host, tv, tv)
}

func contains(s string) string { return "(?s).*" + regexp.QuoteMeta(s) + ".*" }

// ---------- JSON as jq prints it ----------

// obj is a JSON object whose keys keep their order.
type obj []field

type field struct {
	k string
	v any
}

func (o obj) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(f.k)
		v, err := marshal(f.v)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// set is o with k's value changed (or added at its end).
func (o obj) set(k string, v any) obj {
	o = slices.Clone(o)
	for i := range o {
		if o[i].k == k {
			o[i].v = v
			return o
		}
	}
	return append(o, field{k, v})
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// jq is v as jq prints it: indented by 2, a line at its end.
func jq(v any) string {
	b, err := marshal(v)
	if err != nil {
		panic(err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, "", "  "); err != nil {
		panic(err)
	}
	return out.String() + "\n"
}

// compact is v as json.dumps writes it on one line (", " and ": ").
func compact(v any) string {
	b, err := marshal(v)
	if err != nil {
		panic(err)
	}
	var out bytes.Buffer
	in := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		out.WriteByte(c)
		switch {
		case in && c == '\\':
			i++
			out.WriteByte(b[i])
		case c == '"':
			in = !in
		case !in && (c == ',' || c == ':'):
			out.WriteByte(' ')
		}
	}
	return out.String()
}
