package atvremote

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"math/big"
	"time"
)

var oidDNQualifier = asn1.ObjectIdentifier{2, 5, 4, 46}

// serverCert makes the TV's certificate. A TV says its name and MAC address in the
// certificate's subject, which is how a client learns them before pairing
// (androidtvremote2's _parse_name_and_mac):
//
//	"nexus":  dnQualifier=sim/sim/<name>, CN=atvremote/<mac>  (the name from dnQualifier)
//	"shield": CN=atvremote/sim/sim/<name>/<mac>              (the name from CN, no dnQualifier)
//
// key is the TV's own; nil makes a new one.
func serverCert(style, name, mac string, key *rsa.PrivateKey) (tls.Certificate, error) {
	if key == nil {
		var err error
		if key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			return tls.Certificate{}, err
		}
	}
	subject := pkix.Name{CommonName: "atvremote/" + mac}
	switch style {
	case "", "nexus":
		subject.ExtraNames = []pkix.AttributeTypeAndValue{{Type: oidDNQualifier, Value: "sim/sim/" + name}}
	case "shield":
		subject.CommonName = "atvremote/sim/sim/" + name + "/" + mac
	default:
		return tls.Certificate{}, fmt.Errorf("no certificate style %q (nexus or shield)", style)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      subject,
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// rsaKey is a certificate's RSA public key.
func rsaKey(cert *x509.Certificate) (*rsa.PublicKey, error) {
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("the certificate's key isn't RSA")
	}
	return pub, nil
}

// PairingSecret is what both sides of a pairing work out from the code the TV shows:
// SHA-256 over the client's modulus and exponent, the server's, then the code's last four
// hex digits as two bytes. Each number is big-endian with no leading zero bytes
// (androidtvremote2's _int_to_bytes). The code's first two digits are the secret's first
// byte, which is how a client checks a code before sending anything.
func PairingSecret(client, server *rsa.PublicKey, nonce []byte) []byte {
	h := sha256.New()
	h.Write(client.N.Bytes())
	h.Write(big.NewInt(int64(client.E)).Bytes())
	h.Write(server.N.Bytes())
	h.Write(big.NewInt(int64(server.E)).Bytes())
	h.Write(nonce)
	return h.Sum(nil)
}

// pairingCode is the code a TV shows for nonce: the secret's first byte, then the nonce,
// in upper-case hex, as a TV writes it.
func pairingCode(client, server *rsa.PublicKey, nonce []byte) string {
	return fmt.Sprintf("%02X%X", PairingSecret(client, server, nonce)[0], nonce)
}

// fingerprint tells client certificates apart: what the TV remembers of each it paired.
func fingerprint(der []byte) [32]byte { return sha256.Sum256(der) }
