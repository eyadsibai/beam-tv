package remotev2

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"time"
)

// Peer is what a TV's certificate says it is. Anything can say the name and the MAC address of another;
// a connection that's up has shown that the TV has the key.
type Peer struct {
	Name, MAC string // NameAndMAC, "" for what it hasn't
	Key       string // its public key's SHA-256, in hexadecimal; a certificate renewed for the same key has the same
}

func peerOf(certs []*x509.Certificate) Peer {
	if len(certs) == 0 {
		return Peer{}
	}
	sum := sha256.Sum256(certs[0].RawSubjectPublicKeyInfo)
	p := Peer{Key: hex.EncodeToString(sum[:])}
	p.Name, p.MAC = NameAndMAC(certs[0])
	return p
}

// errKept is this machine's certificate kept back.
var errKept = errors.New("no certificate shown")

// Ask is which TV answers at addr, on either of its ports, within wait for the connection and ctx for the
// rest. It has shown that it has its key, for the handshake goes on until it asks for this machine's
// certificate, which it doesn't get.
func Ask(ctx context.Context, addr string, wait time.Duration) (Peer, error) {
	var got Peer
	c := Client{DialWait: wait, Check: func(p Peer) error { got = p; return nil }}
	cfg := c.tlsConfig()
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return nil, errKept }
	conn, err := c.dialWith(ctx, addr, cfg)
	if err == nil { // it asked for none
		conn.Close()
	} else if !errors.Is(err, errKept) {
		return Peer{}, err
	}
	return got, nil
}

// Unreached says whether err is that nothing took the connection, so nothing was said on it.
func Unreached(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}
