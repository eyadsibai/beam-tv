package lg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/connect"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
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

// openWS opens url with a staggered second attempt, and says how it went with LGTV_DEBUG.
func openWS(ctx context.Context, url string, deadline time.Duration, what string) (*ws.Conn, error) {
	conn, info, err := connect.Staggered(ctx, func(ctx context.Context) (*ws.Conn, error) { return ws.Dial(ctx, url) },
		1500*time.Millisecond, deadline)
	if err == nil {
		debug(fmt.Sprintf("%s %.2fs (attempt %d of %d won)", what, info.Secs, info.Won, info.Attempts))
	}
	return conn, err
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
type tvError struct{ text, code string }

func (e tvError) Error() string { return e.text }

// TV is an SSAP connection to the TV.
type TV struct {
	conf          tvConf
	peerMAC       string // observed once on this SSAP connection, before registering
	host          string
	port          string    // the TV's TLS port, 3001 (tests change it)
	began         time.Time // when it began to connect
	forcePair     bool
	shown         string // the saved key it was shown, if any
	ws            *ws.Conn
	link          *keypress.Link // what's on its way on ws
	n             int
	mu            sync.Mutex
	pending       map[string]chan message
	pipePending   map[string]struct{}
	pipeAcked     chan struct{} // closed once all outstanding pipe requests have replies
	events        chan message  // what no request waits for: subscriptions, other replies
	done          chan struct{}
	readErr       error
	times         [3]time.Time
	say           io.Writer // where prompts go (os.Stderr when nil)
	audioSettings device.AudioPolicySettings
}

// connect opens wss://host:3001 and starts reading it.
func (tv *TV) connect(deadline time.Duration) error {
	return tv.connectWithin(context.Background(), deadline)
}

func (tv *TV) connectWithin(ctx context.Context, deadline time.Duration) error {
	ws, err := openWS(ctx, "wss://"+net.JoinHostPort(tv.host, tv.port), deadline, "connect")
	if err != nil {
		return err
	}
	tv.startReading(ws)
	return nil
}

// startReading attaches a connected SSAP socket and starts its message reader.
func (tv *TV) startReading(ws *ws.Conn) {
	tv.ws, tv.link = ws, keypress.NewLink(ws.NetConn())
	tv.pending = map[string]chan message{}
	tv.events = make(chan message, 1024)
	tv.done = make(chan struct{})
	go tv.read()
}

func (tv *TV) read() {
	defer close(tv.done)
	defer tv.link.End()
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
			// Publish the reply before releasing mu, so timeout cleanup
			// cannot finish between claiming its entry and delivering.
			// Each request has one empty, buffered slot; this cannot block.
			ch <- msg
		}
		_, pipeReply := tv.pipePending[id]
		pipeReply = pipeReply && (msg.Get("type") == "response" || msg.Get("type") == "error")
		if pipeReply {
			delete(tv.pipePending, id)
			if len(tv.pipePending) == 0 {
				close(tv.pipeAcked)
			}
		}
		tv.mu.Unlock()
		if ch != nil {
			continue
		}
		if pipeReply {
			continue // an IME or wake reply only acknowledges input, even when refused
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

// dial connects and pairs. A TV that doesn't answer is a device.ErrUnreachable saying
// so as lgtv does; pairing failures are ErrNotPaired or ErrRefused.
func (tv *TV) dial(ctx context.Context) error {
	t0 := time.Now()
	if err := tv.connectWithin(ctx, 14*time.Second); err != nil {
		debug(fmt.Sprintf("connect failed after %.2fs: %v", time.Since(t0).Seconds(), err))
		port, _ := strconv.Atoi(tv.port)
		what := fmt.Sprintf("TV at %s not reachable (%s).", tv.host, connect.Describe(err, tv.host, port))
		if !tv.forcePair || device.PairCauseOf(err) != device.PairPortShut { // beam pair says what to try then (pairWords)
			what += " Is it on? Try: rimokon on"
		}
		return device.Wrap(device.ErrUnreachable, what, err)
	}
	t1 := time.Now()
	if err := tv.registerWithin(ctx, !pair.MayAsk(ctx)); err != nil {
		tv.close()
		if errors.Is(err, errNotPaired) {
			return device.Wrap(device.ErrNotPaired, "", err)
		}
		return err
	}
	tv.conf.remember(tv.host, tv.peerMAC)
	tv.times = [3]time.Time{t0, t1, time.Now()}
	return nil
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

// Pipe input stays asynchronous until a command crosses to the pointer socket.
// Keep only unanswered request IDs, bounded even if the TV never responds.
const maxPipePending = 1024

func (tv *TV) notePipeRequest(id string) error {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if len(tv.pipePending) >= maxPipePending {
		return errors.New("too many unanswered SSAP input requests")
	}
	if tv.pipePending == nil {
		tv.pipePending = make(map[string]struct{})
	}
	if len(tv.pipePending) == 0 {
		tv.pipeAcked = make(chan struct{})
	}
	tv.pipePending[id] = struct{}{}
	return nil
}

func (tv *TV) clearPipeRequests() {
	tv.mu.Lock()
	tv.pipePending, tv.pipeAcked = nil, nil
	tv.mu.Unlock()
}

// awaitPipeReplies runs on the input loop, the only producer of pipe requests.
// One deadline covers all the outstanding replies, in whatever order they arrive.
func (tv *TV) awaitPipeReplies(ctx context.Context, pointerDone <-chan struct{}, wait time.Duration) error {
	tv.mu.Lock()
	pending, acked := len(tv.pipePending), tv.pipeAcked
	tv.mu.Unlock()
	if pending != 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-acked:
		case <-ctx.Done():
			return ctx.Err()
		case <-tv.done:
			return io.ErrClosedPipe
		case <-pointerDone:
			return io.ErrClosedPipe
		case <-timer.C:
			return errNoAnswer
		}
	}
	// A reply and cancellation or loss can become ready together.
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-tv.done:
		return io.ErrClosedPipe
	case <-pointerDone:
		return io.ErrClosedPipe
	default:
		return nil
	}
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

// stderr is where the TV's prompts are said.
func (tv *TV) stderr() io.Writer {
	if tv.say != nil {
		return tv.say
	}
	return os.Stderr
}

// errNotPaired is register(quiet) without a key the TV takes.
var errNotPaired = errors.New("not paired")

// registerWithin closes the opening connection if its caller gives up on pairing.
func (tv *TV) registerWithin(ctx context.Context, quiet bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, tv.ws.Abort)
	err := tv.register(ctx, quiet)
	stop()
	if stopErr := ctx.Err(); stopErr != nil {
		return stopErr
	}
	return err
}

