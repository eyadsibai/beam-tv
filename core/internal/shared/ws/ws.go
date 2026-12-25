// Package ws is a WebSocket client, as much of RFC 6455 as a TV needs: the handshake over
// TCP or TLS (a TV's certificate is self-signed, so it isn't checked), text frames out,
// text frames in (fragmented or not), ping, pong and close. No extensions are offered.
package ws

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
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// Conn is one WebSocket connection. Send may be called from any goroutine; Recv from
// one at a time.
type Conn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	// closeCode is the code of the close frame the other end sent (0: none came)
	closeCode int
	closed    bool
}

// RemoteAddr identifies the actual TCP peer of this WebSocket, including
// when the dialled hostname was resolved to a different address.
func (c *Conn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

// NetConn is the connection underneath: TCP, or TLS over it.
func (c *Conn) NetConn() net.Conn { return c.conn }

// HandshakeError is a handshake the other end answered with something else than 101. Only
// the status code is the other end's: its own reason is never kept, as it may repeat what
// the request's link carried (a Samsung TV's token).
type HandshakeError struct{ code int }

func (e HandshakeError) Error() string {
	return "server rejected WebSocket connection: HTTP " + e.Status()
}

// Status is the server's status code and that code's standard text ("503 Service
// Unavailable"), or the code alone when it isn't a standard one.
func (e HandshakeError) Status() string {
	return strings.TrimSpace(strconv.Itoa(e.code) + " " + http.StatusText(e.code))
}

// statusRe is an HTTP status code.
var statusRe = regexp.MustCompile(`^[1-5][0-9][0-9]$`)

// maxMessage is the most a message (or a frame) may be: far more than a TV sends.
const maxMessage = 256 << 20

// TLSConfig is for the TV: no certificate check, and the TLS 1.2 cipher suites OpenSSL
// takes by default: Go's secure ones, and RSA key exchange with AES, which Go leaves out
// unless asked and older TVs need. (Go orders the suites itself, ECDHE first.)
func TLSConfig(host string) *tls.Config {
	var suites []uint16
	for _, s := range tls.CipherSuites() {
		suites = append(suites, s.ID)
	}
	for _, id := range []uint16{tls.TLS_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA, tls.TLS_RSA_WITH_AES_256_CBC_SHA} {
		if !slices.Contains(suites, id) { // older Go lists them among its own
			suites = append(suites, id)
		}
	}
	cfg := &tls.Config{InsecureSkipVerify: true, CipherSuites: suites} //nolint:gosec // TVs' certificates are self-signed
	if net.ParseIP(host) == nil {
		cfg.ServerName = host
	}
	return cfg
}

// Dial opens a WebSocket at rawURL (ws:// or wss://), all within ctx.
func Dial(ctx context.Context, rawURL string) (*Conn, error) { return DialTLS(ctx, rawURL, nil) }

// ErrBadURL is a URL that doesn't parse. The URL itself is never in the error: it may hold
// a token (Samsung's ?token=, a TV's socket path).
var ErrBadURL = errors.New("not a URL a WebSocket can open")

// DialTLS is Dial with wss's TLS settings: cfg, or TLSConfig's when it's nil.
func DialTLS(ctx context.Context, rawURL string, cfg *tls.Config) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, ErrBadURL // never url.Parse's error, which quotes the whole URL
	}
	return DialURL(ctx, u, cfg)
}

// DialURL is DialTLS with the URL already built, so it isn't parsed again (and a host
// url.Parse would refuse, an IPv6 zone, still dials).
func DialURL(ctx context.Context, u *url.URL, cfg *tls.Config) (*Conn, error) {
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = map[string]string{"ws": "80", "wss": "443"}[u.Scheme]
	}
	addr := net.JoinHostPort(host, port)
	raw, err := netdial.Dialer{}.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	conn := raw
	expired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { raw.SetDeadline(time.Unix(1, 0)); close(expired) })
	defer stop()
	fail := func(err error) (*Conn, error) {
		raw.Close()
		if ctx.Err() != nil && IsTimeout(err) {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if u.Scheme == "wss" {
		if cfg == nil {
			cfg = TLSConfig(host)
		}
		tc := tls.Client(raw, cfg)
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
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nUser-Agent: beam\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		return fail(err)
	}
	br := bufio.NewReaderSize(conn, 64<<10)
	status, err := br.ReadString('\n')
	if err != nil {
		return fail(err)
	}
	parts := strings.SplitN(strings.TrimSpace(status), " ", 3)
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "HTTP/") || !statusRe.MatchString(parts[1]) {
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
		code, _ := strconv.Atoi(parts[1])
		return fail(HandshakeError{code})
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if accept != base64.StdEncoding.EncodeToString(sum[:]) {
		return fail(errors.New("invalid Sec-WebSocket-Accept header"))
	}
	if !stop() { // ctx ended meanwhile: its deadline lands first, so the one cleared here stays clear
		<-expired
	}
	conn.SetDeadline(time.Time{})
	return &Conn{conn: conn, br: br}, nil
}

// IsTimeout says whether err is a network timeout.
func IsTimeout(err error) bool {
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

func (c *Conn) writeFrame(op byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed && op != opClose {
		return ErrClosed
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

var ErrClosed = errors.New("the connection is closed")

// Send sends one text message.
func (c *Conn) Send(text string) error { return c.writeFrame(opText, []byte(text)) }

// ErrNormalClose is the end of a connection the other end closed properly (1000 or 1001).
var ErrNormalClose = errors.New("closed")

// CloseError is a close frame with another code.
type CloseError struct {
	code   int
	reason string
}

// Code is the peer's numeric close code, without its supplied reason text.
func (e CloseError) Code() int { return e.code }

func (e CloseError) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("received %d (%s); then sent %d", e.code, e.reason, e.code)
	}
	return fmt.Sprintf("received %d; then sent %d", e.code, e.code)
}

// Recv returns the next text (or binary) message. At the end it returns ErrNormalClose
// for a proper close, a CloseError for another close code, and the read's error when the
// connection just went.
func (c *Conn) Recv() (string, error) { return c.recv(nil) }

// recv is Recv with an optional notification of Pong payloads for a keepalive reader.
func (c *Conn) recv(pong func([]byte)) (string, error) {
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
			if err := c.writeFrame(opPong, payload); err != nil {
				return "", err
			}
			continue
		case opPong:
			if pong != nil {
				pong(payload)
			}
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
				return "", ErrNormalClose
			}
			return "", CloseError{code, reason}
		}
		if len(msg)+len(payload) > maxMessage { // a message in pieces is held to a frame's limit too
			return "", fmt.Errorf("message too big (over %d bytes)", maxMessage)
		}
		msg = append(msg, payload...)
		if fin {
			return string(msg), nil
		}
	}
}

