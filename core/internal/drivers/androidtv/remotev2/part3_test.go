package remotev2

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// A file that's there but can't be read isn't a missing one: the identity every paired TV
// knows stays as it is.
func TestEnsureIdentityKeepsWhatItCantRead(t *testing.T) {
	write := func(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }
	certPEM, keyPEM, _ := MakeIdentity("Beam")
	for _, unreadable := range []string{"c.pem", "k.pem"} {
		dir := t.TempDir()
		cert, key := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
		write(cert, certPEM)
		write(key, keyPEM)
		os.Remove(filepath.Join(dir, unreadable)) // a folder there: reading it is EISDIR
		os.Mkdir(filepath.Join(dir, unreadable), 0o700)
		wrote := false
		made, err := EnsureIdentity(cert, key, "Beam", func(string, []byte) error { wrote = true; return nil })
		if err == nil || made || wrote {
			t.Errorf("%s unreadable: made %v, wrote %v, %v", unreadable, made, wrote, err)
		}
		if _, err := os.Stat(cert); err != nil {
			t.Errorf("%s unreadable: the certificate went: %v", unreadable, err)
		}
	}
}

// A pair that isn't RSA can't sign a pairing's secret: made again.
func TestEnsureIdentityReplacesAKeyThatIsntRSA(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(k)
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600)
	made, err := EnsureIdentity(cert, key, "Beam", func(p string, b []byte) error { return os.WriteFile(p, b, 0o600) })
	if !made || err != nil {
		t.Errorf("made %v %v", made, err)
	}
}

// answer listens on loopback and gives each connection to f.
func answer(t *testing.T, f func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f(c)
		}
	}()
	return l.Addr().String()
}

// Any TLS error before the remote starts is "not paired", as in the library; the
// network's errors aren't.
func TestConnectErrors(t *testing.T) {
	c := newClient(t)
	server := func(conn net.Conn) *tls.Conn {
		s := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{c.Identity}})
		s.Handshake()
		return s
	}
	for name, tc := range map[string]struct {
		tv     func(net.Conn)
		paired bool // the error isn't ErrNotPaired
	}{
		"not TLS": {func(conn net.Conn) { conn.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n")); conn.Close() }, false},
		"a broken record once connected": {func(conn net.Conn) {
			server(conn)
			conn.Write([]byte{23, 3, 3, 0, 32})
			conn.Write(make([]byte, 32))
		}, false},
		"closed in the handshake": {func(conn net.Conn) { conn.Close() }, true},
		"closed once connected":   {func(conn net.Conn) { server(conn).Close() }, true},
	} {
		_, err := c.Connect(ctx(t), answer(t, tc.tv), nil)
		if err == nil || errors.Is(err, ErrNotPaired) == tc.paired {
			t.Errorf("%s: %v", name, err)
		}
	}
	if tlsError(nil) {
		t.Error("no error is TLS's")
	}
}

func TestPeer(t *testing.T) {
	s := startSim(t, atvremote.Options{Name: "Den TV", MAC: "02:00:00:00:00:41"})
	c := newClient(t)
	pairWith(t, s, c)
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if p := r.Peer(); p.Name != "Den TV" || p.MAC != "02:00:00:00:00:41" || p.Key != peerOf([]*x509.Certificate{s.Certificate()}).Key {
		t.Errorf("peer %+v", p)
	}
	a, b := net.Pipe()
	defer b.Close()
	if p := (&Remote{conn: a}).Peer(); p != (Peer{}) {
		t.Errorf("a connection that isn't TLS: %+v", p)
	}
}

// A pairing step with no answer in time is told apart from a pairing the TV closed.
func TestAPairingWithNoAnswer(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	set(t, s, map[string]any{"silent": []string{"pair"}})
	c := newClient(t)
	c.StepTimeout = 200 * time.Millisecond
	_, err := c.StartPairing(ctx(t), addr(s, s.PairPort()))
	if !errors.Is(err, ErrNoResponse) || !errors.Is(err, ErrPairingClosed) {
		t.Errorf("%v", err)
	}
	set(t, s, map[string]any{"silent": []string{}, "close_pairing": true})
	p, err := c.StartPairing(ctx(t), addr(s, s.PairPort()))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Finish(ctx(t), s.State().Code); errors.Is(err, ErrNoResponse) || !errors.Is(err, ErrPairingClosed) {
		t.Errorf("closed: %v", err)
	}
}

// refuse_keys: the simulated TV reports a key as refused, and the key does nothing.
func TestARefusedKey(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	c := newClient(t)
	pairWith(t, s, c)
	set(t, s, map[string]any{"refuse_keys": true})
	got := make(chan Event, 8)
	r, err := c.Connect(ctx(t), addr(s, s.APIPort()), func(e Event) {
		if e.Kind == EventError {
			got <- e
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.SendKey(KeyPower, Short)
	select {
	case e := <-got:
		if strings.Join(e.Refused, ",") != "remote_key_inject" || e.RefusedLink() {
			t.Errorf("event %+v", e)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no event")
	}
	if st := s.State(); st.Power != "on" || len(st.Keys) != 1 {
		t.Errorf("power %s, keys %v", st.Power, st.Keys)
	}
}
