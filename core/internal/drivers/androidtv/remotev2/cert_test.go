package remotev2

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The identity is the one androidtvremote2's generate_selfsigned_cert makes.
func TestTheIdentityIsTheLibrarys(t *testing.T) {
	certPEM, keyPEM, err := MakeIdentity("Beam")
	if err != nil {
		t.Fatal(err)
	}
	kb, rest := pem.Decode(keyPEM)
	if kb == nil || kb.Type != "RSA PRIVATE KEY" || len(rest) != 0 || len(kb.Headers) != 0 {
		t.Fatalf("the key isn't one unencrypted PKCS#1 PEM block: %v", kb)
	}
	key, err := x509.ParsePKCS1PrivateKey(kb.Bytes)
	if err != nil || key.N.BitLen() != 2048 || key.E != 65537 {
		t.Fatalf("key: %v", err)
	}
	cb, rest := pem.Decode(certPEM)
	if cb == nil || cb.Type != "CERTIFICATE" || len(rest) != 0 {
		t.Fatal("the certificate isn't one PEM block")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if cert.Subject.String() != "CN=Beam" || cert.Issuer.String() != "CN=Beam" {
		t.Errorf("subject %q issuer %q", cert.Subject, cert.Issuer)
	}
	if len(cert.DNSNames) != 1 || cert.DNSNames[0] != "Beam" {
		t.Errorf("SAN %v", cert.DNSNames)
	}
	if !cert.BasicConstraintsValid || !cert.IsCA || cert.MaxPathLen != 0 || !cert.MaxPathLenZero {
		t.Errorf("basic constraints: ca %v path %d", cert.IsCA, cert.MaxPathLen)
	}
	// the library's two extensions, in its order, neither critical
	var exts []string
	for _, e := range cert.Extensions {
		exts = append(exts, fmt.Sprintf("%v critical=%v", e.Id, e.Critical))
	}
	if got := strings.Join(exts, ", "); got != "2.5.29.19 critical=false, 2.5.29.17 critical=false" {
		t.Errorf("extensions: %s", got)
	}
	if cert.SerialNumber.Int64() != 1000 || cert.SignatureAlgorithm != x509.SHA256WithRSA {
		t.Errorf("serial %v alg %v", cert.SerialNumber, cert.SignatureAlgorithm)
	}
	if d := cert.NotAfter.Sub(cert.NotBefore); d != 3650*24*time.Hour {
		t.Errorf("valid for %v", d)
	}
	if time.Since(cert.NotBefore) > time.Minute || time.Since(cert.NotBefore) < 0 {
		t.Errorf("not before %v", cert.NotBefore)
	}
	if cert.KeyUsage != 0 || len(cert.ExtKeyUsage) != 0 {
		t.Errorf("key usage %v %v: the library sets none", cert.KeyUsage, cert.ExtKeyUsage)
	}
	if pub := cert.PublicKey.(*rsa.PublicKey); pub.N.Cmp(key.N) != 0 {
		t.Error("the certificate isn't the key's")
	}
}

func TestEnsureIdentity(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "keys", "c.pem"), filepath.Join(dir, "keys", "k.pem")
	var order []string
	write := func(p string, b []byte) error {
		order = append(order, filepath.Base(p))
		return config.WritePrivate(p, b)
	}
	made, err := EnsureIdentity(certFile, keyFile, "Beam", write)
	if err != nil || !made {
		t.Fatalf("made %v: %v", made, err)
	}
	if len(order) != 2 || order[0] != "k.pem" || order[1] != "c.pem" {
		t.Fatalf("written %v: the key goes first", order)
	}
	for _, f := range []string{certFile, keyFile} {
		if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, st.Mode(), err)
		}
	}
	id, err := LoadIdentity(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}

	// both there: kept
	order = nil
	if made, err := EnsureIdentity(certFile, keyFile, "Beam", write); err != nil || made || len(order) != 0 {
		t.Fatalf("both there: made %v %v %v", made, order, err)
	}
	// one gone (the key): both made again, as the library does
	os.Remove(keyFile)
	if _, err := LoadIdentity(certFile, keyFile); !errors.Is(err, ErrNotPaired) {
		t.Errorf("a certificate without its key: %v", err)
	}
	if made, err := EnsureIdentity(certFile, keyFile, "Beam", write); err != nil || !made {
		t.Fatalf("the key gone: made %v %v", made, err)
	}
	id2, err := LoadIdentity(certFile, keyFile)
	if err != nil || string(id2.Certificate[0]) == string(id.Certificate[0]) {
		t.Fatalf("a new identity: %v", err)
	}

	// a pair that's there but can't be used (a key that isn't the certificate's): made again
	_, otherKey, _ := MakeIdentity("Beam")
	config.WritePrivate(keyFile, otherKey)
	if made, err := EnsureIdentity(certFile, keyFile, "Beam", write); err != nil || !made {
		t.Fatalf("a mismatched pair: made %v %v", made, err)
	}
	if _, err := LoadIdentity(certFile, keyFile); err != nil {
		t.Fatalf("after: %v", err)
	}
	// a stale certificate, and the new key can't be written: the old certificate is gone,
	// not left beside a key it wasn't made with
	os.Remove(keyFile)
	if _, err := EnsureIdentity(certFile, keyFile, "Beam", func(p string, b []byte) error {
		if filepath.Base(p) == "k.pem" {
			return errors.New("disk full")
		}
		return write(p, b)
	}); err == nil {
		t.Fatal("a failed write")
	}
	if _, err := os.Stat(certFile); err == nil {
		t.Fatal("the stale certificate is still there")
	}

	// a write that fails: no certificate without its key
	os.Remove(certFile)
	os.Remove(keyFile)
	failing := func(p string, b []byte) error {
		if filepath.Base(p) == "k.pem" {
			return errors.New("disk full")
		}
		return write(p, b)
	}
	if _, err := EnsureIdentity(certFile, keyFile, "Beam", failing); err == nil {
		t.Fatal("a failed write")
	}
	if _, err := os.Stat(certFile); err == nil {
		t.Fatal("a certificate was written without its key")
	}
}

