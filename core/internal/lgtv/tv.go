package lgtv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/config"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

var permissions = []string{
	"LAUNCH", "LAUNCH_WEBAPP", "APP_TO_APP", "CLOSE", "TEST_OPEN", "TEST_PROTECTED",
	"CONTROL_AUDIO", "CONTROL_DISPLAY", "CONTROL_INPUT_JOYSTICK", "CONTROL_INPUT_MEDIA_RECORDING",
	"CONTROL_INPUT_MEDIA_PLAYBACK", "CONTROL_INPUT_TV", "CONTROL_POWER", "CONTROL_TV_SCREEN",
	"CONTROL_TV_STANBY", "CONTROL_MOUSE_AND_KEYBOARD", "CONTROL_INPUT_TEXT",
	"READ_APP_STATUS", "READ_CURRENT_CHANNEL", "READ_INPUT_DEVICE_LIST", "READ_NETWORK_STATE",
	"READ_RUNNING_APPS", "READ_TV_CHANNEL_LIST", "READ_POWER_STATE", "READ_COUNTRY_INFO",
	"READ_SETTINGS", "READ_INSTALLED_APPS", "READ_LGE_SDX", "READ_NOTIFICATIONS",
	"READ_LGE_TV_INPUT_EVENTS", "READ_TV_CURRENT_TIME", "READ_UPDATE_INFO",
	"WRITE_NOTIFICATION_TOAST", "WRITE_NOTIFICATION_ALERT", "WRITE_SETTINGS",
	"SEARCH", "UPDATE_FROM_REMOTE_APP",
}

// ---------- connecting: tvcommon.staggered_connect ----------

// timeoutError is Python's TimeoutError: no answer in time.
type timeoutError struct{ msg string }

func (e timeoutError) Error() string { return e.msg }

// retryWorthIt says whether another attempt could get past err, as tvcommon.retry_worth_it:
// a timeout, a reset, or a handshake the other end dropped can; a refused connection, no
// route to the host or a name that doesn't resolve won't.
func retryWorthIt(err error) bool {
	var te timeoutError
	if errors.As(err, &te) || errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return false
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			return errno == syscall.ECONNRESET || errno == syscall.ECONNABORTED || errno == syscall.ETIMEDOUT
		}
		return false
	}
	return true
}

type connectInfo struct {
	attempts, won int
	secs          float64
}

// staggered opens a connection with open(ctx), racing a second attempt when the first
// hasn't answered after stagger, without giving up on the first: a TV that now and then
// drops a handshake costs stagger instead of a full timeout. The first to open wins; the
// other is cancelled, or closed if it opened too. A refused connection fails at once; with
// nothing open after deadline, a timeoutError.
func staggered(open func(ctx context.Context) (*wsConn, error), stagger, deadline time.Duration) (*wsConn, connectInfo, error) {
	start := time.Now()
	ctx, cancel := context.WithDeadline(context.Background(), start.Add(deadline))
	type result struct {
		i    int
		conn *wsConn
		err  error
	}
	results := make(chan result, 2)
	cancels := []context.CancelFunc{}
	doneCount := 0
	launch := func() {
		c, cn := context.WithCancel(ctx)
		cancels = append(cancels, cn)
		i := len(cancels)
		go func() {
			conn, err := open(c)
			results <- result{i, conn, err}
		}()
	}
	finish := func(winner int) {
		for i, cn := range cancels {
			if i+1 != winner {
				cn()
			}
		}
		pending := len(cancels) - doneCount
		go func() { // close a loser that opened as well; never wait on it
			for ; pending > 0; pending-- {
				r := <-results
				if r.conn != nil {
					r.conn.Abort()
				}
			}
			cancel()
		}()
	}
	launch()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	var lastErr error
	for {
		select {
		case r := <-results:
			doneCount++
			if r.err == nil {
				finish(r.i)
				return r.conn, connectInfo{len(cancels), r.i, time.Since(start).Seconds()}, nil
			}
			if !retryWorthIt(r.err) {
				finish(-1)
				return nil, connectInfo{}, r.err
			}
			lastErr = r.err
			if len(cancels) < 2 {
				launch()
				continue
			}
			if doneCount == len(cancels) {
				finish(-1)
				if ctx.Err() != nil {
					return nil, connectInfo{}, timeoutError{fmt.Sprintf("no answer in %s s", pyG(deadline.Seconds()))}
				}
				return nil, connectInfo{}, lastErr
			}
		case <-timer.C:
			if len(cancels) < 2 {
				launch()
			}
		case <-ctx.Done():
			finish(-1)
			return nil, connectInfo{}, timeoutError{fmt.Sprintf("no answer in %s s", pyG(deadline.Seconds()))}
		}
	}
}

