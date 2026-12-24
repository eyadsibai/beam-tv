// Package atvremote is a simulated Android TV: the TV's side of Google's TV remote protocol
// (remote v2), for testing Beam's Android TV support without a TV. Test-only: nothing
// shipped uses it.
//
// It serves what androidtvremote2 (the Python androidtv) and Beam's Go driver talk to:
//   - pairing (polo) on its pair port: pairing_request, options, configuration and secret,
//     each answered as a TV does. It makes a code as a TV shows one, checks the secret
//     against it, and from then on knows the client's certificate;
//   - the remote on its api port, over TLS with a client certificate it has paired:
//     remote_configure and remote_set_active, then remote_start (power), the app in front
//     (remote_ime_key_inject) and the volume (remote_set_volume_level); it takes key
//     presses (POWER toggles, VOLUME_UP/DOWN/MUTE change the volume), app links and text
//     (remote_ime_batch_edit), and can refuse a link, text or keys with a remote_error, as a TV
//     does;
//   - a control endpoint, over plain HTTP on a port of its own: GET /_sim/state and
//     POST /_sim/set (State's fields; "clear": true empties what it recorded, and
//     "forget_client": true forgets every paired client, and "factory_reset": true gives
//     it a new key too).
//
// Each port is a random one on the address it's given (127.x.y.z in tests): a TV line's
// api_port= and pair_port= point Beam at them. It never listens past that address.
//
// The message shapes follow androidtvremote2 0.3.3 (polo.proto and remotemessage.proto,
// and what its code sends and expects). This tests Beam's side of the protocol; it isn't
// Google's TV remote service.
package atvremote

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// Options: who the simulated TV is.
type Options struct {
	Host      string // the address it listens on: a loopback one (127.x, ::1) or the discovery lab's (testNet), never more
	APIPort   int    // 0: a random port
	PairPort  int    // 0: a random port
	CtlPort   int    // 0: a random port
	Name      string // the name in its certificate (what pairing says it's pairing with)
	MAC       string // the MAC address in its certificate
	CertStyle string // "nexus" (default: name in dnQualifier) or "shield" (in CN)
	// Key is its certificate's own key (nil: a new one). A TV keeps its key; one that copies its name
	// and MAC address has another
	Key *rsa.PrivateKey
	// MaxTLS is the newest version of TLS it speaks (0: the newest there is)
	MaxTLS uint16
	// PairShut: the pairing port refuses connections while the rest answers (#758)
	PairShut bool
	// NamesCAs: its certificate requests name a CA (one of its own, which issued nothing a
	// client has), as some TVs' do. A client must send its self-signed certificate anyway,
	// as OpenSSL does
	NamesCAs bool
	// Paired: client certificates it knows from the start, as a TV paired long ago does
	Paired []*x509.Certificate
	// AfterKey, if set, runs after recording a key, before reading the next frame.
	// A test can hold the receiver there while the client writes its next key.
	AfterKey func(code, direction int)
	// Shown, if set, runs each time a client shows it a certificate, on either port, known or not.
	Shown func()
	// Gate, when there is one, stands before its two ports (not the control port).
	Gate *simkit.Gate
}

// Defaults for Options' empty fields.
const (
	DefaultName   = "BRAVIA 4K VH2"
	DefaultMAC    = "02:00:00:00:00:40"
	DefaultVendor = "Sony"
	DefaultModel  = "BRAVIA 4K VH2"
)

// Key is a key press the TV got.
type Key struct {
	Code      int     `json:"code"`
	Direction int     `json:"direction"`
	At        float64 `json:"at"` // seconds since the simulator started, for the gaps between keys
}

// Edit is a remote_ime_batch_edit the TV got: text for the field with focus.
type Edit struct {
	ImeCounter   int    `json:"ime_counter"`
	FieldCounter int    `json:"field_counter"`
	Insert       int    `json:"insert"`
	Text         string `json:"text"`
	Start        int    `json:"start"`
	End          int    `json:"end"`
}

// Pairing is a pairing that finished.
type Pairing struct {
	Client  string `json:"client"`  // the client_name it gave
	Service string `json:"service"` // the service_name it gave
}

