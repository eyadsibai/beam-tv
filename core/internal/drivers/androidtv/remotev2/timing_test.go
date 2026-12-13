package remotev2

import (
	"crypto/tls"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

func TestTheDefaults(t *testing.T) {
	c := &Client{}
	if c.stepTimeout() != 10*time.Second || c.idleTimeout() != 16*time.Second {
		t.Errorf("step %v idle %v: the library's are 10 s and 16 s", c.stepTimeout(), c.idleTimeout())
	}
	c = &Client{StepTimeout: time.Second, IdleTimeout: -1}
	if c.stepTimeout() != time.Second || c.idleTimeout() != -1 {
		t.Errorf("set: step %v idle %v", c.stepTimeout(), c.idleTimeout())
	}
}

// The TLS context is androidtvremote2's: TLS 1.2 and 1.3, OpenSSL's default TLS 1.2 suites
// that Go has, the TV's certificate unchecked, and the client's sent whatever CAs the TV
// names.
func TestTheTLSConfig(t *testing.T) {
	c := newClient(t)
	cfg := c.tlsConfig()
	if cfg.MinVersion != tls.VersionTLS12 || cfg.MaxVersion != 0 || !cfg.InsecureSkipVerify || len(cfg.Certificates) != 0 {
		t.Errorf("config: min %x max %x skip %v certs %d", cfg.MinVersion, cfg.MaxVersion, cfg.InsecureSkipVerify,
			len(cfg.Certificates))
	}
	want := []uint16{
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256,
	}
	if !slices.Equal(cfg.CipherSuites, want) {
		var names []string
		for _, id := range cfg.CipherSuites {
			names = append(names, tls.CipherSuiteName(id))
		}
		t.Errorf("suites: %v", names)
	}
	got, err := cfg.GetClientCertificate(&tls.CertificateRequestInfo{AcceptableCAs: [][]byte{[]byte("some CA")}})
	if err != nil || got == nil || len(got.Certificate) == 0 || string(got.Certificate[0]) != string(c.Identity.Certificate[0]) {
		t.Errorf("the identity isn't sent when the TV names a CA: %v", err)
	}
}

// Nothing comes and nothing goes: the connection closes as idle.
func TestAnIdleConnectionCloses(t *testing.T) {
	r, _ := pipeRemoteWith(t, 200*time.Millisecond, 5*time.Second, nil)
	select {
	case <-r.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("never went idle")
	}
	if !errors.Is(r.Err(), ErrIdle) {
		t.Fatal(r.Err())
	}
}

// What the TV says, alone, keeps the connection open.
func TestWhatComesKeepsItOpen(t *testing.T) {
	r, v := pipeRemoteWith(t, 300*time.Millisecond, 5*time.Second, nil)
	for end := time.Now().Add(1200 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		v.say(golden(t, "tv-volume"))
	}
	select {
	case <-r.Done():
		t.Fatalf("closed while the TV spoke: %v", r.Err())
	default:
	}
}

// What this side sends, alone, keeps the connection open.
func TestWhatGoesKeepsItOpen(t *testing.T) {
	r, v := pipeRemoteWith(t, 300*time.Millisecond, 5*time.Second, nil)
	go io.Copy(io.Discard, v.c) // the TV reads, and says nothing
	for end := time.Now().Add(1200 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if err := r.SendKey(KeyVolumeUp, Short); err != nil {
			t.Fatalf("closed while keys went: %v", err)
		}
	}
	select {
	case <-r.Done():
		t.Fatalf("closed while keys went: %v", r.Err())
	default:
	}
}

// A TV that stops reading: a write gives up after the write timeout, and ends the
// connection.
func TestAWriteThatCantGoEndsTheConnection(t *testing.T) {
	r, _ := pipeRemoteWith(t, -1, 200*time.Millisecond, nil)
	errc := make(chan error, 1)
	go func() { errc <- r.SendKey(KeyPower, Short) }()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the write never gave up")
	}
	select {
	case <-r.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done never fired after the failed write")
	}
}