// pyG is format(f, "g").
func pyG(f float64) string { return strconv.FormatFloat(f, 'g', 6, 64) }

// openWS opens url with a staggered second attempt, and says how it went with LGTV_DEBUG.
func openWS(url string, deadline time.Duration, what string) (*wsConn, error) {
	conn, info, err := staggered(func(ctx context.Context) (*wsConn, error) { return wsDial(ctx, url) },
		1500*time.Millisecond, deadline)
	if err == nil {
		debug(fmt.Sprintf("%s %.2fs (attempt %d of %d won)", what, info.secs, info.won, info.attempts))
	}
	return conn, err
}

// connectError is how Python's websockets says it couldn't connect.
func connectError(err error, host string, port int) string {
	var te timeoutError
	if errors.As(err, &te) {
		return te.msg
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			return fmt.Sprintf("[Errno %d] Connect call failed (%s, %d)", int(errno), py.Repr(host), port)
		}
	}
	if s, ok := py.OSError(err); ok {
		return s
	}
	var hs errHandshake
	if errors.As(err, &hs) {
		return hs.Error()
	}
	if s := err.Error(); s != "" {
		return s
	}
	return "Exception"
}

// ---------- the SSAP connection ----------

// message is one message from the TV.
type message = *py.Object

// errLost is the connection to the TV going while a request waits.
type errLost struct{ why error }

func (e errLost) Error() string { return "lost the connection to the TV" }

// errNoAnswer is a request the TV didn't answer in time.
var errNoAnswer = errors.New("the TV didn't answer")

// tvError is a request the TV refused (Python's RuntimeError with its text).
type tvError struct{ text string }

func (e tvError) Error() string { return e.text }

// TV is an SSAP connection to the TV.
type TV struct {
	host      string
	forcePair bool
	ws        *wsConn
	n         int
	mu        sync.Mutex
	pending   map[string]chan message
	events    chan message // what no request waits for: subscriptions, other replies
	done      chan struct{}
	readErr   error
	times     [3]time.Time
}

func newTV(host string, forcePair bool) *TV {
	if host == "" {
		host = tvHost()
	}
	return &TV{host: host, forcePair: forcePair}
}

// connect opens wss://host:3001 and starts reading it.
func (tv *TV) connect(deadline time.Duration) error {
	ws, err := openWS("wss://"+tv.host+":3001", deadline, "connect")
	if err != nil {
		return err
	}
	tv.ws = ws
	tv.pending = map[string]chan message{}
	tv.events = make(chan message, 1024)
	tv.done = make(chan struct{})
	go tv.read()
	return nil
}

func (tv *TV) read() {
	defer close(tv.done)
	for {
		raw, err := tv.ws.Recv()
		if err != nil {
			tv.readErr = err
			return
		}
		v, err := py.Load([]byte(raw))
		msg := py.AsObject(v)
		if err != nil || msg == nil {
			continue
		}
		id, _ := msg.Get("id").(string)
		tv.mu.Lock()
		ch := tv.pending[id]
		if ch != nil {
			delete(tv.pending, id)
		}
		tv.mu.Unlock()
		if ch != nil {
			ch <- msg
			continue
		}
		select {
		case tv.events <- msg:
		default: // nobody reads them: drop the oldest
			select {
			case <-tv.events:
			default:
			}
			tv.events <- msg
		}
	}
}