// State is the simulated TV, and what clients did to it.
type State struct {
	Power  string `json:"power"`  // "on" or "standby"
	Volume *int   `json:"volume"` // nil: the TV says nothing of its volume
	Max    int    `json:"max"`
	// VolumeStep is how far a volume key goes (0: 1), and VolumeDelay how many seconds later the
	// TV says so. A client that connects meanwhile is told the new level at once.
	VolumeStep  int     `json:"volume_step,omitempty"`
	VolumeGlide bool    `json:"volume_glide,omitempty"` // it says each level on the way, 30 ms apart
	VolumeDelay float64 `json:"volume_delay,omitempty"`
	Muted       bool    `json:"muted"`
	App         string  `json:"app"` // the package in front ("": none said)
	Vendor      string  `json:"vendor"`
	Model       string  `json:"model"`
	Features    int     `json:"features"` // what remote_configure says it supports
	// IMEField: a text field has focus, and the TV says so (remote_ime_show_request and
	// the field's counter in remote_ime_key_inject)
	IMEField bool `json:"ime_field"`
	// IMEFieldCounter identifies the editor within its app. During IMEHandover the
	// old editor can still be advertised, but silently drops edits.
	IMEFieldCounter int  `json:"ime_field_counter"`
	IMEHandover     bool `json:"ime_handover"`
	AppliedEdits    int  `json:"applied_edits"`
	// RefuseLink: how many remote_errors a link launch gets (0: none; the TV opens it),
	// RefuseGap seconds apart
	RefuseLink   int      `json:"refuse_link"`
	RefuseGap    float64  `json:"refuse_gap"`
	RefuseText   bool     `json:"refuse_text"`          // text (remote_ime_batch_edit) gets a remote_error
	RefuseKeys   bool     `json:"refuse_keys"`          // keys (remote_key_inject) get a remote_error, and do nothing
	Silent       []string `json:"silent"`               // "api", "pair": connections are taken, nothing is said
	APIBudget    *int     `json:"api_budget,omitempty"` // nil: unlimited; admit this many answering API connections
	ClosePairing bool     `json:"close_pairing"`        // the TV closes the pairing when the secret comes
	// RefusePairing: the status (400, 401) the TV answers the first pairing message with
	// (0: it takes it)
	RefusePairing int `json:"refuse_pairing"`
	// MuteSecret: the TV says nothing to the secret, and keeps the connection
	MuteSecret   bool `json:"mute_secret"`
	DropPairing  bool `json:"drop_pairing"`  // the TV closes the pairing at its first message
	RejectSecret bool `json:"reject_secret"` // the TV says the secret is wrong (status 402)
	// SecretStatus is the status it says then instead (0: 402)
	SecretStatus int `json:"secret_status,omitempty"`
	// PingEvery: seconds between pings (0: none). A connection takes it as it's set up: a
	// change reaches the connections set up after it, not one already open
	PingEvery float64 `json:"ping_every"`

	Code            string    `json:"code"` // the code on the TV's screen ("": none)
	Keys            []Key     `json:"keys"`
	Launches        []string  `json:"launches"`
	Edits           []Edit    `json:"edits"`
	Pairings        []Pairing `json:"pairings"`
	Connections     int       `json:"connections"`      // remote connections that finished the handshake
	Refused         int       `json:"refused"`          // remote connections refused: a client it doesn't know
	PairOpen        int       `json:"pair_open"`        // connections to the pair port open now
	PairConnections int       `json:"pair_connections"` // connections to the pair port
	PairRequests    int       `json:"pair_requests"`    // pairing requests: connections that asked to pair, not only read the certificate
	Pongs           int       `json:"pongs"`
	Paired          int       `json:"paired"`      // client certificates it knows
	Shown           int       `json:"shown"`       // connections that showed it a client certificate, on either port
	Open            int       `json:"open"`        // remote connections open now
	IMECounter      int       `json:"ime_counter"` // the IME counter the TV last said
	Admitted        int       `json:"admitted"`    // remote connections past TLS now, set up or not
}

func defaultState() State {
	v := 25
	return State{Power: "on", Volume: &v, Max: 100, App: "com.google.android.tvlauncher", Vendor: DefaultVendor,
		Model: DefaultModel, Features: defaultFeatures, IMEFieldCounter: 1, Silent: []string{}, Keys: []Key{}, Launches: []string{},
		Edits: []Edit{}, Pairings: []Pairing{}}
}