// checkPeer inspects the neighbour of the actual socket, after connecting.
// A routed peer may have no local entry. Only a known mismatch is evidence
// that another TV now answers at this address.
func (tv *TV) checkPeer(conn *ws.Conn) (string, error) {
	// Only an override to a different address has its own pairing.
	// Naming the saved address explicitly still uses the saved key.
	if host := override(); host != "" && host == tv.host && host != tv.conf.host {
		return "", nil
	}
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return "", nil
	}
	var mac string
	if !route.Marked(tv.host) {
		mac = macOf(peer.AddrPort().Addr().Unmap().String())
	}
	if tv.conf.mismatch(mac) {
		return "", errOtherLG
	}
	return mac, nil
}

// Both ordinary and saved-key-only registrations pass this gate. No pairing
// data goes over the socket until its peer has been checked.
func (tv *TV) sendRegistration(payload map[string]any) error {
	mac, err := tv.checkPeer(tv.ws)
	if err != nil {
		return err
	}
	tv.peerMAC = mac
	return tv.send(map[string]any{"type": "register", "id": "register", "payload": payload})
}

func registrationPayload() map[string]any {
	return map[string]any{"forcePairing": false, "pairingType": "PROMPT",
		"manifest": map[string]any{"manifestVersion": 1, "appVersion": "1.1", "permissions": permissions}}
}

