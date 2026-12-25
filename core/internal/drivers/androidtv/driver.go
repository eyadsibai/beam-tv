// Package androidtv is the driver for Android TV and Google TV: the Go port of the
// Python androidtv, which is gone (beam ran it for them before). It talks to the TV over Google's
// TV remote protocol (remotev2): pairing on the TV's port 6467, then the remote on 6466,
// with one client certificate (keys/androidtv-cert.pem and androidtv-key.pem) that every
// paired TV knows, the same files the Python tool kept.
//
// What the remote protocol hasn't got (screenshots, the installed apps, what plays, seeking,
// closing an app) goes over network debugging, with the adb program (adb.go), when it's set
// up for the TV: adb=1 on its line. Those commands never open the remote connection.
//
// Until every driver is in Go, it says what androidtv said, byte for byte (cli's voice
// table holds the "androidtv: " prefix and its usage lines), but for the commands its hints
// name, which are beam's now; core/internal/contract/androidtv holds it to that. Its deliberate differences, each a contract
// case: what the TV reports as an error is said with the request's field names only
// (androidtvremote2's log line carried the link or text); a link app couldn't open isn't
// quoted; a certificate without its key is "not paired yet"; and a different device at
// the TV's address (another MAC address in its certificate) is refused. Nothing it says
// or logs carries the certificate, the key, the pairing code, a link or typed text.
package androidtv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

func init() {
	device.Register("androidtv", device.Kind{New: New, PairWords: pairWords, DirectedWake: true, WakeOnLAN: true,
		Ports: []int{apiPort}, PortFields: []string{"api_port", "pair_port"}, Cast: device.ByCastField,
		Name: "Android TV", SetupWords: "Android/Google TV: full control", SharedKeys: []string{certPEM, keyPEM}, Identity: identityFile,
		Moonlight: moonlightPkg, Remote: true, MediaKeys: true, OpensApps: true, AppID: packageRe, SaysApp: true, TypesText: true, QuickPipe: true,
		YouTube: true, TitleLink: canLinkTitle, NetworkDebugging: true, Players: []string{"com.google.android.apps.mediashell"}})
}

// clientName is the name this machine pairs under, in its certificate and on the TV.
const clientName = "Beam"

// The TV's ports, unless its line sets api_port= and pair_port= (an emulator, the tests'
// simulator).
const (
	apiPort  = 6466
	pairPort = 6467
)

// Timings, as androidtv's: how long connecting waits for the TV; the pause after it
// (the TV makes an input device for each connection, and a key sent at once can beat it);
// and before closing, after keys or text (the TV drops keys it hasn't handled yet with
// the connection) and otherwise.
var (
	connectWait = 10 * time.Second
	// status's own: a TV that's off says nothing, and the bar asks every 5 s. One in standby
	// answers at once, and one still waking is asked again (wait-tv, beam screen, the bar)
	statusConnectWait = 4 * time.Second
	startPause        = 250 * time.Millisecond
	closeAfter        = 600 * time.Millisecond
	closeQuiet        = 50 * time.Millisecond
	settleWait        = 2 * time.Second // for the TV's first word of its app or volume
	pollEvery         = 50 * time.Millisecond
)

// Driver is an Android TV as set up (BEAM_TV_<name>="androidtv <host> mac=..."), or the
// one ANDROIDTV_HOST names for this command.
type Driver struct {
	info   device.Info
	host   string            // its address as set up
	pinned bool              // device.Config.Pinned
	fields map[string]string // its line's k=v fields
	stderr io.Writer         // where what the TV reported goes (Prompter); nil: nowhere
	dbg    *adbTV            // the TV over adb, once it has answered (adbDevice)
	at     spot
}

// New is the driver for an Android TV as set up.
func New(c device.Config) device.Driver {
	f := map[string]string{}
	for k, v := range c.Fields {
		f[k] = v
	}
	return &Driver{info: device.Info{Kind: "androidtv", Name: c.Name, Host: c.Host}, host: c.Host, fields: f, pinned: c.Pinned}
}

// Info says which TV this is.
func (d *Driver) Info() device.Info { return d.info }

// PromptTo is where the TV's own reports (an error it reported) go: beam's stderr, or
// nowhere for status --json.
func (d *Driver) PromptTo(w io.Writer) { d.stderr = w }

// override is ANDROIDTV_HOST: an Android TV given by address, for this command.
func override() string { return config.OtherAddress("androidtv") }