// Sim is a running simulated TV.
type Sim struct {
	opts Options
	cert tls.Certificate

	api, pair net.Listener
	ctl       net.Listener
	http      *http.Server

	mu     sync.Mutex
	st     State
	paired map[[32]byte]bool
	conns  map[*remoteConn]bool
	all    map[net.Conn]bool // every connection, to close them on Close
	// remotes: every remote connection past TLS, set up or not (a silent one too), from
	// admission until serveRemote returns: forget_client closes them all
	remotes map[net.Conn]bool
	pairs   map[net.Conn]bool // the pairing port's connections, for end_pairings
	ime     int               // the IME counter (bumped with each app change)
	attempt int               // pairing connections so far
	codeOf  int               // the attempt whose code State().Code is
	// pairEnded, if set, hears of each pairing attempt as it ends (its number, from 1):
	// for a test that must know an attempt is over
	pairEnded func(attempt int)
	clientCAs *x509.CertPool // the CAs its certificate requests name (nil: none)
	t0        time.Time
	closed    bool
	wg        sync.WaitGroup
}

// testNet is TEST-NET-1 (RFC 5737), on no real network: the addresses of the discovery lab's
// devices (contract.Lab), and of nothing a computer has outside it.
var testNet = net.IPNet{IP: net.IPv4(192, 0, 2, 0).To4(), Mask: net.CIDRMask(24, 32)}

// Start makes the TV's certificate and listens on its three ports.
func Start(opts Options) (*Sim, error) {
	if opts.Host == "" {
		opts.Host = "127.0.0.1"
	}
	if ip := net.ParseIP(opts.Host); ip == nil || !ip.IsLoopback() && !testNet.Contains(ip) {
		return nil, fmt.Errorf("%q isn't a loopback address: the simulator never listens past this machine", opts.Host)
	}
	if opts.Name == "" {
		opts.Name = DefaultName
	}
	if opts.MAC == "" {
		opts.MAC = DefaultMAC
	}
	cert, err := serverCert(opts.CertStyle, opts.Name, opts.MAC, opts.Key)
	if err != nil {
		return nil, err
	}
	s := &Sim{opts: opts, cert: cert, st: defaultState(), paired: map[[32]byte]bool{},
		conns: map[*remoteConn]bool{}, all: map[net.Conn]bool{}, remotes: map[net.Conn]bool{}, pairs: map[net.Conn]bool{}, ime: 1, t0: time.Now()}
	for _, c := range opts.Paired {
		s.paired[fingerprint(c.Raw)] = true
	}
	if opts.NamesCAs {
		ca, err := serverCert("", "an unrelated CA", DefaultMAC, nil)
		if err != nil {
			return nil, err
		}
		s.clientCAs = x509.NewCertPool()
		s.clientCAs.AddCert(ca.Leaf)
	}
	listen := func(port int) (net.Listener, error) {
		return net.Listen("tcp", net.JoinHostPort(opts.Host, fmt.Sprint(port)))
	}
	if s.api, err = listen(opts.APIPort); err != nil {
		return nil, err
	}
	if s.pair, err = listen(opts.PairPort); err != nil {
		s.api.Close()
		return nil, err
	}
	if opts.PairShut { // it keeps the port's number
		s.pair.Close()
	}
	if s.ctl, err = listen(opts.CtlPort); err != nil {
		s.api.Close()
		s.pair.Close()
		return nil, err
	}
	s.http = &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	s.wg.Add(3)
	go s.accept(opts.Gate.Listener(s.api), s.serveRemote)
	go s.accept(opts.Gate.Listener(s.pair), s.servePairing)
	go func() {
		defer s.wg.Done()
		s.http.Serve(s.ctl)
	}()
	return s, nil
}

// Host is the address the TV listens on.
func (s *Sim) Host() string { return s.opts.Host }

// APIPort is the remote's port (6466 on a TV).
func (s *Sim) APIPort() int { return s.api.Addr().(*net.TCPAddr).Port }

// PairPort is the pairing port (6467 on a TV).
func (s *Sim) PairPort() int { return s.pair.Addr().(*net.TCPAddr).Port }

// ControlPort is the HTTP port of /_sim/state and /_sim/set.
func (s *Sim) ControlPort() int { return s.ctl.Addr().(*net.TCPAddr).Port }

