package atvremote

import (
	"crypto/rsa"
	"crypto/tls"
	"encoding/json"
	"testing"
)

// Two TVs have a key each, whatever their certificates say. A certificate a client shows is counted,
// also one the TV doesn't know. A reset TV has a new key, and knows nobody.
func TestATVsOwnKey(t *testing.T) {
	s, twin := start(t), start(t)
	key := func(s *Sim) *rsa.PublicKey { return s.Certificate().PublicKey.(*rsa.PublicKey) }
	if s.Certificate().Subject.String() != twin.Certificate().Subject.String() || key(s).Equal(key(twin)) {
		t.Error("the other TV should say the same, and have another key")
	}
	mine, err := Start(Options{Key: s.cert.PrivateKey.(*rsa.PrivateKey), MaxTLS: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mine.Close() })
	if !key(mine).Equal(key(s)) {
		t.Error("the key given isn't the TV's")
	}

	cert, before := clientCert(t), key(s)
	pair(t, s, cert)
	c := connect(t, s, cert)
	if v := c.c.ConnectionState().Version; v != tls.VersionTLS13 {
		t.Errorf("TLS version %x", v)
	}
	if old, err := dial(t, mine.APIPort(), cert); err == nil {
		t.Errorf("a TV that doesn't know it took it, with TLS version %x", old.c.ConnectionState().Version)
	}
	waitFor(t, "the certificates", func() bool { return s.State().Shown == 2 && mine.State().Shown == 1 })
	if err := s.Set(map[string]json.RawMessage{"factory_reset": json.RawMessage("true")}); err != nil {
		t.Fatal(err)
	}
	if key(s).Equal(before) || s.State().Paired != 0 {
		t.Errorf("after the reset: %d clients, the same key: %v", s.State().Paired, key(s).Equal(before))
	}
	pair(t, s, cert) // with the new key
	connect(t, s, cert)
}
