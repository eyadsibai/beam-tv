package atvremote

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The golden bytes, made with androidtvremote2 (tests/fixtures/atvremote/make.py)
var fixtures = filepath.Join("..", "..", "..", "..", "tests", "fixtures", "atvremote")

func golden(t *testing.T, name string) []byte {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(fixtures, name+".hex"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWhatTheTVSaysIsByteForByteTheLibrarys(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i)
	}
	for name, got := range map[string][]byte{
		"tv-pairing-request-ack":  pairingAck(DefaultName),
		"tv-options":              serverOptions(),
		"tv-configuration-ack":    configurationAck(),
		"tv-secret-ack":           secretAck(secret),
		"tv-bad-secret":           poloFailure(statusBadSecret),
		"tv-configure":            remoteConfigure(defaultFeatures, DefaultVendor, DefaultModel),
		"tv-set-active":           remoteSetActive(defaultFeatures),
		"tv-start-on":             remoteStart(true),
		"tv-start-standby":        remoteStart(false),
		"tv-ime-key-inject":       imeKeyInject("com.google.android.tvlauncher", 1, 0),
		"tv-ime-key-inject-field": imeKeyInject("com.google.android.youtube.tv", 2, 1),
		"tv-ime-show":             imeShow(1),
		"tv-volume":               setVolume(25, 100, false),
		"tv-volume-muted":         setVolume(7, 100, true),
		"tv-ping":                 pingRequest(3),
		"tv-link-refused":         linkRefused("market://launch?id=com.example.nothing"),
	} {
		if want := golden(t, name); !bytes.Equal(got, want) {
			t.Errorf("%s: %x, want %x", name, got, want)
		}
	}
}

func TestItReadsWhatTheLibrarySends(t *testing.T) {
	m, err := parse(golden(t, "client-pairing-request"))
	if err != nil {
		t.Fatal(err)
	}
	req, _ := m.msg(poloPairingRequest)
	if m.uint(poloStatus) != statusOK || req.str(1) != "atvremote" || req.str(2) != "Beam" {
		t.Errorf("pairing request: %v", m)
	}
	for name, want := range map[string]Key{"client-key-power": {Code: 26, Direction: 3},
		"client-key-dpad-up": {Code: 19, Direction: 3}, "client-key-volume-mute": {Code: 164, Direction: 3}} {
		m, _ := parse(golden(t, name))
		k, ok := m.msg(rmKeyInject)
		if got := (Key{Code: int(k.uint(1)), Direction: int(k.uint(2))}); !ok || got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	m, _ = parse(golden(t, "client-configure"))
	c, _ := m.msg(rmConfigure)
	info, _ := c.msg(2)
	if c.uint(1) != featurePing|featureKey|featurePower|featureVolume|featureAppLink|featureIME ||
		info.str(5) != "atvremote" || info.str(6) != "1.0.0" {
		t.Errorf("configure: %v %v", c, info)
	}
	m, _ = parse(golden(t, "client-app-link-market"))
	l, _ := m.msg(rmAppLinkLaunch)
	if l.str(1) != "market://launch?id=com.netflix.ninja" {
		t.Errorf("app link: %q", l.str(1))
	}
	s := &Sim{st: defaultState()}
	m, _ = parse(golden(t, "client-ime-batch-edit"))
	b, _ := m.msg(rmImeBatchEdit)
	s.edit(b)
	// after the TV said field 1 of app 2 (tv-ime-key-inject-field), the text goes there
	if want := []Edit{{ImeCounter: 2, FieldCounter: 1, Insert: 1, Text: "hello wörld", Start: 11, End: 11}}; fmt.Sprint(s.st.Edits) != fmt.Sprint(want) {
		t.Errorf("edits: %+v, want %+v", s.st.Edits, want)
	}
}

func TestFraming(t *testing.T) {
	var buf bytes.Buffer
	writeFrame(&buf, golden(t, "client-app-link-long"))
	if want := golden(t, "framed"); !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("framed: %x, want %x", buf.Bytes(), want)
	}
	got, err := readFrame(bufio.NewReader(bytes.NewReader(buf.Bytes())))
	if err != nil || !bytes.Equal(got, golden(t, "client-app-link-long")) {
		t.Fatalf("read back: %x %v", got, err)
	}
}