// Name is the TV's name, as its certificate says it (the default when none was given).
func (s *Sim) Name() string { return s.opts.Name }

// MAC is the TV's MAC address, as its certificate says it.
func (s *Sim) MAC() string { return s.opts.MAC }

// Certificate is the TV's certificate.
func (s *Sim) Certificate() *x509.Certificate {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cert.Leaf
}

// State is a copy of the TV's state.
func (s *Sim) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot()
}

func (s *Sim) snapshot() State {
	st := s.st
	if st.Volume != nil {
		v := *st.Volume
		st.Volume = &v
	}
	if st.APIBudget != nil {
		v := *st.APIBudget
		st.APIBudget = &v
	}
	st.Silent = slices.Clone(st.Silent)
	st.Keys = slices.Clone(st.Keys)
	st.Launches = slices.Clone(st.Launches)
	st.Edits = slices.Clone(st.Edits)
	st.Pairings = slices.Clone(st.Pairings)
	st.Paired = len(s.paired)
	st.Open = len(s.conns)
	st.IMECounter = s.ime
	st.Admitted = len(s.remotes)
	return st
}

// Close stops listening and ends every connection.
func (s *Sim) Close() error {
	s.mu.Lock()
	s.closed = true
	for c := range s.all {
		c.Close()
	}
	s.mu.Unlock()
	s.api.Close()
	s.pair.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.http.Shutdown(ctx)
	s.wg.Wait()
	return nil
}

func (s *Sim) accept(l net.Listener, serve func(net.Conn)) {
	defer s.wg.Done()
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			c.Close()
			return
		}
		s.all[c] = true
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.all, c)
				s.mu.Unlock()
				c.Close()
			}()
			serve(c)
		}()
	}
}

func (s *Sim) silent(port string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.st.Silent, port)
}

// tlsConfig: the TV's certificate, and a client certificate asked of every client. On the
// remote's port only one it has paired gets in; a TV that doesn't know the client ends the
// handshake, which a client takes as "pair again".
func (s *Sim) tlsConfig(paired bool) *tls.Config {
	s.mu.Lock()
	cert := s.cert
	s.mu.Unlock()
	// (RequireAnyClientCert: the CAs named are only named, never checked)
	return &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAnyClientCert,
		ClientCAs: s.clientCAs, MaxVersion: s.opts.MaxTLS,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) > 0 && s.opts.Shown != nil {
				s.opts.Shown()
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(raw) > 0 {
				s.st.Shown++
			}
			if paired && (len(raw) == 0 || !s.paired[fingerprint(raw[0])]) {
				s.st.Refused++
				return errors.New("a client this TV hasn't paired with")
			}
			return nil
		}}
}

