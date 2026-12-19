package remotev2

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"strings"
	"time"
)

// ErrNotPaired is a client with no usable identity (no certificate, or one without its
// key), or one the TV no longer knows: pair first.
var ErrNotPaired = errors.New("not paired")

// MakeIdentity makes a client identity as androidtvremote2's generate_selfsigned_cert
// does: an RSA 2048 key, and a self-signed certificate for name (its CN and its DNS
// name) with basic constraints CA and path length 0, serial 1000, valid for ten years
// from now, signed with SHA-256. The key is PKCS#1 ("RSA PRIVATE KEY", the library's
// TraditionalOpenSSL), so the Python androidtv reads these files and this package reads
// its.
func MakeIdentity(name string) (certPEM, keyPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	san, err := dnsNameExtension(name)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	subject := pkix.Name{CommonName: name}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1000),
		Subject:      subject,
		Issuer:       subject,
		NotBefore:    now,
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		// BasicConstraints(ca=True, path_length=0), not critical, then the DNS name, as the
		// library writes them (Go's own basic constraints would be critical, and come after)
		ExtraExtensions:    []pkix.Extension{basicConstraints, san},
		SignatureAlgorithm: x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, nil
}

// basicConstraints is the extension BasicConstraints(ca=True, path_length=0), not
// critical: SEQUENCE { BOOLEAN TRUE, INTEGER 0 }.
var basicConstraints = pkix.Extension{
	Id:    asn1.ObjectIdentifier{2, 5, 29, 19},
	Value: []byte{0x30, 0x06, 0x01, 0x01, 0xff, 0x02, 0x01, 0x00},
}

// dnsNameExtension is SubjectAlternativeName with one DNS name, not critical.
func dnsNameExtension(name string) (pkix.Extension, error) {
	v, err := asn1.Marshal([]asn1.RawValue{{Tag: 2, Class: asn1.ClassContextSpecific, Bytes: []byte(name)}})
	return pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: v}, err
}

// LoadIdentity reads the client's certificate and key. Missing, or not a pair this client
// can use (a certificate without its key, say), is ErrNotPaired.
func LoadIdentity(certFile, keyFile string) (tls.Certificate, error) {
	id, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return tls.Certificate{}, ErrNotPaired
	}
	if _, ok := id.PrivateKey.(*rsa.PrivateKey); !ok {
		return tls.Certificate{}, ErrNotPaired // the pairing secret is made from an RSA key
	}
	return id, nil
}

// EnsureIdentity makes the client's identity unless there's one it can use (LoadIdentity),
// as androidtvremote2's async_generate_cert_if_missing makes one when a file is missing;
// made says whether it did. A pair that's there but can't be used (half written, or a
// certificate without its key) is made again too, where the library would fail on it: a
// TV knows neither half of it, so nothing's lost. A file that can't be read for another
// reason (too many open files, an I/O error, no permission) is that error, and nothing
// is made: a passing fault mustn't replace the identity every paired TV knows. write
// keeps each file (private to this user: config.WritePrivate). The old certificate goes
// first, then the key is written, then the certificate: a certificate is never there
// with a key it wasn't made with. Callers that may run at once hold a lock around it.
func EnsureIdentity(certFile, keyFile, name string, write func(path string, data []byte) error) (made bool, err error) {
	usable, err := identityUsable(certFile, keyFile)
	if err != nil || usable {
		return false, err
	}
	certPEM, keyPEM, err := MakeIdentity(name)
	if err != nil {
		return false, err
	}
	if err := os.Remove(certFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := write(keyFile, keyPEM); err != nil {
		return false, err
	}
	if err := write(certFile, certPEM); err != nil {
		return false, err
	}
	return true, nil
}

// identityUsable says whether the identity in these files can be used (LoadIdentity
// would take it): false, with no error, when a file is missing or the pair isn't one
// this client can use; an error when a file is there but can't be read.
func identityUsable(certFile, keyFile string) (bool, error) {
	var data [2][]byte
	for i, f := range []string{certFile, keyFile} {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		data[i] = b
	}
	id, err := tls.X509KeyPair(data[0], data[1])
	if err != nil {
		return false, nil
	}
	_, isRSA := id.PrivateKey.(*rsa.PrivateKey)
	return isRSA, nil
}

// The subject's common name (2.5.4.3), and dnQualifier (2.5.4.46), where some TVs put
// their name.
var (
	oidCommonName  = asn1.ObjectIdentifier{2, 5, 4, 3}
	oidDNQualifier = asn1.ObjectIdentifier{2, 5, 4, 46}
)

// firstAttr is the subject's first attribute of type oid, as cryptography's
// get_attributes_for_oid(oid)[0] (Go's Subject.CommonName would be the last).
func firstAttr(cert *x509.Certificate, oid asn1.ObjectIdentifier) string {
	for _, a := range cert.Subject.Names {
		if a.Type.Equal(oid) {
			if s, ok := a.Value.(string); ok {
				return s
			}
			return ""
		}
	}
	return ""
}

// NameAndMAC reads a TV's name and MAC address from its certificate, as androidtvremote2's
// _parse_name_and_mac:
//
//	NVIDIA SHIELD: CN=atvremote/darcy/darcy/SHIELD Android TV/XX:XX:XX:XX:XX:XX
//	Nexus Player:  dnQualifier=fugu/fugu/Nexus Player, CN=atvremote/XX:XX:XX:XX:XX:XX
//
// The name is the dnQualifier's last part, else the CN's second-to-last, else the whole
// CN; the MAC is the CN's last part. Either can be "" on a certificate that has neither.
func NameAndMAC(cert *x509.Certificate) (name, mac string) {
	cn, dnq := firstAttr(cert, oidCommonName), firstAttr(cert, oidDNQualifier)
	cnParts := strings.Split(cn, "/")
	switch {
	case dnq != "":
		parts := strings.Split(dnq, "/")
		name = parts[len(parts)-1]
	case len(cnParts) > 1:
		name = cnParts[len(cnParts)-2]
	default:
		name = cn
	}
	return name, cnParts[len(cnParts)-1]
}

// publicNumbers is an RSA key's modulus and exponent as big-endian bytes with no leading
// zero, as the library's _int_to_bytes makes them.
func publicNumbers(k *rsa.PublicKey) (n, e []byte) {
	return k.N.Bytes(), big.NewInt(int64(k.E)).Bytes()
}