func TestPairingSecretVectors(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(fixtures, "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		ClientN string  `json:"client_n"`
		ClientE int     `json:"client_e"`
		ServerN string  `json:"server_n"`
		ServerE int     `json:"server_e"`
		Code    string  `json:"code"`
		Secret  *string `json:"secret"`
	}
	if err := json.Unmarshal(text, &vectors); err != nil || len(vectors) == 0 {
		t.Fatal(err, len(vectors))
	}
	key := func(n string, e int) *rsa.PublicKey {
		N, ok := new(big.Int).SetString(n, 16)
		if !ok {
			t.Fatalf("modulus %q", n)
		}
		return &rsa.PublicKey{N: N, E: e}
	}
	for _, v := range vectors {
		client, server := key(v.ClientN, v.ClientE), key(v.ServerN, v.ServerE)
		nonce, _ := hex.DecodeString(v.Code[2:])
		secret := PairingSecret(client, server, nonce)
		check, _ := hex.DecodeString(v.Code[:2])
		if v.Secret == nil { // the library refuses this code: its first byte isn't the secret's
			if secret[0] == check[0] {
				t.Errorf("%s: the secret starts %02x, as the code does", v.Code, secret[0])
			}
			continue
		}
		if hex.EncodeToString(secret) != *v.Secret {
			t.Errorf("%s: secret %x, want %s", v.Code, secret, *v.Secret)
		}
		if got := pairingCode(client, server, nonce); !strings.EqualFold(got, v.Code) {
			t.Errorf("code %s, want %s", got, v.Code)
		}
	}
}

// ---------- the simulator, end to end, as a client ----------

func clientCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1000), Subject: pkix.Name{CommonName: "Beam"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

type client struct {
	t *testing.T
	c *tls.Conn
	r *bufio.Reader
}

func dial(t *testing.T, port int, cert tls.Certificate) (*client, error) {
	t.Helper()
	// the dialer's timeout bounds the TCP connection and the TLS handshake together
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", fmt.Sprintf("127.0.0.1:%d", port),
		&tls.Config{Certificates: []tls.Certificate{cert}, InsecureSkipVerify: true})
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(10 * time.Second)) // and this, the frames after it
	t.Cleanup(func() { c.Close() })
	return &client{t: t, c: c, r: bufio.NewReader(c)}, nil
}

func (c *client) send(msg []byte) {
	c.t.Helper()
	if err := writeFrame(c.c, msg); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) read() ([]byte, error) { return readFrame(c.r) }

// expect reads the next message and checks it's want.
func (c *client) expect(what string, want []byte) {
	c.t.Helper()
	got, err := c.read()
	if err != nil {
		c.t.Fatalf("%s: %v", what, err)
	}
	if !bytes.Equal(got, want) {
		c.t.Fatalf("%s: %x, want %x", what, got, want)
	}
}

