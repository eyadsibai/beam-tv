package remotev2

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// Ask gives the TV's name, MAC address and key, and Check has a say before anything goes out: neither
// shows the TV this machine's certificate, whichever TLS it speaks.
func TestTheTVIsAskedBeforeItSeesACertificate(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		s := startSim(t, atvremote.Options{Name: "Den TV", MAC: "02:00:00:00:00:41", MaxTLS: version})
		for _, port := range []int{s.APIPort(), s.PairPort()} {
			p, err := Ask(ctx(t), addr(s, port), time.Second)
			if err != nil || p.Name != "Den TV" || p.MAC != "02:00:00:00:00:41" || p.Key != peerOf([]*x509.Certificate{s.Certificate()}).Key {
				t.Errorf("TLS %x: %+v, %v", version, p, err)
			}
		}
		no := errors.New("another TV")
		c := newClient(t)
		var asked Peer
		c.Check = func(p Peer) error { asked = p; return no }
		if _, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil); !errors.Is(err, no) || errors.Is(err, ErrNotPaired) || asked.Name != "Den TV" {
			t.Errorf("TLS %x: %v, asked about %+v", version, err, asked)
		}
		if st := s.State(); st.Shown != 0 || st.Refused != 0 {
			t.Errorf("TLS %x: the TV was shown %d certificates", version, st.Shown)
		}
		c.Check = func(Peer) error { return nil }
		pairWith(t, s, c)
		r, err := c.Connect(ctx(t), addr(s, s.APIPort()), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
		if st := s.State(); st.Shown != 2 {
			t.Errorf("TLS %x: the TV was shown %d certificates, pairing and connecting", version, st.Shown)
		}
	}
}

// The key stays the same when the certificate is renewed for it, and a TV that has only a copy of the
// certificate can't say it has the key.
func TestTheKeyIsWhatCounts(t *testing.T) {
	s := startSim(t, atvremote.Options{})
	p, err := Ask(ctx(t), addr(s, s.APIPort()), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	twin := startSim(t, atvremote.Options{})
	other, err := Ask(ctx(t), addr(twin, twin.APIPort()), time.Second)
	if err != nil || other.Key == p.Key || other.MAC != p.MAC {
		t.Errorf("the twin is %+v, %v", other, err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		renewed := startSim(t, atvremote.Options{Key: key, Name: "renewed", MaxTLS: version})
		was := startSim(t, atvremote.Options{Key: key})
		a, err1 := Ask(ctx(t), addr(renewed, renewed.APIPort()), time.Second)
		b, err2 := Ask(ctx(t), addr(was, was.APIPort()), time.Second)
		if err1 != nil || err2 != nil || a.Key != b.Key || a.Name == b.Name {
			t.Errorf("%+v, %v; %+v, %v", a, err1, b, err2)
		}

		// The certificate of s, without its key
		copied := tls.Certificate{Certificate: [][]byte{s.Certificate().Raw}, PrivateKey: key}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		shown := make(chan bool, 1)
		go func() {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			srv := tls.Server(conn, &tls.Config{ClientAuth: tls.RequireAnyClientCert, MaxVersion: version,
				GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &copied, nil }})
			srv.Handshake()
			shown <- len(srv.ConnectionState().PeerCertificates) > 0
		}()
		got, err := Ask(ctx(t), l.Addr().String(), time.Second)
		if err == nil || got != (Peer{}) || <-shown {
			t.Errorf("TLS %x: a copied certificate was taken for %+v, %v", version, got, err)
		}
		l.Close()
	}
}

func TestUnreached(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := l.Addr().String()
	l.Close()
	if _, err := Ask(ctx(t), a, time.Second); !Unreached(err) {
		t.Errorf("a port that refuses: %v", err)
	}
	soon, cancel := context.WithTimeout(ctx(t), 200*time.Millisecond)
	defer cancel()
	if _, err := Ask(soon, stall(t), time.Second); err == nil || Unreached(err) {
		t.Errorf("a TV that says nothing: %v", err)
	}
	if Unreached(nil) {
		t.Error("no error")
	}
}