// register pairs, or shows the saved key. Quiet registration stops on the first
// reply if the saved key is refused, without waiting for a pairing prompt.
func (tv *TV) register(ctx context.Context, quiet bool) error {
	payload := registrationPayload()
	keyfile, err := tv.conf.keyFile()
	if err != nil {
		return err
	}
	if data, err := os.ReadFile(keyfile); err == nil && !tv.forcePair {
		tv.shown = py.Strip(string(data))
		if !pair.MayAsk(ctx) && pair.NotPaired(keyfile, tv.shown, tv.host) {
			return errNotPaired
		}
		payload["client-key"] = tv.shown
	} else if quiet {
		return errNotPaired
	}
	if err := tv.sendRegistration(payload); err != nil {
		if errors.Is(err, device.ErrRefused) {
			return err
		}
		return device.Wrap(device.ErrUnreachable, fmt.Sprintf("pairing failed: %v", err), err)
	}
	return tv.awaitRegistration(quiet, keyfile, 120*time.Second)
}

// awaitRegistration waits for the result of a sent registration request.
func (tv *TV) awaitRegistration(quiet bool, keyfile string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	var prompted error // why nothing came of it, once the TV has said it shows its prompt
	for {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		msg, timed := tv.next(left)
		if timed || !time.Now().Before(deadline) {
			break
		}
		if msg == nil {
			return device.Wrap(device.ErrUnreachable, "", errLost{tv.readErr})
		}
		if msg.Get("type") == "registered" {
			key, _ := py.AsObject(msg.Get("payload")).Get("client-key").(string)
			kept, err := tv.conf.keep(keyfile, tv.host, func() error { return pair.Save(keyfile, key) })
			if err != nil {
				return fmt.Errorf("can't save the pairing key: %v", err)
			}
			if kept {
				pair.Taken(keyfile)
			} else if tv.forcePair {
				return errGone
			}
			return nil
		}
		prompts := py.AsObject(msg.Get("payload")).Get("pairingType") == "PROMPT"
		if prompts && tv.shown != "" {
			pair.Refused(keyfile, tv.shown, tv.host)
		}
		if quiet && prompts {
			return errNotPaired
		}
		if msg.Get("type") == "error" {
			said := py.Str(msg.Get("error"))
			if quiet && (strings.HasPrefix(said, "401 ") || strings.HasPrefix(said, "403 ")) {
				return errNotPaired
			}
			var why error
			if strings.HasPrefix(said, "403 ") { // "403 User denied access"
				why = device.ErrPairDenied
			}
			return device.Wrap(device.ErrRefused, "pairing refused: "+said, why)
		}
		if prompts {
			prompted = device.ErrPairPromptTimeout
			fmt.Fprintln(tv.stderr(), "Accept the pairing prompt on the TV...")
		}
	}
	if quiet { // it never asked: it's slow, or starting
		return device.Errorf(device.ErrNoAnswer, "the TV doesn't say whether this computer is paired")
	}
	return device.Wrap(device.ErrNotPaired, "pairing prompt not accepted on the TV (timed out)", prompted)
}

func (tv *TV) dropRequest(id string) {
	tv.mu.Lock()
	delete(tv.pending, id)
	tv.mu.Unlock()
}

// endedRequest deals with a request whose connection ended or whose timer fired.
func (tv *TV) endedRequest(id string, ch <-chan message, why error) (message, error) {
	tv.dropRequest(id)
	// read delivers under the same lock as dropRequest. If read claimed
	// the pending entry before dropRequest, the channel already holds it.
	select {
	case m := <-ch:
		return m, nil
	default:
		return nil, why
	}
}

// request sends a request with this id and waits up to wait for its answer.
func (tv *TV) request(id, uri string, payload any, wait time.Duration) (message, error) {
	return tv.requestWithin(context.Background(), id, uri, payload, wait)
}

func (tv *TV) requestWithin(ctx context.Context, id, uri string, payload any, wait time.Duration) (message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch := make(chan message, 1)
	tv.mu.Lock()
	tv.pending[id] = ch
	tv.mu.Unlock()
	msg := map[string]any{"type": "request", "id": id, "uri": uri}
	if payload != nil {
		msg["payload"] = payload
	}
	// Cancel a blocked write by closing the connection. While waiting for the reply
	// only this request needs to be dropped.
	stop := context.AfterFunc(ctx, tv.ws.Abort)
	err := tv.send(msg)
	stop()
	if stopErr := ctx.Err(); stopErr != nil {
		tv.dropRequest(id)
		return nil, stopErr
	}
	if err != nil {
		tv.dropRequest(id)
		return nil, errLost{err}
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case m := <-ch:
		return m, nil
	case <-tv.done:
		return tv.endedRequest(id, ch, errLost{tv.readErr})
	case <-t.C:
		return tv.endedRequest(id, ch, errNoAnswer)
	case <-ctx.Done():
		tv.dropRequest(id)
		return nil, ctx.Err()
	}
}