func start(t *testing.T) *Sim {
	t.Helper()
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// pair pairs cert with the simulator the way androidtvremote2 does, its own messages and all.
func pair(t *testing.T, s *Sim, cert tls.Certificate) {
	t.Helper()
	c, err := dial(t, s.PairPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	c.send(golden(t, "client-pairing-request"))
	c.expect("pairing request ack", golden(t, "tv-pairing-request-ack"))
	c.send(golden(t, "client-options"))
	c.expect("options", golden(t, "tv-options"))
	c.send(golden(t, "client-configuration"))
	c.expect("configuration ack", golden(t, "tv-configuration-ack"))
	code := s.State().Code
	if len(code) != 6 || strings.ToUpper(code) != code {
		t.Fatalf("the code on the screen: %q", code)
	}
	nonce, _ := hex.DecodeString(code[2:])
	server, _ := rsaKey(c.c.ConnectionState().PeerCertificates[0])
	secret := PairingSecret(&cert.PrivateKey.(*rsa.PrivateKey).PublicKey, server, nonce)
	if fmt.Sprintf("%02X", secret[0]) != code[:2] {
		t.Fatalf("code %s, secret %x", code, secret)
	}
	c.send(outer(statusOK, poloSecret, enc(nil).bytes(1, secret)))
	c.expect("secret ack", secretAck(secret))
}

// connect opens the remote and goes through its handshake, as androidtvremote2 does.
func connect(t *testing.T, s *Sim, cert tls.Certificate) *client {
	t.Helper()
	c, err := dial(t, s.APIPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	c.expect("configure", golden(t, "tv-configure"))
	c.send(golden(t, "client-configure"))
	c.expect("set active", golden(t, "tv-set-active"))
	c.send(golden(t, "client-set-active"))
	return c
}

func TestPairingThenTheRemote(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	if st := s.State(); st.Paired != 1 || len(st.Pairings) != 1 || st.Pairings[0] != (Pairing{"Beam", "atvremote"}) ||
		st.Code != "" {
		t.Fatalf("after pairing: %+v", st)
	}

	c := connect(t, s, cert)
	c.expect("power", golden(t, "tv-start-on"))
	c.expect("app", golden(t, "tv-ime-key-inject"))
	c.expect("volume", golden(t, "tv-volume"))

	c.send(golden(t, "client-key-volume-mute"))
	c.expect("muted", setVolume(25, 100, true))
	c.send(golden(t, "client-key-power"))
	c.expect("standby", golden(t, "tv-start-standby"))
	c.send(golden(t, "client-app-link-market"))
	c.send(golden(t, "client-ime-batch-edit"))
	c.send(golden(t, "client-key-power"))
	c.expect("on again", golden(t, "tv-start-on"))
	got, _ := c.read()
	if m, _ := parse(got); !m.has(rmImeKeyInject) {
		t.Fatalf("after power on, the app: %x", got)
	}
	st := s.State()
	var keys []Key
	for _, k := range st.Keys {
		keys = append(keys, Key{Code: k.Code, Direction: k.Direction})
	}
	if fmt.Sprint(keys) != "[{164 3 0} {26 3 0} {26 3 0}]" ||
		!slices.Equal(st.Launches, []string{"market://launch?id=com.netflix.ninja"}) ||
		st.App != "com.netflix.ninja" || len(st.Edits) != 1 || st.Edits[0].Text != "hello wörld" || st.Power != "on" ||
		st.Connections != 1 || st.Open != 1 {
		t.Fatalf("state: %+v", st)
	}
}

func TestAWrongSecret(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	c, err := dial(t, s.PairPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ send, want string }{{"client-pairing-request", "tv-pairing-request-ack"},
		{"client-options", "tv-options"}, {"client-configuration", "tv-configuration-ack"}} {
		c.send(golden(t, step.send))
		c.expect(step.want, golden(t, step.want))
	}
	c.send(outer(statusOK, poloSecret, enc(nil).bytes(1, make([]byte, 32))))
	c.expect("bad secret", golden(t, "tv-bad-secret"))
	_, err = c.read()
	closedByPeer(t, "after a wrong secret", err)
	waitFor(t, "the code to go with its attempt", func() bool { return s.State().Code == "" })
	if st := s.State(); st.Paired != 0 || len(st.Pairings) != 0 {
		t.Fatalf("paired: %+v", st)
	}
}

// closedByPeer: err is the TV closing the connection, not this end's read deadline running out.
func closedByPeer(t *testing.T, what string, err error) {
	t.Helper()
	var ne net.Error
	switch {
	case err == nil:
		t.Fatalf("%s: still open", what)
	case errors.As(err, &ne) && ne.Timeout():
		t.Fatalf("%s: still open (the read timed out: %v)", what, err)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %s", what)
		}
	}
}

// configured opens a pairing connection and takes it as far as the code on the screen.
func configured(t *testing.T, s *Sim, cert tls.Certificate) *client {
	t.Helper()
	c, err := dial(t, s.PairPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ send, want string }{{"client-pairing-request", "tv-pairing-request-ack"},
		{"client-options", "tv-options"}, {"client-configuration", "tv-configuration-ack"}} {
		c.send(golden(t, step.send))
		c.expect(step.want, golden(t, step.want))
	}
	return c
}

func TestThePairingCodeGoesWithItsAttempt(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	a := configured(t, s, cert)
	if s.State().Code == "" {
		t.Fatal("no code on the screen")
	}
	a.c.Close() // the client gives up: its code goes
	waitFor(t, "the code to go when its attempt ends", func() bool { return s.State().Code == "" })

	a = configured(t, s, cert)
	// a second attempt: the moment it's counted, the first one's code is gone
	b, err := dial(t, s.PairPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second attempt", func() bool { return s.State().PairConnections == 3 })
	if st := s.State(); st.Code != "" {
		t.Fatalf("the second attempt is counted with the first one's code %q on the screen", st.Code)
	}
	for _, step := range []struct{ send, want string }{{"client-pairing-request", "tv-pairing-request-ack"},
		{"client-options", "tv-options"}, {"client-configuration", "tv-configuration-ack"}} {
		b.send(golden(t, step.send))
		b.expect(step.want, golden(t, step.want))
	}
	code := s.State().Code
	ended := make(chan int, 4)
	s.mu.Lock()
	s.pairEnded = func(attempt int) { ended <- attempt }
	s.mu.Unlock()
	a.c.Close() // the first attempt ending leaves the second one's code alone
	select {
	case n := <-ended:
		if n != 2 {
			t.Fatalf("attempt %d ended, want 2 (a's)", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first attempt didn't end")
	}
	if got := s.State().Code; code == "" || got != code {
		t.Fatalf("code %q after the first attempt ended, want the second one's %q", got, code)
	}
}

func TestAClientItDoesntKnowIsTurnedAway(t *testing.T) {
	s := start(t)
	c, err := dial(t, s.APIPort(), clientCert(t))
	if err == nil {
		_, err = c.read() // TLS 1.3: the client hears of it as it first reads
	}
	if err == nil {
		t.Fatal("an unpaired client got in")
	}
	if st := s.State(); st.Refused != 1 || st.Connections != 0 {
		t.Fatalf("state: %+v", st)
	}
}

func TestAClientPairedFromTheStart(t *testing.T) {
	cert := clientCert(t)
	known, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	s, err := Start(Options{Paired: []*x509.Certificate{known}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	connect(t, s, cert).expect("power", golden(t, "tv-start-on"))
	c, err := dial(t, s.APIPort(), clientCert(t))
	if err == nil {
		_, err = c.read()
	}
	if err == nil {
		t.Fatal("a client it doesn't know got in")
	}
	if st := s.State(); st.Refused != 1 || st.Connections != 1 || st.PairConnections != 0 {
		t.Fatalf("state: %+v", st)
	}
}

func TestARefusedLinkAndWhatSetTells(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	c := connect(t, s, cert)
	for range 3 { // power, app, volume
		c.read()
	}
	set := func(js string) {
		t.Helper()
		var changes map[string]json.RawMessage
		if err := json.Unmarshal([]byte(js), &changes); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(changes); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"refuse_link": 2, "refuse_gap": 0.05}`)
	c.send(enc(nil).bytes(rmAppLinkLaunch, enc(nil).str(1, "market://launch?id=com.example.nothing")))
	c.expect("refused", golden(t, "tv-link-refused"))
	c.expect("refused again", golden(t, "tv-link-refused"))
	if st := s.State(); st.App != "com.google.android.tvlauncher" {
		t.Fatalf("a refused link changed the app: %q", st.App)
	}
	set(`{"refuse_text": true}`)
	c.send(golden(t, "client-ime-batch-edit"))
	c.expect("text refused", refusal(golden(t, "client-ime-batch-edit")))
	set(`{"volume": 7, "muted": true}`)
	c.expect("volume", golden(t, "tv-volume-muted"))
	set(`{"power": "standby"}`)
	c.expect("standby", golden(t, "tv-start-standby"))
	set(`{"volume": null}`)
	if st := s.State(); st.Volume != nil {
		t.Fatalf("volume: %v", *st.Volume)
	}
	if err := s.Set(map[string]json.RawMessage{"nonsense": json.RawMessage("1")}); err == nil {
		t.Fatal("an unknown setting was taken")
	}
	set(`{"forget_client": true}`)
	_, err := c.read()
	closedByPeer(t, "a forgotten client's connection", err)
	if c2, err := dial(t, s.APIPort(), cert); err == nil {
		if _, err := c2.read(); err == nil {
			t.Fatal("a forgotten client got back in")
		}
	}
}

func TestTheNameAndMACInTheCertificate(t *testing.T) {
	for _, style := range []string{"nexus", "shield"} {
		cert, err := serverCert(style, "Living Room TV", "02:00:00:00:00:41", nil)
		if err != nil {
			t.Fatal(err)
		}
		// androidtvremote2's _parse_name_and_mac: the name from dnQualifier's last part,
		// else CN's last but one; the MAC from CN's last part
		var cn, dnq string
		for _, a := range cert.Leaf.Subject.Names {
			switch {
			case a.Type.Equal(oidDNQualifier):
				dnq = a.Value.(string)
			case a.Type.Equal([]int{2, 5, 4, 3}):
				cn = a.Value.(string)
			}
		}
		parts := strings.Split(cn, "/")
		name := parts[len(parts)-2]
		if dnq != "" {
			d := strings.Split(dnq, "/")
			name = d[len(d)-1]
		}
		if name != "Living Room TV" || parts[len(parts)-1] != "02:00:00:00:00:41" {
			t.Errorf("%s: CN %q dnQualifier %q", style, cn, dnq)
		}
	}
}

func TestItListensOnlyWhereItsTold(t *testing.T) {
	s := start(t)
	for _, port := range []int{s.APIPort(), s.PairPort(), s.ControlPort()} {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err != nil {
			t.Errorf("port %d: %v", port, err)
		} else {
			c.Close()
		}
	}
	if s.Host() != "127.0.0.1" {
		t.Fatalf("host %q", s.Host())
	}
	boundTo(t, s, "127.0.0.1")

	// Also recognize the default simulator by its certificate or control
	// state, and check it cannot answer on the other IP family.
	for _, port := range []int{s.APIPort(), s.PairPort(), s.ControlPort()} {
		if !answersAs(t, s, net.JoinHostPort("127.0.0.1", fmt.Sprint(port))) {
			t.Errorf("default simulator does not answer on port %d", port)
		}
		if answersAs(t, s, net.JoinHostPort("::1", fmt.Sprint(port))) {
			t.Errorf("default simulator also answers on IPv6 port %d", port)
		}
	}

	t.Run("explicit loopback", func(t *testing.T) {
		host := "127.77.0.1"
		elsewhere := []string{"127.0.0.1", "127.77.0.2", "::1"}
		if contract.OneLoopback() {
			// Darwin has only one IPv4 loopback address. An explicit
			// IPv6 loopback listener gives the same isolation witness.
			host = "::1"
			elsewhere = []string{"127.0.0.1"}
			probe, err := net.Listen("tcp6", "[::1]:0")
			if err != nil {
				if errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) ||
					errors.Is(err, syscall.EPROTONOSUPPORT) {
					t.Skipf("IPv6 loopback unavailable for the second-address witness: %v", err)
				}
				t.Fatal(err)
			}
			if err := probe.Close(); err != nil {
				t.Fatal(err)
			}
		}

		// Another program really owns the same port on IPv4 loopback
		// (#388). Reserve it first, then require the simulator to bind
		// that port on its explicit, different address.
		competing, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for c, err := competing.Accept(); err == nil; c, err = competing.Accept() {
				c.Close()
			}
		}()
		defer func() {
			competing.Close()
			<-done
		}()
		port := competing.Addr().(*net.TCPAddr).Port
		other, err := Start(Options{Host: host, APIPort: port})
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if contract.OneLoopback() && other.Host() != "::1" {
			t.Fatalf("one-loopback fixture used %q; want the IPv6 loopback ::1", other.Host())
		}
		boundTo(t, other, host)
		if other.APIPort() != port {
			t.Fatalf("simulator API port %d, want competing port %d", other.APIPort(), port)
		}
		for _, port := range []int{other.APIPort(), other.PairPort(), other.ControlPort()} {
			addr := net.JoinHostPort(host, fmt.Sprint(port))
			if !answersAs(t, other, addr) {
				t.Errorf("not listening on %s", addr)
			}
			for _, elsewhere := range elsewhere {
				addr := net.JoinHostPort(elsewhere, fmt.Sprint(port))
				if answersAs(t, other, addr) {
					t.Errorf("listening on %s too", addr)
				}
			}
		}
	})
}

// answersAs says whether s answers at addr. Something else may: a port of this machine's is
// another address's too, and tests beside this one listen on loopback. It's s if it shows s's
// certificate (the API and pairing ports) or s's state (the control port), which has a model
// only s has.
func answersAs(t *testing.T, s *Sim, addr string) bool {
	t.Helper()
	token := hex.EncodeToString(s.cert.Leaf.SerialNumber.Bytes()) + fmt.Sprint(time.Now().UnixNano())
	if err := s.Set(map[string]json.RawMessage{"model": json.RawMessage(`"` + token + `"`)}); err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	var shown []byte
	tc := tls.Client(c, &tls.Config{InsecureSkipVerify: true, VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) > 0 {
			shown = raw[0]
		}
		return nil
	}})
	tc.Handshake() // (the TV may want a client's certificate, after it has shown its own)
	if bytes.Equal(shown, s.cert.Leaf.Raw) {
		return true
	}
	c2, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	defer c2.Close()
	c2.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintf(c2, "GET /_sim/state HTTP/1.0\r\nHost: x\r\n\r\n")
	body, _ := io.ReadAll(c2)
	return bytes.Contains(body, []byte(token))
}

// boundTo: each of the three listeners is bound to ip itself (what the socket says, not what
// was asked for).
func boundTo(t *testing.T, s *Sim, ip string) {
	t.Helper()
	for name, l := range map[string]net.Listener{"api": s.api, "pair": s.pair, "control": s.ctl} {
		if got := l.Addr().(*net.TCPAddr).IP; !got.Equal(net.ParseIP(ip)) {
			t.Errorf("the %s port is bound to %s, not %s", name, got, ip)
		}
	}
}

func TestItRefusesAnAddressPastLoopback(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "::", "192.168.1.20", "10.0.0.1", "192.0.3.1", "198.51.100.7", "example.com", "localhost.example"} {
		if s, err := Start(Options{Host: host}); err == nil {
			s.Close()
			t.Errorf("%s: it started", host)
		} else if !strings.Contains(err.Error(), "isn't a loopback address") {
			t.Errorf("%s: %v", host, err)
		}
	}
}

func TestPingsAndTheirAnswers(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	if err := s.Set(map[string]json.RawMessage{"ping_every": json.RawMessage("0.05")}); err != nil {
		t.Fatal(err)
	}
	c := connect(t, s, cert)
	c.send(golden(t, "client-set-active")) // set_active again: still one ping loop
	var seq []uint64
	for len(seq) < 6 {
		raw, err := c.read()
		if err != nil {
			t.Fatal(err)
		}
		m, _ := parse(raw)
		if !m.has(rmPingRequest) {
			continue // the power, app and volume, twice
		}
		p, _ := m.msg(rmPingRequest)
		seq = append(seq, p.uint(1))
		if !bytes.Equal(raw, pingRequest(int(p.uint(1)))) {
			t.Fatalf("ping %x", raw)
		}
		c.send(golden(t, "client-ping-response")) // as androidtvremote2 answers (val1 3)
	}
	for i, n := range seq {
		if n != uint64(i+1) {
			t.Fatalf("pings %v: one loop counts 1, 2, 3, ...", seq)
		}
	}
	if st := s.State(); st.Connections != 1 {
		t.Fatalf("set_active twice counted %d connections", st.Connections)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.State().Pongs != 6 {
		if time.Now().After(deadline) {
			t.Fatalf("pongs %d, want 6", s.State().Pongs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSetDecodesIntoAFreshValue(t *testing.T) {
	s := start(t)
	before := s.State()
	if before.Volume == nil {
		t.Fatal("no volume")
	}
	held := before.Volume
	was := *held
	if err := s.Set(map[string]json.RawMessage{"volume": json.RawMessage("7")}); err != nil {
		t.Fatal(err)
	}
	if *held != was || *s.State().Volume != 7 {
		t.Fatalf("a State taken before Set changed: %d (was %d), now %d", *held, was, *s.State().Volume)
	}
	if err := s.Set(map[string]json.RawMessage{"volume": json.RawMessage(`"loud"`)}); err == nil ||
		*s.State().Volume != 7 {
		t.Fatalf("a volume that doesn't decode: %v, now %d", err, *s.State().Volume)
	}
	if err := s.Set(map[string]json.RawMessage{"volume": json.RawMessage("null")}); err != nil || s.State().Volume != nil {
		t.Fatalf("null volume: %v %v", err, s.State().Volume)
	}

	// A Set that fails changes nothing, not even a slice the state holds: decoding "silent"
	// in place would write "pair" into the live state's array before "power" is refused.
	// (The map's order is random, so it's tried until "silent" has surely come first.)
	for i := 0; i < 64; i++ {
		if err := s.Set(map[string]json.RawMessage{"silent": json.RawMessage(`["api","pair"]`)}); err != nil {
			t.Fatal(err)
		}
		err := s.Set(map[string]json.RawMessage{"silent": json.RawMessage(`["pair"]`), "power": json.RawMessage(`"bogus"`)})
		if err == nil {
			t.Fatal("power bogus: no error")
		}
		if got := s.State().Silent; fmt.Sprint(got) != "[api pair]" {
			t.Fatalf("after a Set that failed, silent is %v, want [api pair]", got)
		}
	}
}

func TestPingEveryIsADurationOrNone(t *testing.T) {
	s := start(t)
	for _, bad := range []string{"0.0000000005", "-1", "1e300"} {
		if err := s.Set(map[string]json.RawMessage{"ping_every": json.RawMessage(bad)}); err == nil {
			t.Errorf("ping_every %s was taken", bad)
		}
	}
	for _, good := range []string{"0", "0.05", "86400"} {
		if err := s.Set(map[string]json.RawMessage{"ping_every": json.RawMessage(good)}); err != nil {
			t.Errorf("ping_every %s: %v", good, err)
		}
	}
}

func TestAnAppChangedInStandbyGetsANewIMECounter(t *testing.T) {
	s := start(t)
	before := s.State().IMECounter
	if err := s.Set(map[string]json.RawMessage{"app": json.RawMessage(`"com.netflix.ninja"`),
		"power": json.RawMessage(`"standby"`)}); err != nil {
		t.Fatal(err)
	}
	if got := s.State().IMECounter; got != before+1 {
		t.Fatalf("IME counter %d after the app changed in standby, want %d", got, before+1)
	}
}

func TestTheVolumeNeverPassesItsMaximum(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	c := connect(t, s, cert)
	for range 3 { // power, app, volume
		c.read()
	}
	if err := s.Set(map[string]json.RawMessage{"max": json.RawMessage("10")}); err != nil {
		t.Fatal(err)
	}
	c.expect("the volume at the new maximum", setVolume(10, 10, false))
	if err := s.Set(map[string]json.RawMessage{"volume": json.RawMessage("2"), "max": json.RawMessage("1")}); err != nil {
		t.Fatal(err)
	}
	c.expect("the volume at the new maximum", setVolume(1, 1, false))
	if err := s.Set(map[string]json.RawMessage{"max": json.RawMessage("30")}); err != nil {
		t.Fatal(err)
	}
	c.expect("a larger maximum", setVolume(1, 30, false))
	if err := s.Set(map[string]json.RawMessage{"max": json.RawMessage("0")}); err == nil {
		t.Fatal("max 0 was taken")
	}
}

func TestVolumeKeysStepGlideAndDelay(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	c := connect(t, s, cert)
	for range 3 { // power, app, volume
		c.read()
	}
	if err := s.Set(map[string]json.RawMessage{"volume_step": json.RawMessage("3"), "volume_glide": json.RawMessage("true"),
		"volume_delay": json.RawMessage("0.05")}); err != nil {
		t.Fatal(err)
	}
	sent := time.Now()
	s.key(Key{Code: keyVolumeUp})
	if got := *s.State().Volume; got != 28 {
		t.Errorf("the volume is %d, want 28 at once", got)
	}
	for level := 26; level <= 28; level++ {
		c.expect("a level on the way", setVolume(level, 100, false))
	}
	if d := time.Since(sent); d < 50*time.Millisecond {
		t.Errorf("said after %v, want the delay", d)
	}
	s.key(Key{Code: keyVolumeDown})
	c.expect("the volume after a step down", setVolume(25, 100, false))
}

func TestNameAndMACAreTheCertificates(t *testing.T) {
	s := start(t)
	if s.Name() != DefaultName || s.MAC() != DefaultMAC {
		t.Fatalf("name %q mac %q, want the defaults", s.Name(), s.MAC())
	}
}

// forget_client closes every remote connection past TLS: one set up, one not set up yet (no
// set_active), and a silent one; the pairing port's connections stay open.
func TestForgettingAClientClosesEveryRemoteItHas(t *testing.T) {
	s := start(t)
	cert := clientCert(t)
	pair(t, s, cert)
	set := func(js string) {
		t.Helper()
		var changes map[string]json.RawMessage
		if err := json.Unmarshal([]byte(js), &changes); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(changes); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"silent": ["api"]}`)
	silent, err := dial(t, s.APIPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the silent remote admitted", func() bool { return s.State().Admitted == 1 })
	set(`{"silent": []}`)
	half, err := dial(t, s.APIPort(), cert)
	if err != nil {
		t.Fatal(err)
	}
	half.expect("configure", golden(t, "tv-configure")) // and no set_active from it
	whole := connect(t, s, cert)
	waitFor(t, "three remotes admitted", func() bool { return s.State().Admitted == 3 })
	pairing := configured(t, s, clientCert(t))

	set(`{"forget_client": true}`)
	for _, c := range []struct {
		what string
		c    *client
	}{{"the silent remote", silent}, {"the remote not set up", half}, {"the remote set up", whole}} {
		for {
			_, err := c.c.read()
			if err != nil {
				closedByPeer(t, c.what, err)
				break
			}
		}
	}
	pairing.c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var ne net.Error
	if _, err := pairing.read(); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("the pairing connection: %v, want it still open", err)
	}
	waitFor(t, "no remotes admitted", func() bool { return s.State().Admitted == 0 })
	if c, err := dial(t, s.APIPort(), cert); err == nil {
		if _, err := c.read(); err == nil {
			t.Fatal("a forgotten client got back in")
		}
	}
}