func handshake(c net.Conn, cfg *tls.Config) (*tls.Conn, error) {
	t := tls.Server(c, cfg)
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if err := t.Handshake(); err != nil {
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return t, nil
}

// ---------- pairing ----------

func (s *Sim) servePairing(c net.Conn) {
	// Each connection is an attempt of its own: the code an earlier one showed goes as it
	// starts (with the count, so nobody sees the new count with the old code), and its own
	// code goes when it ends, unless a later attempt has put up another since.
	s.mu.Lock()
	s.st.PairConnections++
	s.st.PairOpen++
	s.pairs[c] = true
	s.attempt++
	attempt := s.attempt
	s.st.Code = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.st.PairOpen--
		delete(s.pairs, c)
		if s.codeOf == attempt {
			s.st.Code = ""
		}
		ended := s.pairEnded
		s.mu.Unlock()
		if ended != nil {
			ended(attempt)
		}
	}()
	cfg := s.tlsConfig(false)
	t, err := handshake(c, cfg)
	if err != nil {
		return
	}
	serverKey, err := rsaKey(cfg.Certificates[0].Leaf)
	if err != nil {
		return
	}
	if s.silent("pair") {
		io.Copy(io.Discard, t)
		return
	}
	certs := t.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return
	}
	clientKey, err := rsaKey(certs[0])
	if err != nil {
		return
	}
	r := bufio.NewReader(t)
	var client Pairing
	var nonce []byte
	for {
		raw, err := readFrame(r)
		if err != nil {
			return
		}
		m, err := parse(raw)
		if err != nil || m.uint(poloStatus) != statusOK {
			return
		}
		var reply []byte
		switch {
		case m.has(poloPairingRequest):
			s.mu.Lock()
			s.st.PairRequests++
			drop, refuse := s.st.DropPairing, s.st.RefusePairing
			s.mu.Unlock()
			if refuse != 0 {
				writeFrame(t, poloFailure(refuse))
				return
			}
			if drop {
				return
			}
			req, _ := m.msg(poloPairingRequest)
			client = Pairing{Client: req.str(2), Service: req.str(1)}
			reply = pairingAck(s.opts.Name)
		case m.has(poloOptions):
			reply = serverOptions()
		case m.has(poloConfiguration):
			nonce = make([]byte, 2)
			rand.Read(nonce)
			s.mu.Lock()
			s.st.Code = pairingCode(clientKey, serverKey, nonce)
			s.codeOf = attempt
			s.mu.Unlock()
			reply = configurationAck()
		case m.has(poloSecret):
			sec, _ := m.msg(poloSecret)
			s.mu.Lock()
			closing, reject, mute, status := s.st.ClosePairing, s.st.RejectSecret, s.st.MuteSecret, s.st.SecretStatus
			s.mu.Unlock()
			if mute {
				continue
			}
			if closing {
				return
			}
			got, _ := sec.get(1)
			if nonce == nil || reject || string(got.b) != string(PairingSecret(clientKey, serverKey, nonce)) {
				if !reject || status == 0 {
					status = statusBadSecret
				}
				writeFrame(t, poloFailure(status))
				return
			}
			s.mu.Lock()
			s.paired[fingerprint(certs[0].Raw)] = true
			s.st.Pairings = append(s.st.Pairings, client)
			s.st.Code = ""
			s.mu.Unlock()
			reply = secretAck(got.b)
		default:
			writeFrame(t, poloFailure(statusError))
			return
		}
		if err := writeFrame(t, reply); err != nil {
			return
		}
	}
}

// ---------- the remote ----------

// remoteConn is one client of the remote. What the TV says to it goes out in order, from a
// queue, so a change told from elsewhere (a key on another connection, /_sim/set) never
// holds up the TV's state.
type remoteConn struct {
	t    *tls.Conn
	out  chan []byte
	done chan struct{}
}

func newRemoteConn(t *tls.Conn) *remoteConn {
	rc := &remoteConn{t: t, out: make(chan []byte, 256), done: make(chan struct{})}
	go func() {
		for {
			select {
			case <-rc.done:
				return
			case m := <-rc.out:
				t.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if writeFrame(t, m) != nil {
					t.Close()
					return
				}
			}
		}
	}()
	return rc
}

// send queues msg; a client too slow to take 256 messages is dropped, as a TV would.
func (rc *remoteConn) send(msg []byte) {
	select {
	case <-rc.done:
	case rc.out <- msg:
	default:
		rc.t.Close()
	}
}

func (s *Sim) serveRemote(c net.Conn) {
	t, err := handshake(c, s.tlsConfig(true))
	if err != nil {
		return
	}
	// Admitted: noted under s.mu, with the client checked again there, so a forget_client
	// that came after the TLS check (it empties s.paired, then closes what's noted) can't
	// miss it
	s.mu.Lock()
	if certs := t.ConnectionState().PeerCertificates; len(certs) == 0 || !s.paired[fingerprint(certs[0].Raw)] {
		s.mu.Unlock()
		return
	}
	s.remotes[t] = true
	// Reserve an answering connection at admission, before sending any frame. This lets
	// a test silence the connection after a foreground query without polling between them.
	silent := slices.Contains(s.st.Silent, "api")
	if !silent && s.st.APIBudget != nil {
		if *s.st.APIBudget == 0 {
			silent = true
		} else {
			remaining := *s.st.APIBudget - 1
			s.st.APIBudget = &remaining
		}
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.remotes, t)
		s.mu.Unlock()
	}()
	if silent {
		io.Copy(io.Discard, t)
		return
	}
	rc := newRemoteConn(t)
	defer func() {
		s.mu.Lock()
		delete(s.conns, rc)
		s.mu.Unlock()
		close(rc.done)
	}()
	s.mu.Lock()
	features, vendor, model := s.st.Features, s.st.Vendor, s.st.Model
	s.mu.Unlock()
	rc.send(remoteConfigure(features, vendor, model))
	r := bufio.NewReader(t)
	for {
		raw, err := readFrame(r)
		if err != nil {
			return
		}
		m, err := parse(raw)
		if err != nil {
			continue
		}
		switch {
		case m.has(rmConfigure):
			rc.send(remoteSetActive(features))
		case m.has(rmSetActive):
			s.started(rc)
		case m.has(rmPingResponse):
			s.mu.Lock()
			s.st.Pongs++
			s.mu.Unlock()
		case m.has(rmKeyInject):
			k, _ := m.msg(rmKeyInject)
			key := Key{Code: int(k.uint(1)), Direction: int(k.uint(2))}
			if s.key(key) {
				rc.send(refusal(raw))
			}
			if s.opts.AfterKey != nil {
				s.opts.AfterKey(key.Code, key.Direction)
			}
		case m.has(rmAppLinkLaunch):
			l, _ := m.msg(rmAppLinkLaunch)
			s.launch(rc, l.str(1))
		case m.has(rmImeBatchEdit):
			b, _ := m.msg(rmImeBatchEdit)
			if s.edit(b) {
				rc.send(refusal(raw))
			}
		}
	}
}