func TestLoadIdentityRefusesWhatItCantUse(t *testing.T) {
	dir := t.TempDir()
	c1, k1, _ := MakeIdentity("Beam")
	c2, _, _ := MakeIdentity("Beam")
	w := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, b, 0o600)
		return p
	}
	for name, files := range map[string][2]string{
		"nothing":                   {filepath.Join(dir, "no-cert"), filepath.Join(dir, "no-key")},
		"another identity's key":    {w("c2", c2), w("k1", k1)},
		"garbage":                   {w("g1", []byte("x")), w("g2", []byte("y"))},
		"the key where the cert is": {w("k1b", k1), w("c1b", c1)},
	} {
		if _, err := LoadIdentity(files[0], files[1]); !errors.Is(err, ErrNotPaired) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := LoadIdentity(w("c1c", c1), w("k1c", k1)); err != nil {
		t.Errorf("a good pair: %v", err)
	}
}

func certWith(t *testing.T, subject pkix.Name) *x509.Certificate {
	t.Helper()
	key, _ := rsa.GenerateKey(rand.Reader, 1024)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: subject, NotBefore: time.Now(),
		NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The name and MAC address are read from a TV's certificate as _parse_name_and_mac reads them.
func TestNameAndMAC(t *testing.T) {
	dnq := func(v string) pkix.AttributeTypeAndValue {
		return pkix.AttributeTypeAndValue{Type: oidDNQualifier, Value: v}
	}
	cn := func(v string) pkix.AttributeTypeAndValue {
		return pkix.AttributeTypeAndValue{Type: oidCommonName, Value: v}
	}
	for _, tc := range []struct {
		name    string
		subject pkix.Name
		tv, mac string
	}{
		{"SHIELD", pkix.Name{CommonName: "atvremote/darcy/darcy/SHIELD Android TV/00:04:4B:00:00:01"},
			"SHIELD Android TV", "00:04:4B:00:00:01"},
		{"Nexus Player", pkix.Name{CommonName: "atvremote/00:1A:11:00:00:02",
			ExtraNames: []pkix.AttributeTypeAndValue{dnq("fugu/fugu/Nexus Player")}}, "Nexus Player", "00:1A:11:00:00:02"},
		{"a bare CN", pkix.Name{CommonName: "Living Room"}, "Living Room", "Living Room"},
		{"no subject", pkix.Name{}, "", ""},
		{"the first CN, not the last", pkix.Name{ExtraNames: []pkix.AttributeTypeAndValue{
			cn("atvremote/First/AA:AA:AA:AA:AA:AA"), cn("atvremote/Second/BB:BB:BB:BB:BB:BB")}},
			"First", "AA:AA:AA:AA:AA:AA"},
		{"the first dnQualifier", pkix.Name{CommonName: "x/MAC", ExtraNames: []pkix.AttributeTypeAndValue{
			dnq("a/One"), dnq("b/Two")}}, "One", "MAC"},
	} {
		name, mac := NameAndMAC(certWith(t, tc.subject))
		if name != tc.tv || mac != tc.mac {
			t.Errorf("%s: %q %q, want %q %q", tc.name, name, mac, tc.tv, tc.mac)
		}
	}
}
