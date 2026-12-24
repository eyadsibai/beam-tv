package remotev2

import (
	"context"
	"crypto/tls"
	"errors"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// cipherSuites are the TLS 1.2 suites this client offers: those of OpenSSL's defaults (what
// androidtvremote2's ssl.SSLContext(PROTOCOL_TLS_CLIENT) offers) that Go has. ECDHE with
// GCM or ChaCha20-Poly1305, and ECDHE with AES-CBC and SHA-256; no RSA key exchange and no
// SHA-1, which OpenSSL's defaults leave out too. (OpenSSL's DHE suites and its CBC
// SHA-384 ones Go hasn't got.) TLS 1.3's suites aren't configurable, nor need to be.
var cipherSuites = []uint16{
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256,
}

// tlsConfig is androidtvremote2's TLS context: TLS 1.2 or 1.3, the TV's certificate not
// checked (CERT_NONE, no host name check: it's self-signed), and the client's identity
// sent whatever the TV asks for. (With Certificates, Go sends a certificate only when it
// was issued by one of the CAs the TV's request names, and a self-signed one never is;
// OpenSSL sends it regardless, and so must this.)
//
// Check is asked first: the client's certificate goes out only once it, and the TV's proof that it has
// its certificate's key, are fine.
func (c *Client) tlsConfig() *tls.Config {
	id := c.Identity
	return &tls.Config{
		VerifyConnection: func(cs tls.ConnectionState) error {
			if c.Check == nil {
				return nil
			}
			return c.Check(peerOf(cs.PeerCertificates))
		},
		MinVersion:         tls.VersionTLS12,
		CipherSuites:       cipherSuites,
		InsecureSkipVerify: true, //nolint:gosec // TVs' certificates are self-signed, and the library doesn't check them
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &id, nil
		},
	}
}

// dial opens a TLS connection to addr (host:port) with the client's certificate. When ctx
// has no deadline, the connection and its handshake get StepTimeout.
func (c *Client) dial(ctx context.Context, addr string) (*tls.Conn, error) {
	return c.dialWith(ctx, addr, c.tlsConfig())
}

func (c *Client) dialWith(ctx context.Context, addr string, cfg *tls.Config) (*tls.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.stepTimeout())
		defer cancel()
	}
	conn, err := netdial.Dialer{Timeout: c.DialWait}.DialTLS(ctx, "tcp", addr, cfg)
	if err != nil {
		return nil, err
	}
	tc, ok := conn.(*tls.Conn)
	if !ok {
		conn.Close()
		return nil, errors.New("not a TLS connection")
	}
	return tc, nil
}