// elsewhere says whether ANDROIDTV_HOST points at another TV than the one set up.
func (d *Driver) elsewhere() bool { return override() != "" && override() != d.host }

// address is the TV to talk to: ANDROIDTV_HOST, else the one set up.
func (d *Driver) address() (string, error) {
	if h := override(); h != "" {
		return h, nil
	}
	if d.host == "" {
		return "", device.Errorf(device.ErrCantDo, "no TV set up yet. Run: rimokon setup")
	}
	return d.host, nil
}

var portRe = regexp.MustCompile(`^[0-9]{1,5}$`)

// ports are the remote's and the pairing's ports for the TV at h: 6466 and 6467, unless
// the TV set up at h, or found there, has api_port= and pair_port= on its line (an empty one is unset).
func (d *Driver) ports(h string) (api, pair int, err error) {
	api, pair = apiPort, pairPort
	if now, _ := d.now(); h != d.host && (h != now || override() != "") {
		return api, pair, nil
	}
	for _, p := range []struct {
		key string
		to  *int
	}{{"api_port", &api}, {"pair_port", &pair}} {
		v := d.fields[p.key]
		if v == "" {
			continue
		}
		n, _ := strconv.Atoi(v)
		if !portRe.MatchString(v) || n <= 0 || n >= 65536 {
			return 0, 0, device.Errorf(device.ErrCantDo, fmt.Sprintf("%s=%s in the config isn't a port number", p.key, v))
		}
		*p.to = n
	}
	return api, pair, nil
}

// The client's identity: one for every Android TV.
func certFile() string { return config.SecretFile(certPEM) }
func keyFile() string  { return config.SecretFile(keyPEM) }

const (
	certPEM = "androidtv-cert.pem"
	keyPEM  = "androidtv-key.pem"
)

// tighten makes the keys folder and the identity's files this user's alone, when they
// were left readable by others (made by hand, or by an old version).
func tighten() {
	if st, err := os.Stat(config.KeysDir()); err == nil && st.Mode().Perm()&0o077 != 0 {
		os.Chmod(config.KeysDir(), 0o700)
	}
	for _, f := range []string{certFile(), keyFile()} {
		if st, err := os.Lstat(f); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o077 != 0 {
			os.Chmod(f, 0o600)
		}
	}
}

// identityLock is held while the identity may be made, so two pairings at once can't
// each write half of one.
const identityLock = "androidtv-identity.lock"

// ensureIdentity makes the client's identity if there's none it can use, under the lock.
func ensureIdentity(ctx context.Context) error {
	unlock, err := config.LockState(ctx, identityLock)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = remotev2.EnsureIdentity(certFile(), keyFile(), clientName, writePrivate)
	return err
}

// writePrivate writes the identity's files (the tests watch it).
var writePrivate = config.WritePrivate

// beamOn is the beam command that does words ("pair", "tv adb setup") on the TV called name,
// as a message names it: with -t, since this TV needn't be the current one, which a plain
// beam pair or beam tv would go to, whatever its kind.
func beamOn(name, words string) string {
	if name == "" {
		return "rimokon " + words
	}
	return "rimokon -t " + name + " " + words
}

func (d *Driver) beam(words string) string { return beamOn(d.info.Name, words) }

// client is this machine as a remote of the TV, its identity loaded: not paired yet
// when there's none it can use (a certificate without its key included).
func (d *Driver) client() (*remotev2.Client, error) {
	id, err := remotev2.LoadIdentity(certFile(), keyFile())
	if err != nil {
		return nil, device.Wrap(device.ErrNotPaired, "not paired yet. Run: "+d.beam("pair"), err)
	}
	return &remotev2.Client{Identity: id, Name: clientName}, nil
}

// unreachable is a TV that didn't answer: why says what the network said ("" for nothing).
func unreachable(h, why string, err error) error {
	if why == "" {
		why = "no answer"
	}
	return device.Wrap(device.ErrUnreachable,
		fmt.Sprintf("TV at %s not reachable (%s). Is it on? Try: rimokon on", h, why), err)
}

// why is what a failed connection says, in androidtvremote2's words where the Python tool
// showed them: nothing for a TV that didn't answer in time.
func why(h string, port int, err error) string {
	var ne net.Error
	switch {
	case errors.As(err, &ne) && ne.Timeout(): // (context.DeadlineExceeded too)
		return ""
	case errors.Is(err, remotev2.ErrClosed):
		return "Connection closed"
	}
	return fmt.Sprintf("Couldn't connect to %s", net.JoinHostPort(h, strconv.Itoa(port)))
}