// started: the client is set up; the TV says its power, app and volume, as a TV does.
func (s *Sim) started(rc *remoteConn) {
	s.mu.Lock()
	if s.conns[rc] { // set_active again on a connection already set up: nothing more to do
		s.mu.Unlock()
		return
	}
	s.conns[rc] = true
	s.st.Connections++
	msgs := [][]byte{remoteStart(s.st.Power == "on")}
	if s.st.Power == "on" {
		msgs = append(msgs, s.appMessages()...)
	}
	if s.st.Volume != nil {
		msgs = append(msgs, setVolume(*s.st.Volume, s.st.Max, s.st.Muted))
	}
	for _, m := range msgs { // queued before any change another client makes
		rc.send(m)
	}
	every := s.st.PingEvery
	s.mu.Unlock()
	if every > 0 { // (Set keeps it to a positive Duration)
		go func() {
			tick := time.NewTicker(time.Duration(every * float64(time.Second)))
			defer tick.Stop()
			for n := 1; ; n++ {
				select {
				case <-rc.done:
					return
				case <-tick.C:
					rc.send(pingRequest(n))
				}
			}
		}()
	}
}

// appMessages: the app in front and the text field with focus (s.mu held).
func (s *Sim) appMessages() [][]byte {
	field := 0
	if s.st.IMEField {
		field = s.st.IMEFieldCounter
	}
	var out [][]byte
	if s.st.App != "" || field != 0 {
		out = append(out, imeKeyInject(s.st.App, s.ime, field))
	}
	if field != 0 {
		out = append(out, imeShow(field))
	}
	return out
}

// broadcast queues msgs for every client set up (s.mu held).
func (s *Sim) broadcast(msgs ...[]byte) {
	for rc := range s.conns {
		for _, m := range msgs {
			rc.send(m)
		}
	}
}

// broadcastIn is broadcast, wait from now.
func (s *Sim) broadcastIn(wait time.Duration, msg []byte) {
	if wait == 0 {
		s.broadcast(msg)
		return
	}
	time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.broadcast(msg)
	})
}

func (s *Sim) volumeMessage() []byte {
	return setVolume(*s.st.Volume, s.st.Max, s.st.Muted)
}

// key records a key the TV got and does what it does; true when the TV refuses it
// (refuse_keys), which then does nothing.
func (s *Sim) key(k Key) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k.At = time.Since(s.t0).Seconds()
	s.st.Keys = append(s.st.Keys, k)
	if s.st.RefuseKeys {
		return true
	}
	switch k.Code {
	case keyPower:
		if s.st.Power == "on" {
			s.st.Power = "standby"
			s.broadcast(remoteStart(false))
		} else {
			s.st.Power = "on"
			s.broadcast(append([][]byte{remoteStart(true)}, s.appMessages()...)...)
		}
	case keyVolumeUp, keyVolumeDown:
		if s.st.Volume == nil {
			return false
		}
		v := *s.st.Volume
		step := max(s.st.VolumeStep, 1)
		if k.Code == keyVolumeUp {
			v = min(v+step, s.st.Max)
		} else {
			v = max(v-step, 0)
		}
		from := *s.st.Volume
		s.st.Volume = &v
		wait := time.Duration(s.st.VolumeDelay * float64(time.Second))
		if s.st.VolumeGlide {
			for l := from + 1; l < v; l++ {
				s.broadcastIn(wait, setVolume(l, s.st.Max, s.st.Muted))
				wait += 30 * time.Millisecond
			}
		}
		s.broadcastIn(wait, s.volumeMessage())
	case keyVolumeMute:
		s.st.Muted = !s.st.Muted
		if s.st.Volume != nil {
			s.broadcast(s.volumeMessage())
		}
	}
	return false
}

