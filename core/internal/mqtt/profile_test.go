package mqtt

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func testProfile(t *testing.T, broker string, opts map[string]any) (Profile, error) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "mqtt.json")
	p := map[string]any{"broker": broker, "username": "owner", "password": "do-not-print", "export": []Export{}}
	for k, v := range opts {
		p[k] = v
	}
	d, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, d, 0600); err != nil {
		t.Fatal(err)
	}
	return Read(file)
}

func TestPrivateBrokerRequiresOwnerOptInAndAHomeEndpoint(t *testing.T) {
	sandbox(t)
	for _, host := range []string{"127.0.0.1", "[::1]", "[fd00::1]", "[fe80::2]", "kitchen.local", "MQTT.LOCAL.", "10.0.0.1", "169.254.8.8"} {
		raw := "mqtt://" + host + ":1883"
		if _, err := testProfile(t, raw, nil); err == nil {
			t.Errorf("automatic downgrade for %s", host)
		}
		if _, err := testProfile(t, raw, map[string]any{"plaintext": true}); err != nil {
			t.Errorf("owner opted in to %s: %v", host, err)
		}
	}
	for _, raw := range []string{"mqtt://broker.local.example:1883", "mqtt://badlocal:1883", "mqtt://192.0.2.9:1883", "mqtt://[ff02::1]:1883", "mqtt://.local:1883", "mqtt://foo..local:1883", "mqtts://broker.local:8883"} {
		if _, err := testProfile(t, raw, map[string]any{"plaintext": true}); err == nil {
			t.Error("accepted", raw)
		}
	}
}

func TestBrokerFileTrustsOnlyTheChosenCertificate(t *testing.T) {
	sandbox(t)
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	leaf := srv.Certificate()
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := testProfile(t, "mqtts://127.0.0.1:8883", map[string]any{"ca_file": file})
	if err != nil || p.TLS == nil || p.TLS.RootCAs == nil || p.TLS.InsecureSkipVerify {
		t.Fatal("didn't load private CA without bypassing TLS", err)
	}
	opts := x509.VerifyOptions{Roots: p.TLS.RootCAs, DNSName: "127.0.0.1"}
	if _, err := leaf.Verify(opts); err != nil {
		t.Fatal(err)
	}
	opts.DNSName = "wrong.example"
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("hostname not checked")
	}
	if err := os.WriteFile(file, []byte("no certificates"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"mqtts://example.test:8883", "mqtt://127.0.0.1:1883"} {
		if _, err := testProfile(t, endpoint, map[string]any{"ca_file": file, "plaintext": endpoint[4] == ':'}); err == nil {
			t.Fatal("accepted invalid TLS trust", endpoint)
		}
	}
}

func TestCheckTheResolvedBrokerOnEveryConnection(t *testing.T) {
	sandbox(t)
	// Same host label, different DNS answers. Never use the name check
	// alone, or resolve a second time after checking the result.
	for _, addr := range []string{"127.0.0.1:1883", "[fd00::2]:1883", "[::ffff:192.0.2.4]:1883", "192.0.2.7:1883", "broker.local:1883", "[::]:1883"} {
		host, err := netip.ParseAddrPort(addr)
		allowed := err == nil && (host.Addr().IsLoopback() || host.Addr().IsPrivate() || host.Addr().IsLinkLocalUnicast())
		if err := privateEndpoint(context.Background(), "tcp", addr, nil); (err == nil) != allowed {
			t.Errorf("dial accepted=%v; want %v", err == nil, allowed)
		}
	}
}
