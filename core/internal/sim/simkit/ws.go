//go:build linux || darwin

package simkit

import (
	"bytes"
	"cmp"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// shared/ws is the client a TV is spoken to with; this is the TV's end. It answers a client
// that gets the protocol wrong as aiohttp's server did: the same status and text for a bad
// handshake, the same close code for a bad frame. It offers no compression.

const (
	opCont  = 0x0
	opText  = 0x1
	opBin   = 0x2
	opClose = 0x8
	opPing  = 0x9
	opPong  = 0xA
)

// maxMessage is the size a message must stay under, unless a simulator says otherwise.
const maxMessage = 4 << 20

// closeWait is how long the other end has to answer a close, unless a Server says otherwise.
const closeWait = 10 * time.Second

// ErrEnded is the end of a WebSocket, however it ended.
var ErrEnded = errors.New("the WebSocket has ended")

// WS is a WebSocket's server end. Recv is for one goroutine, which must end with Finish or
// Drop; Send and Close may be called from any, and never wait: a client that has stopped
// reading holds up nobody else.
type WS struct {
	conn net.Conn
	br   io.Reader
	end  func()
	max  uint64
	wait time.Duration // closeWait, but for a test

	mu      sync.Mutex
	closing bool        // a close has been sent: nothing more is, and what comes is thrown away
	queue   net.Buffers // what's waiting to be written
	queued  int
	writing bool       // somebody is writing it
	written *sync.Cond // writing is over
	dead    bool       // writing failed
}

// Accept makes a request a WebSocket, or answers it with why not and returns nil. max is the
// size a message must stay under (0: 4 MB; less than 0: any).
func (s *Server) Accept(w http.ResponseWriter, r *http.Request, max int) *WS {
	key := r.Header.Get("Sec-WebSocket-Key")
	if why := badHandshake(r, key); why != "" {
		Reply(w, http.StatusBadRequest, "text/plain", why)
		return nil
	}
	conn, br, end, err := s.Hijack(w)
	if err != nil {
		return nil
	}
	ws := &WS{conn: conn, br: br, max: maxMessage, wait: cmp.Or(s.closeWait, closeWait)}
	ws.written = sync.NewCond(&ws.mu)
	ws.end = func() {
		ws.mu.Lock()
		for ws.writing {
			ws.written.Wait()
		}
		ws.mu.Unlock()
		end()
	}
	if max < 0 {
		ws.max = 1 << 62
	} else if max > 0 {
		ws.max = uint64(max)
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: upgrade\r\n"+
		"Sec-WebSocket-Accept: %s\r\nDate: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(sum[:]), time.Now().UTC().Format(http.TimeFormat))
	return ws
}

// badHandshake is what's wrong with a WebSocket request, in aiohttp's words ("": nothing).
func badHandshake(r *http.Request, key string) string {
	said := func(name string) string {
		if v := r.Header.Values(name); v != nil {
			return v[0]
		}
		return "None"
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return "No WebSocket UPGRADE hdr: " + said("Upgrade") + "\n Can \"Upgrade\" only to \"WebSocket\"."
	}
	if !slices.ContainsFunc(strings.Split(strings.Join(r.Header.Values("Connection"), ","), ","),
		func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "upgrade") }) {
		return "No CONNECTION upgrade hdr: " + said("Connection")
	}
	if v := r.Header.Get("Sec-WebSocket-Version"); v != "13" && v != "8" && v != "7" {
		return "Unsupported version: " + v
	}
	if b, ok := DecodeBase64(key); !ok || len(b) != 16 {
		if r.Header.Values("Sec-WebSocket-Key") == nil {
			return "Handshake error: None"
		}
		return "Handshake error: " + py.Repr(key)
	}
	return ""
}

// Send sends one text message, after those before it.
func (ws *WS) Send(text string) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.closing || ws.dead {
		return ErrEnded
	}
	ws.frame(opText, []byte(text))
	return nil
}

// SendJSON sends v (see JSON).
func (ws *WS) SendJSON(v any) error { return ws.Send(JSON(v)) }

// frame writes one frame, unmasked as a server's are (ws.mu held).
func (ws *WS) frame(op byte, payload []byte) {
	hdr := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = binary.BigEndian.AppendUint16(append(hdr, 126), uint16(n))
	default:
		hdr = binary.BigEndian.AppendUint64(append(hdr, 127), uint64(n))
	}
	ws.queue = append(ws.queue, append(hdr, payload...))
	if ws.queued += len(payload); ws.queued > maxQueue {
		ws.dead, ws.queue = true, nil
		ws.conn.Close()
	}
	if !ws.writing {
		ws.writing = true
		go ws.write()
	}
}

// maxQueue is how much waits for a client that isn't reading before it's given up on.
const maxQueue = 64 << 20