const marketLaunch = "market://launch?id="

func (s *Sim) launch(rc *remoteConn, link string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Launches = append(s.st.Launches, link)
	if n := s.st.RefuseLink; n > 0 {
		gap := time.Duration(s.st.RefuseGap * float64(time.Second))
		rc.send(linkRefused(link))
		go func() {
			for i := 1; i < n; i++ {
				select {
				case <-rc.done:
					return
				case <-time.After(gap):
					rc.send(linkRefused(link))
				}
			}
		}()
		return
	}
	if pkg, ok := strings.CutPrefix(link, marketLaunch); ok && pkg != "" {
		s.st.App = pkg
		s.ime++
		if s.st.Power == "on" {
			s.broadcast(s.appMessages()...)
		}
	}
}

// edit records text the TV got; true when the TV refuses it.
func (s *Sim) edit(b fields) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range b.all(3) {
		info, err := parse(f.b)
		if err != nil {
			continue
		}
		obj, _ := info.msg(2)
		edit := Edit{ImeCounter: int(b.uint(1)), FieldCounter: int(b.uint(2)),
			Insert: int(info.uint(1)), Text: obj.str(3), Start: int(obj.uint(1)), End: int(obj.uint(2))}
		s.st.Edits = append(s.st.Edits, edit)
		if s.st.IMEField && !s.st.IMEHandover && !s.st.RefuseText && edit.ImeCounter == s.ime && edit.FieldCounter == s.st.IMEFieldCounter {
			s.st.AppliedEdits++
		}
	}
	return s.st.RefuseText
}

// ---------- the control endpoint ----------