// open connects and pairs, or says the TV isn't reachable and exits, as `async with TV()`.
func (tv *TV) open() {
	t0 := time.Now()
	if err := tv.connect(14 * time.Second); err != nil {
		debug(fmt.Sprintf("connect failed after %.2fs: %v", time.Since(t0).Seconds(), err))
		die(fmt.Sprintf("TV at %s not reachable (%s). Is it on? Try: lgtv on", tv.host, connectError(err, tv.host, 3001)))
	}
	t1 := time.Now()
	if err := tv.register(false); err != nil {
		die(err.Error())
	}
	remember(tv.host)
	tv.times = [3]time.Time{t0, t1, time.Now()}
}

// close ends the connection: a close frame, half a second for the TV's, then the socket.
func (tv *TV) close() {
	if tv.ws == nil {
		return
	}
	tv.ws.SendClose()
	select {
	case <-tv.done:
	case <-time.After(500 * time.Millisecond):
	}
	tv.ws.Abort()
	if !tv.times[0].IsZero() {
		t0, t1, t2 := tv.times[0], tv.times[1], tv.times[2]
		end := time.Now()
		debug(fmt.Sprintf("connect %.2fs, register %.2fs, command %.2fs, total %.2fs",
			t1.Sub(t0).Seconds(), t2.Sub(t1).Seconds(), end.Sub(t2).Seconds(), end.Sub(t0).Seconds()))
	}
}

func (tv *TV) send(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return tv.ws.Send(string(data))
}

// next is the next message no request waits for, or nil after wait (timed=true), or when
// the connection has gone (timed=false).
func (tv *TV) next(wait time.Duration) (msg message, timed bool) {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case m := <-tv.events:
		return m, false
	case <-tv.done:
		select {
		case m := <-tv.events:
			return m, false
		default:
		}
		return nil, false
	case <-t.C:
		return nil, true
	}
}

// errNotPaired is register(quiet) without a key the TV takes.
var errNotPaired = errors.New("not paired")

// register pairs, or shows the saved key. quiet: only with a saved key, and errNotPaired
// rather than a prompt on the TV. Other failures are the message to die with.
func (tv *TV) register(quiet bool) error {
	payload := map[string]any{"forcePairing": false, "pairingType": "PROMPT",
		"manifest": map[string]any{"manifestVersion": 1, "appVersion": "1.1", "permissions": permissions}}
	keyfile := keyFile()
	if data, err := os.ReadFile(keyfile); err == nil && !tv.forcePair {
		payload["client-key"] = py.Strip(string(data))
	} else if quiet {
		return errNotPaired
	}
	if err := tv.send(map[string]any{"type": "register", "id": "register", "payload": payload}); err != nil {
		return fmt.Errorf("pairing failed: %v", err)
	}
	for {
		msg, timed := tv.next(120 * time.Second)
		if timed {
			return errors.New("pairing prompt not accepted on the TV (timed out)")
		}
		if msg == nil {
			if quiet {
				return errNotPaired
			}
			return errLost{tv.readErr}
		}
		if msg.Get("type") == "registered" {
			key, _ := py.AsObject(msg.Get("payload")).Get("client-key").(string)
			if err := config.WritePrivate(keyfile, []byte(key)); err != nil {
				return fmt.Errorf("can't save the pairing key: %v", err)
			}
			return nil
		}
		if quiet {
			return errNotPaired
		}
		if msg.Get("type") == "error" {
			return fmt.Errorf("pairing refused: %s", py.Str(msg.Get("error")))
		}
		if py.AsObject(msg.Get("payload")).Get("pairingType") == "PROMPT" {
			fmt.Fprintln(os.Stderr, "Accept the pairing prompt on the TV...")
		}
	}
}

