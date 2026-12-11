package lgtv

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A WebSocket client, as much of RFC 6455 as the TV needs: the handshake over TCP or TLS
// (the TV's certificate is self-signed, so it isn't checked), text frames out, text frames
// in (fragmented or not), ping, pong and close. No extensions are offered.

// wsConn is one WebSocket connection. Send may be called from any goroutine; Recv from
// one at a time.
type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	// closeCode is the code of the close frame the other end sent (0: none came)
	closeCode int
	closed    bool
}

// errHandshake is a handshake the other end answered with something else than 101.
type errHandshake struct{ status string }

func (e errHandshake) Error() string { return "server rejected WebSocket connection: HTTP " + e.status }

// tlsConfig is for the TV: no certificate check, and the TLS 1.2 cipher suites OpenSSL
// takes by default (Go leaves out RSA key exchange unless asked; older TVs need it).
func tlsConfig(host string) *tls.Config {
	var suites []uint16
	for _, s := range tls.CipherSuites() {
		suites = append(suites, s.ID)
	}
	cfg := &tls.Config{InsecureSkipVerify: true, CipherSuites: suites} //nolint:gosec // TVs' certificates are self-signed
	if net.ParseIP(host) == nil {
		cfg.ServerName = host
	}
	return cfg
}

// wsDial opens a WebSocket at rawURL (ws:// or wss://), all within ctx.
func wsDial(ctx context.Context, rawURL string) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = map[string]string{"ws": "80", "wss": "443"}[u.Scheme]
	}
	addr := net.JoinHostPort(host, port)
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	conn := raw
	stop := context.AfterFunc(ctx, func() { raw.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	fail := func(err error) (*wsConn, error) {
		raw.Close()
		if ctx.Err() != nil && isTimeout(err) {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if u.Scheme == "wss" {
		tc := tls.Client(raw, tlsConfig(host))
		if err := tc.HandshakeContext(ctx); err != nil {
			return fail(err)
		}
		conn = tc
	}
	keyBytes := make([]byte, 16)
	rand.Read(keyBytes)
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := u.RequestURI()
	hostHeader := u.Host
	req := "GET " + path + " HTTP/1.1\r\nHost: " + hostHeader + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nUser-Agent: beam-core lgtv\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return fail(err)
	}
	br := bufio.NewReaderSize(conn, 64<<10)
	status, err := br.ReadString('\n')
	if err != nil {
		return fail(err)
	}
	parts := strings.SplitN(strings.TrimSpace(status), " ", 3)
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "HTTP/") {
		return fail(fmt.Errorf("did not receive a valid HTTP response"))
	}
	accept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return fail(err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Accept") {
			accept = strings.TrimSpace(v)
		}
	}
	if parts[1] != "101" {
		return fail(errHandshake{strings.Join(parts[1:], " ")})
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if accept != base64.StdEncoding.EncodeToString(sum[:]) {
		return fail(errors.New("invalid Sec-WebSocket-Accept header"))
	}
	conn.SetDeadline(time.Time{})
	return &wsConn{conn: conn, br: br}, nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

const (
	opCont  = 0x0
	opText  = 0x1
	opBin   = 0x2
	opClose = 0x8
	opPing  = 0x9
	opPong  = 0xA
)

func (c *wsConn) writeFrame(op byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed && op != opClose {
		return errClosed
	}
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := make([]byte, 4)
	rand.Read(mask)
	hdr = append(hdr, mask...)
	buf := make([]byte, len(hdr)+n)
	copy(buf, hdr)
	for i := 0; i < n; i++ {
		buf[len(hdr)+i] = payload[i] ^ mask[i%4]
	}
	c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := c.conn.Write(buf)
	return err
}

var errClosed = errors.New("the connection is closed")

// Send sends one text message.
func (c *wsConn) Send(text string) error { return c.writeFrame(opText, []byte(text)) }

// errNormalClose is the end of a connection the other end closed properly (1000 or 1001).
var errNormalClose = errors.New("closed")

// closeError is a close frame with another code.
type closeError struct {
	code   int
	reason string
}

func (e closeError) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("received %d (%s); then sent %d", e.code, e.reason, e.code)
	}
	return fmt.Sprintf("received %d; then sent %d", e.code, e.code)
}

// Recv returns the next text (or binary) message. At the end it returns errNormalClose
// for a proper close, a closeError for another close code, and the read's error when the
// connection just went.
func (c *wsConn) Recv() (string, error) {
	var msg []byte
	for {
		op, fin, payload, err := c.readFrame()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return "", errors.New("no close frame received or sent")
			}
			return "", err
		}
		switch op {
		case opPing:
			c.writeFrame(opPong, payload)
			continue
		case opPong:
			continue
		case opClose:
			code := 1005
			reason := ""
			if len(payload) >= 2 {
				code = int(binary.BigEndian.Uint16(payload))
				reason = string(payload[2:])
			}
			c.closeCode = code
			c.wmu.Lock()
			already := c.closed
			c.closed = true
			c.wmu.Unlock()
			if !already {
				c.writeFrame(opClose, payload[:min(len(payload), 2)])
			}
			if code == 1000 || code == 1001 || code == 1005 {
				return "", errNormalClose
			}
			return "", closeError{code, reason}
		}
		msg = append(msg, payload...)
		if fin {
			return string(msg), nil
		}
	}
}

func (c *wsConn) readFrame() (op byte, fin bool, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.br, h[:]); err != nil {
		return
	}
	fin = h[0]&0x80 != 0
	op = h[0] & 0x0f
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > 256<<20 {
		err = errors.New("message too big")
		return
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(c.br, mask[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(c.br, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return
}

// SendClose starts the closing handshake: a close frame (1000), once.
func (c *wsConn) SendClose() {
	c.wmu.Lock()
	already := c.closed
	c.closed = true
	c.wmu.Unlock()
	if !already {
		c.writeFrame(opClose, []byte{0x03, 0xe8})
	}
}

// Close closes a connection nothing else reads from politely: a close frame, and up to
// wait for the other end's, then the socket.
func (c *wsConn) Close(wait time.Duration) {
	c.SendClose()
	if wait > 0 && c.closeCode == 0 {
		c.conn.SetReadDeadline(time.Now().Add(wait))
		for {
			op, _, _, err := c.readFrame()
			if err != nil || op == opClose {
				break
			}
		}
	}
	c.conn.Close()
}

// Abort drops the connection at once.
func (c *wsConn) Abort() { c.conn.Close() }