func (s *Sim) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_sim/state", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, s.State())
	})
	mux.HandleFunc("POST /_sim/set", func(w http.ResponseWriter, r *http.Request) {
		var changes map[string]json.RawMessage
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&changes); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.Set(changes); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, s.State())
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// Set changes the TV: a State's fields by their JSON names, and "clear" (true: forget what
// clients did), "end_pairings" (true: close the pairings under way) and "forget_client" (true: forget every paired client, and end their
// connections). A change of power, app or volume is told to the clients connected, as a
// TV tells its remotes.
func (s *Sim) Set(changes map[string]json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	var forget, reset, endPairings bool
	for k, raw := range changes {
		var err error
		switch k {
		case "clear":
			var clear bool
			if err = decode(raw, &clear); err == nil && clear {
				st.Keys, st.Launches, st.Edits, st.Pairings = []Key{}, []string{}, []Edit{}, []Pairing{}
				st.Connections, st.Refused, st.PairConnections, st.PairRequests, st.Pongs, st.Code = 0, 0, 0, 0, 0, ""
				st.AppliedEdits, st.Shown = 0, 0
			}
		case "forget_client":
			err = decode(raw, &forget)
		case "factory_reset":
			if err = decode(raw, &reset); err == nil && reset {
				forget = true
			}
		case "end_pairings":
			err = decode(raw, &endPairings)
		case "power":
			err = decode(raw, &st.Power)
			if err == nil && st.Power != "on" && st.Power != "standby" {
				err = errors.New(`"on" or "standby"`)
			}
		case "volume":
			err = decode(raw, &st.Volume) // a new int, or nil: never the one the old state holds
		case "max":
			err = decode(raw, &st.Max)
		case "volume_step":
			err = decode(raw, &st.VolumeStep)
		case "volume_glide":
			err = decode(raw, &st.VolumeGlide)
		case "volume_delay":
			err = decode(raw, &st.VolumeDelay)
		case "muted":
			err = decode(raw, &st.Muted)
		case "app":
			err = decode(raw, &st.App)
		case "vendor":
			err = decode(raw, &st.Vendor)
		case "model":
			err = decode(raw, &st.Model)
		case "features":
			err = decode(raw, &st.Features)
		case "ime_field":
			err = decode(raw, &st.IMEField)
		case "ime_field_counter":
			err = decode(raw, &st.IMEFieldCounter)
			if err == nil && (st.IMEFieldCounter < 1 || st.IMEFieldCounter > 1<<31-1) {
				err = errors.New("must be a positive int32")
			}
		case "ime_handover":
			err = decode(raw, &st.IMEHandover)
		case "refuse_link":
			var b bool
			if decode(raw, &b) == nil {
				st.RefuseLink = map[bool]int{false: 0, true: 1}[b]
			} else {
				err = decode(raw, &st.RefuseLink)
			}
		case "refuse_gap":
			err = decode(raw, &st.RefuseGap)
		case "refuse_text":
			err = decode(raw, &st.RefuseText)
		case "refuse_keys":
			err = decode(raw, &st.RefuseKeys)
		case "silent":
			err = decode(raw, &st.Silent)
			if st.Silent == nil {
				st.Silent = []string{}
			}
		case "api_budget":
			err = decode(raw, &st.APIBudget)
			if err == nil && st.APIBudget != nil && *st.APIBudget < 0 {
				err = errors.New("must be nonnegative or null")
			}
		case "close_pairing":
			err = decode(raw, &st.ClosePairing)
		case "refuse_pairing":
			err = decode(raw, &st.RefusePairing)
		case "mute_secret":
			err = decode(raw, &st.MuteSecret)
		case "drop_pairing":
			err = decode(raw, &st.DropPairing)
		case "reject_secret":
			err = decode(raw, &st.RejectSecret)
		case "secret_status":
			err = decode(raw, &st.SecretStatus)
		case "ping_every":
			err = decode(raw, &st.PingEvery)
			if err == nil && st.PingEvery != 0 && !(st.PingEvery > 0 && st.PingEvery <= maxPingEvery &&
				time.Duration(st.PingEvery*float64(time.Second)) > 0) {
				err = fmt.Errorf("0 (none), or seconds from 1ns up to %g", maxPingEvery)
			}
		default:
			err = errors.New("no such setting")
		}
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
	}
	if st.Max < 1 {
		return errors.New("max: at least 1")
	}
	if st.Volume != nil && (*st.Volume < 0 || *st.Volume > st.Max) {
		// a TV never says a level past its maximum: one that doesn't fit is the maximum
		v := min(max(*st.Volume, 0), st.Max)
		st.Volume = &v
	}
	if reset {
		cert, err := serverCert(s.opts.CertStyle, s.opts.Name, s.opts.MAC, nil)
		if err != nil {
			return err
		}

		s.cert = cert
	}
	old := s.st
	s.st = st
	if endPairings {
		for c := range s.pairs {
			c.Close()
		}
	}
	if forget {
		clear(s.paired)
		for c := range s.remotes { // the pairing port's connections stay open
			c.Close()
		}
	}
	var msgs [][]byte
	if st.Power != old.Power {
		msgs = append(msgs, remoteStart(st.Power == "on"))
	}
	if st.App != old.App { // in standby too: the TV says the new app, counter and all, as it wakes
		s.ime++
	}
	if st.Power == "on" && (st.App != old.App || st.IMEField != old.IMEField || st.IMEFieldCounter != old.IMEFieldCounter || st.Power != old.Power) {
		msgs = append(msgs, s.appMessages()...)
	}
	if st.Volume != nil && (old.Volume == nil || *st.Volume != *old.Volume || st.Muted != old.Muted ||
		st.Max != old.Max) {
		msgs = append(msgs, s.volumeMessage())
	}
	if len(msgs) > 0 {
		s.broadcast(msgs...)
	}
	return nil
}

// maxPingEvery: a day; more would overflow a Duration long before it mattered.
const maxPingEvery = 86400.0

// decode reads raw into a fresh value and only then sets *dst: a slice or pointer the old
// state still holds is never written into, and a value that doesn't decode changes nothing.
func decode[T any](raw json.RawMessage, dst *T) error {
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	*dst = v
	return nil
}