// Connect opens a session: the remote connection, once the TV has said it started.
func (d *Driver) Connect(ctx context.Context, _ device.PairMode) (device.Session, error) {
	return d.open(ctx)
}

// ConnectForStatus is Connect for beam status (device.StatusConnector), within statusConnectWait. It's
// asked every few seconds, so it never looks for the TV elsewhere.
func (d *Driver) ConnectForStatus(ctx context.Context) (device.Session, error) {
	h, err := d.now()
	if err != nil {
		return nil, err
	}
	return d.openAt(ctx, h, statusConnectWait)
}

// open connects to the TV, within connectWait, wherever it is now (find).
func (d *Driver) open(ctx context.Context) (s *session, err error) {
	err = d.find(ctx, func(h string, wait time.Duration) (err error) {
		s, err = d.openTo(ctx, h, h, connectWait, wait)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (d *Driver) openAt(ctx context.Context, h string, wait time.Duration) (*session, error) {
	return d.openTo(ctx, h, h, wait, 0)
}

// openTo connects to the TV at h, as androidtv's TV(): the certificate, the ports; then the connection
// within wait, and which TV it is; then a moment's pause. addr is where to connect: h, or the address
// a session found for that name. The TV has dialWait to take the connection (0: wait).
func (d *Driver) openTo(ctx context.Context, h, addr string, wait, dialWait time.Duration) (*session, error) {
	tighten()
	c, err := d.client()
	if err != nil {
		return nil, err
	}
	api, _, err := d.ports(h)
	if err != nil {
		return nil, err
	}
	s := &session{d: d, host: h, audioSettings: device.KeptAudioSettings()}
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	rimokonlog.LogSafe("beam-core", "DEBUG", "androidtv: connecting", h)
	c.DialWait, c.Check = dialWait, func(p remotev2.Peer) error { return d.theTV(h, p) }
	r, err := c.Connect(cctx, net.JoinHostPort(addr, strconv.Itoa(api)), s.event)
	if err != nil { // (the error is the network's or TLS's own words: nothing of the user's)
		rimokonlog.LogSafe("beam-core", "DEBUG", "androidtv: the connection failed", err.Error())
	}
	if other := (anotherTV{}); errors.As(err, &other) {
		return nil, other
	}
	if errors.Is(err, remotev2.ErrNotPaired) {
		return nil, device.Wrap(device.ErrNotPaired, "the TV doesn't know this machine any more; pair again: "+d.beam("pair"), err)
	}
	if err != nil {
		if ctx.Err() != nil { // the command's own end (Ctrl-C), not the TV's silence
			return nil, ctx.Err()
		}
		return nil, unreachable(h, why(h, api, err), err)
	}
	s.r = r
	d.learn(ctx, h, r.Peer().Key)
	d.at.mu.Lock()
	d.at.met = true
	d.at.mu.Unlock()
	sleep(ctx, startPause)
	return s, nil
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// opened is this TV for what's saved of it, which now answers at h.
func (d *Driver) opened(h string) config.OpenedTV {
	return config.OpenedTV{Kind: "androidtv", Name: d.info.Name, Host: d.host, MAC: d.fields["mac"], At: h}
}

// remember saves the TV's address, as status did, unless ANDROIDTV_HOST is in use: that
// one command is about another TV, which mustn't replace or add to the one set up. Where the TV was
// found is saved already (find).
func (d *Driver) remember(h string) {
	if override() != "" || d.followed(h) {
		return
	}
	if err := config.LearnTV(d.opened(h), h, ""); err != nil && !rimokonlog.NotSaved("androidtv", err) {
		rimokonlog.LogSafe("beam-core", "DEBUG", "androidtv: couldn't save the TV's address", osText(err))
	}
}

// osText is an OS error as Python says it ("[Errno 13] Permission denied"), without the
// path Go's own message would name.
func osText(err error) string {
	if s, ok := textfmt.OSError(err); ok {
		return s
	}
	return err.Error()
}

// events is what the TV reported on a connection that the command hasn't dealt with.
type events struct {
	mu      sync.Mutex
	refused int                  // links it said it couldn't open
	errs    []string             // its other errors, as they're said after "the TV reported an error"
	live    bool                 // the pipe: each is said as it comes, not at the end of a long session
	on      func(remotev2.Event) // the pipe: told of the power and the app as they change
}