// write writes what's queued, until there's no more.
func (ws *WS) write() {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	for len(ws.queue) > 0 && !ws.dead {
		q := ws.queue
		ws.queue, ws.queued = nil, 0
		ws.mu.Unlock()
		ws.conn.SetWriteDeadline(time.Now().Add(closeWait)) // not for ever, though
		_, err := q.WriteTo(ws.conn)
		ws.mu.Lock()
		if ws.dead = ws.dead || err != nil; errors.Is(err, os.ErrDeadlineExceeded) {
			ws.conn.Close() // it isn't reading. (One that's gone may have said something first)
		}
	}
	ws.queue, ws.writing = nil, false
	ws.written.Broadcast()
}

// Close says goodbye. Recv then waits for the other end's, and returns ErrEnded.
func (ws *WS) Close() { ws.close(1000) }

func (ws *WS) close(code uint16) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if !ws.closing {
		ws.closing = true
		ws.frame(opClose, binary.BigEndian.AppendUint16(nil, code))
		ws.conn.SetReadDeadline(time.Now().Add(ws.wait))
	}
}

// Drop ends the connection once all it was sent is written, with no goodbye.
func (ws *WS) Drop() { ws.end() }

// Finish says goodbye if nobody has, waits for the other end's, and ends the connection.
func (ws *WS) Finish() {
	ws.Close()
	for {
		if _, err := ws.Recv(); err != nil {
			return
		}
	}
}

// protocolError is a frame the other end shouldn't have sent: the code it's closed with.
type protocolError uint16

func (e protocolError) Error() string { return fmt.Sprintf("a frame worth a close %d", uint16(e)) }

// Recv is the next text message. Pings are answered, binary messages passed over. Once the
// other end has closed, or sent a frame it shouldn't, or gone, the connection is ended too and
// it's ErrEnded.
func (ws *WS) Recv() (string, error) {
	var msg []byte
	var kind byte // the message under way: opText, opBin, or 0 for none
	for {
		op, fin, payload, err := ws.readFrame(uint64(len(msg)))
		if err == nil && op < opClose {
			switch {
			case (op == opCont) == (kind == 0): // a piece of nothing, or a new message inside another
				err = protocolError(1002)
			case op != opCont:
				kind = op
			}
			if msg = append(msg, payload...); err == nil && fin && kind == opText && !utf8.Valid(msg) {
				err = protocolError(1007)
			}
		}
		if err != nil {
			var bad protocolError
			if errors.As(err, &bad) {
				ws.close(uint16(bad))
			}
			ws.end()
			return "", ErrEnded
		}
		ws.mu.Lock()
		closing := ws.closing
		if op == opPing && !closing {
			ws.frame(opPong, payload)
		}
		ws.mu.Unlock()
		switch {
		case op == opClose:
			ws.Close()
			ws.end()
			return "", ErrEnded
		case op > opClose || !fin:
		default:
			if kind == opText && !closing {
				return string(msg), nil
			}
			msg, kind = nil, 0
		}
	}
}

// readFrame reads one frame. had is the size of the message it may go on with.
func (ws *WS) readFrame(had uint64) (op byte, fin bool, payload []byte, err error) {
	var h [8]byte
	if _, err = io.ReadFull(ws.br, h[:2]); err != nil {
		return
	}
	op, fin = h[0]&0x0f, h[0]&0x80 != 0
	masked, n := h[1]&0x80 != 0, uint64(h[1]&0x7f)
	if h[0]&0x70 != 0 || op > opBin && op < opClose || op > opPong || op >= opClose && (!fin || n > 125) {
		return op, fin, nil, protocolError(1002)
	}
	if !masked { // a client's always are
		return op, fin, nil, protocolError(1002)
	}
	switch n {
	case 126:
		if _, err = io.ReadFull(ws.br, h[:2]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(h[:]))
	case 127:
		if _, err = io.ReadFull(ws.br, h[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(h[:])
	}
	if op < opClose && (n >= ws.max || n+had >= ws.max) {
		return op, fin, nil, protocolError(1009)
	}
	var mask [4]byte
	if _, err = io.ReadFull(ws.br, mask[:]); err != nil {
		return
	}
	var b bytes.Buffer // not all n at once: that's only what the other end says is coming
	if _, err = io.CopyN(&b, ws.br, int64(n)); err != nil {
		return
	}
	payload = b.Bytes()
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	if op == opClose && n > 0 {
		if code := closeCode(payload); n == 1 || code < 3000 && !slices.Contains(closeCodes, code) {
			err = protocolError(1002)
		} else if !utf8.Valid(payload[2:]) {
			err = protocolError(1007)
		}
	}
	return
}

func closeCode(payload []byte) uint16 {
	if len(payload) < 2 {
		return 0
	}
	return binary.BigEndian.Uint16(payload)
}

// closeCodes are the ones under 3000 a close may have.
var closeCodes = []uint16{1000, 1001, 1002, 1003, 1006, 1007, 1008, 1009, 1010, 1011, 1012, 1013, 1014}