// request sends a request with this id and waits up to wait for its answer.
func (tv *TV) request(id, uri string, payload any, wait time.Duration) (message, error) {
	ch := make(chan message, 1)
	tv.mu.Lock()
	tv.pending[id] = ch
	tv.mu.Unlock()
	drop := func() {
		tv.mu.Lock()
		delete(tv.pending, id)
		tv.mu.Unlock()
	}
	msg := map[string]any{"type": "request", "id": id, "uri": uri}
	if payload != nil {
		msg["payload"] = payload
	}
	if err := tv.send(msg); err != nil {
		drop()
		return nil, errLost{err}
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case m := <-ch:
		return m, nil
	case <-tv.done:
		drop()
		select {
		case m := <-ch:
			return m, nil
		default:
		}
		return nil, errLost{tv.readErr}
	case <-t.C:
		drop()
		return nil, errNoAnswer
	}
}

// refusal is the error in an answer, as lgtv's call raises it: the message's error, the
// payload's errorText, or the whole answer. nil when the TV did it.
func refusal(resp message) error {
	payload := py.AsObject(resp.Get("payload"))
	if resp.Get("type") == "error" || payload.Has("returnValue") && payload.Get("returnValue") == false {
		for _, v := range []any{resp.Get("error"), payload.Get("errorText")} {
			if py.Truthy(v) {
				return tvError{py.Str(v)}
			}
		}
		return tvError{py.ValueRepr(resp)}
	}
	return nil
}

// payloadOf is the answer's payload (an empty one when it has none).
func payloadOf(resp message) *py.Object {
	if p := py.AsObject(resp.Get("payload")); p != nil {
		return p
	}
	return py.NewObject()
}

// call makes a request and returns its payload; a refusal is a tvError.
func (tv *TV) call(uri string, payload any) (*py.Object, error) {
	return tv.callWait(uri, payload, 15*time.Second)
}

func (tv *TV) callWait(uri string, payload any, wait time.Duration) (*py.Object, error) {
	tv.mu.Lock()
	tv.n++
	id := "req" + strconv.Itoa(tv.n)
	tv.mu.Unlock()
	resp, err := tv.request(id, uri, payload, wait)
	if err != nil {
		return nil, err
	}
	if err := refusal(resp); err != nil {
		return nil, err
	}
	return payloadOf(resp), nil
}

// callAny tries several URIs (they differ between webOS versions); the first that works.
func (tv *TV) callAny(uris []string, payload any) (*py.Object, error) {
	var err error
	for _, uri := range uris {
		var p *py.Object
		p, err = tv.call(uri, payload)
		if err == nil {
			return p, nil
		}
		var te tvError
		if !errors.As(err, &te) {
			return nil, err
		}
	}
	return nil, err
}

// subscribe asks the TV to tell id about uri as it changes.
func (tv *TV) subscribe(id, uri string) error {
	return tv.send(map[string]any{"type": "subscribe", "id": id, "uri": uri})
}

// buttons opens the pointer/button socket for remote-key presses.
func (tv *TV) buttons() (*wsConn, error) {
	p, err := tv.call("ssap://com.webos.service.networkinput/getPointerInputSocket", nil)
	if err != nil {
		return nil, err
	}
	path, ok := p.Get("socketPath").(string)
	if !ok {
		return nil, keyError{"socketPath"}
	}
	if strings.HasPrefix(path, "ws://") { // newer firmware only serves TLS on 3001
		path = "wss://" + strings.Replace(path[5:], ":3000/", ":3001/", 1)
	}
	return openWS(path, 10*time.Second, "pointer socket")
}

// keyError is Python's KeyError: str() of it is the key's repr.
type keyError struct{ key string }

func (e keyError) Error() string { return py.Repr(e.key) }

func press(sock *wsConn, name string) error {
	return sock.Send("type:button\nname:" + name + "\n\n")
}

func move(sock *wsConn, dx, dy int) error {
	return sock.Send(fmt.Sprintf("type:move\ndx:%d\ndy:%d\ndown:0\n\n", dx, dy))
}

func click(sock *wsConn) error { return sock.Send("type:click\n\n") }

func scroll(sock *wsConn, dy int) error {
	return sock.Send(fmt.Sprintf("type:scroll\ndx:0\ndy:%d\n\n", dy))
}

// closeSock closes the pointer socket, waiting at most a moment for the TV.
func closeSock(sock *wsConn) { sock.Close(500 * time.Millisecond) }