// ErrKeepaliveTimeout means the peer didn't answer a keepalive Ping in time.
var ErrKeepaliveTimeout = errors.New("WebSocket keepalive ping timed out")

// DrainWithKeepalive is the sole reader of a connection whose text messages nobody uses
// (LG's button/pointer socket). It handles incoming control frames and checks that the
// peer answers our own Pings. It closes the transport and joins the keepalive when a
// read or Ping fails, or when the caller closes or aborts the connection.
// A checkpoint requests a fresh Ping after earlier writes. Its result channel must
// have space for one error, so the caller can stop waiting without blocking the reader.
func (c *Conn) DrainWithKeepalive(every, wait time.Duration, checkpoints <-chan chan error) error {
	stop, ended := make(chan struct{}), make(chan error, 1)
	var mu sync.Mutex
	var expected string
	pong := make(chan struct{}, 1)
	go func() {
		timer := time.NewTimer(every)
		defer timer.Stop()
		var payload [16]byte
		rand.Read(payload[:8])
		for seq := uint64(1); ; seq++ {
			var reply chan error
			select {
			case <-stop:
				ended <- nil
				return
			case <-timer.C:
			case request, ok := <-checkpoints:
				if !ok {
					checkpoints = nil
					continue
				}
				reply = request
			}
			binary.BigEndian.PutUint64(payload[8:], seq)
			mu.Lock()
			expected = string(payload[:])
			mu.Unlock()
			start := time.Now()
			err := c.ping(payload[:], pong, stop, wait)
			if reply != nil {
				// ping also returns when the reader stops. That is not an
				// acknowledgement of preceding frames.
				select {
				case <-stop:
					reply <- io.ErrClosedPipe
				default:
					reply <- err
				}
			}
			if err != nil {
				c.Abort() // unblock the sole reader (and writes queued behind a Ping)
				ended <- err
				return
			}
			timer.Reset(max(0, every-time.Since(start)))
		}
	}()
	var readErr error
	for {
		_, readErr = c.recv(func(payload []byte) {
			mu.Lock()
			defer mu.Unlock()
			if expected != "" && string(payload) == expected {
				expected = ""
				pong <- struct{}{}
			}
		})
		if readErr != nil {
			break
		}
	}
	close(stop)
	c.Abort() // a Ping may be waiting to write, so join only after closing the transport
	if pingErr := <-ended; pingErr != nil && !errors.Is(readErr, ErrNormalClose) {
		return pingErr
	}
	return readErr
}

// ping waits for the write and the matching Pong in one bounded interval. Closing the
// transport unblocks a write even when it's waiting behind another writer.
func (c *Conn) ping(payload []byte, pong, stop <-chan struct{}, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	sent := make(chan error, 1)
	go func() { sent <- c.writeFrame(opPing, payload) }()
	select {
	case err := <-sent:
		if err != nil {
			return err
		}
	case <-timer.C:
		c.Abort()
		<-sent
		return ErrKeepaliveTimeout
	case <-stop:
		c.Abort()
		<-sent
		return nil
	}
	select {
	case <-pong:
		return nil
	case <-timer.C:
		return ErrKeepaliveTimeout
	case <-stop:
		return nil
	}
}

func (c *Conn) readFrame() (op byte, fin bool, payload []byte, err error) {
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
	if n > maxMessage {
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
func (c *Conn) SendClose() {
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
func (c *Conn) Close(wait time.Duration) {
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
func (c *Conn) Abort() { c.conn.Close() }