// refusal is the error in an answer, as lgtv's call raises it: the message's error, the
// payload's errorText, or the whole answer. nil when the TV did it.
func refusal(resp message) error {
	payload := py.AsObject(resp.Get("payload"))
	if resp.Get("type") == "error" || payload.Has("returnValue") && payload.Get("returnValue") == false {
		code := ""
		if value := payload.Get("errorCode"); value != nil {
			code = py.Str(value)
		}
		for _, v := range []any{resp.Get("error"), payload.Get("errorText")} {
			if py.Truthy(v) {
				return tvError{text: py.Str(v), code: code}
			}
		}
		return tvError{text: py.ValueRepr(resp), code: code}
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
	return tv.callWithin(context.Background(), uri, payload, wait)
}

func (tv *TV) callWithin(ctx context.Context, uri string, payload any, wait time.Duration) (*py.Object, error) {
	tv.mu.Lock()
	tv.n++
	id := "req" + strconv.Itoa(tv.n)
	tv.mu.Unlock()
	resp, err := tv.requestWithin(ctx, id, uri, payload, wait)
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
func (tv *TV) buttons() (*ws.Conn, error) {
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
	conn, err := openWS(context.Background(), path, 10*time.Second, "pointer socket")
	if err != nil {
		return nil, err
	}
	if _, err := tv.checkPeer(conn); err != nil {
		conn.Abort()
		return nil, err
	}
	return conn, nil
}

// buttonsCtx is buttons, given up on when ctx is done first: it returns ctx.Err() at
// once, and a socket that opens after that is closed.
func (tv *TV) buttonsCtx(ctx context.Context) (*ws.Conn, error) {
	defer keypress.Opening(ctx)()
	type opened struct {
		sock *ws.Conn
		err  error
	}
	ch := make(chan opened, 1)
	go func() {
		s, err := tv.buttons()
		ch <- opened{s, err}
	}()
	select {
	case o := <-ch:
		return o.sock, o.err
	case <-ctx.Done():
		go func() {
			if o := <-ch; o.err == nil {
				o.sock.Abort()
			}
		}()
		return nil, ctx.Err()
	}
}

// keyError is Python's KeyError: str() of it is the key's repr.
type keyError struct{ key string }

func (e keyError) Error() string { return py.Repr(e.key) }

func press(sock *ws.Conn, name string) error {
	return sock.Send("type:button\nname:" + name + "\n\n")
}

func move(sock *ws.Conn, dx, dy int) error {
	return sock.Send(fmt.Sprintf("type:move\ndx:%d\ndy:%d\ndown:0\n\n", dx, dy))
}

func click(sock *ws.Conn) error { return sock.Send("type:click\n\n") }

func scroll(sock *ws.Conn, dy int) error {
	return sock.Send(fmt.Sprintf("type:scroll\ndx:0\ndy:%d\n\n", dy))
}

// The long-lived pointer connections use the same 20-second ping and pong timeouts
// as the original websocket client. Tests use shorter intervals.
var pointerPingEvery, pointerPongWait = 20 * time.Second, 20 * time.Second

// pointerWatch owns the reader of a long-lived pointer connection. Short commands
// still use closeSock; the pipe and remote need this reader for Ping, Pong and Close.
type pointerWatch struct {
	sock        *ws.Conn
	link        *keypress.Link // what's on its way on sock
	done        chan struct{}
	checkpoints chan chan error
	answered    time.Time // when the TV last answered a flush, or let the socket in
	err         error     // available once done is closed
}

func watchPointer(sock *ws.Conn) *pointerWatch {
	p := &pointerWatch{sock: sock, link: keypress.NewLink(sock.NetConn()), done: make(chan struct{}),
		checkpoints: make(chan chan error), answered: time.Now()}
	every, wait := pointerPingEvery, pointerPongWait
	go func() {
		defer close(p.done)
		defer p.link.End()
		p.err = sock.DrainWithKeepalive(every, wait, p.checkpoints)
	}()
	return p
}

// flush waits for the pointer peer to acknowledge a fresh Ping following the writes
// already made on that socket, using the same reader and deadlines as keepalive.
func (p *pointerWatch) flush(ctx context.Context, ssapDone <-chan struct{}) error {
	reply := make(chan error, 1)
	select {
	case p.checkpoints <- reply:
	case <-p.done:
		return p.err
	case <-ssapDone:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		if err != nil {
			return err
		}
		select {
		case <-ssapDone:
			return io.ErrClosedPipe
		default:
		}
		p.answered = time.Now()
		return ctx.Err() // cancellation wins over a concurrent acknowledgement
	case <-p.done:
		return p.err
	case <-ssapDone:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pointerFresh is how long after an answer the TV isn't asked again whether it's there. Asked before
// each key, a pointer that moves would wait for an answer every few pixels.
var pointerFresh = 250 * time.Millisecond

// ready asks a TV that hasn't answered just now whether it does, before ctx's press goes out: its
// system takes a key also while its programs hang, and they'd get to it whenever they're back (#760).
// Without an answer in time, it's ErrLate. What's typed isn't held up.
func (p *pointerWatch) ready(ctx context.Context, ssapDone <-chan struct{}) error {
	if p == nil || !keypress.IsPress(ctx) || time.Since(p.answered) < pointerFresh {
		return nil
	}
	ctx, cancel := keypress.Until(ctx)
	defer cancel()
	asked := time.Now()
	err := p.flush(ctx, ssapDone)
	if err != nil && errors.Is(context.Cause(ctx), keypress.ErrLate) {
		debug("no answer in time for a key")
		return keypress.ErrLate
	}
	if err == nil {
		debug(fmt.Sprintf("answered before a key in %d ms", time.Since(asked).Milliseconds()))
	}
	return err
}

// A TV can close its pointer socket before SSAP delivers the final power report.
// Give those already-in-flight events a short, bounded interval to arrive.
var pointerSSAPGrace = 250 * time.Millisecond

// abortOnLoss ends a write or an SSAP request in progress on cancellation or pointer
// loss. Cancellation aborts both immediately. On pointer loss only, allow SSAP to
// deliver its final events or close within pointerSSAPGrace. Stop the watcher before
// closing a healthy pointer at EOF or q, when SSAP is still the caller's.
func (p *pointerWatch) abortOnLoss(ctx context.Context, ssap *ws.Conn, ssapDone <-chan struct{}) func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-p.done:
			timer := time.NewTimer(pointerSSAPGrace)
			defer timer.Stop()
			select {
			case <-ssapDone:
				return
			case <-ctx.Done():
			case <-timer.C:
			case <-stop:
				return
			}
		case <-stop:
			return
		}
		select {
		case <-stop:
			return
		default:
		}
		if ctx.Err() != nil {
			p.sock.Abort()
		}
		ssap.Abort()
	}()
	return func() {
		close(stop)
		<-done
	}
}

// gone keeps the pointer peer's arbitrary Close reason out of the command's log.
func (p *pointerWatch) gone() errTVGone {
	var closed ws.CloseError
	if errors.As(p.err, &closed) {
		return errTVGone{fmt.Sprintf(" (pointer socket closed with code %d)", closed.Code())}
	}
	return connectionGone(p.err)
}

func (p *pointerWatch) close() {
	// The reader already handles the peer's Close. Don't call Conn.Close, which would
	// read concurrently with it. Bound the write and the wait, then join the reader.
	select {
	case <-p.done:
		return
	default:
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		p.sock.SendClose()
	}()
	select {
	case <-p.done:
	case <-time.After(500 * time.Millisecond):
		p.sock.Abort()
	}
	<-sent
	<-p.done
}

// closeSock closes the pointer socket, waiting at most a moment for the TV.
func closeSock(sock *ws.Conn) { sock.Close(500 * time.Millisecond) }
