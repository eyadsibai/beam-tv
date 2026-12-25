package samsung

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// The remote control WebSocket, wss://<tv>:8002/api/v2/channels/samsung.remote.control:
// keys, and the TV's list of apps. The token goes only over TLS, never port 8001.

// clientName is how Beam introduces itself: the TV's prompt says "Allow Beam?".
var clientName = base64.StdEncoding.EncodeToString([]byte("Beam"))

// How long things may take (vars, for the tests).
var (
	clock = time.Now
	// dialWait is how long the connection itself may take.
	dialWait = 10 * time.Second
	// Without a token the TV may take longer to decide whether to ask.
	pairDialWait = 25 * time.Second
	// connectWait is how long the TV may take to say the connection's in, with a token it
	// knows; pairWait without one, while the person at the TV allows it.
	connectWait = 10 * time.Second
	pairWait    = 45 * time.Second
	// closeWait is how long a goodbye waits for the TV's close: websocket-client waited up
	// to 3 s; a TV answers at once or not at all.
	closeWait = time.Second
	// appListWait is how long the TV may take to send its app list, among its other events.
	appListWait = 3 * time.Second
)

// keyGap is the time between key presses the TV needs to take them all.
const keyGap = 200 * time.Millisecond

// startupEvents are what a TV may send before it says whether the connection's in.
var startupEvents = map[string]bool{"ed.edenTV.update": true, "ms.voiceApp.hide": true,
	"ms.remote.touchEnable": true, "ms.remote.touchDisable": true}

// remoteErr is the remote WebSocket failing: its kind (device.ErrUnreachable, ...) and
// why, in samsungtvws's words as samsungtv printed them in parentheses. Of what the TV
// sends, why holds only an event's name in a known shape, "host" and an HTTP status code
// (said, ws.HandshakeError): a TV may repeat the token in any of it.
type remoteErr struct {
	kind error
	why  string
}

func (e *remoteErr) Error() string { return e.why }

func (e *remoteErr) Unwrap() error { return e.kind }

// channel is an open remote WebSocket, read by a goroutine of its own.
type channel struct {
	conn *ws.Conn
	link *keypress.Link // what's on its way on conn
	msgs chan string
	done chan struct{}
	err  error // why reading stopped, once done is closed
}

func (c *channel) read() {
	defer close(c.done)
	defer c.link.End()
	for {
		m, err := c.conn.Recv()
		if err != nil {
			c.err = err
			return
		}
		select {
		case c.msgs <- m:
		default: // nobody reads them: drop the oldest
			select {
			case <-c.msgs:
			default:
			}
			c.msgs <- m
		}
	}
}

// next is the next message within wait: a remoteErr when none comes (Connection timed
// out) or the connection ends.
func (c *channel) next(ctx context.Context, wait time.Duration) (string, error) {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case m := <-c.msgs:
		return m, nil
	case <-c.done:
		select {
		case m := <-c.msgs:
			return m, nil
		default:
		}
		return "", ended(c.err)
	case <-t.C:
		return "", &remoteErr{device.ErrNoAnswer, "Connection timed out"}
	case <-ctx.Done():
		return "", &remoteErr{device.ErrNoAnswer, "Connection timed out"}
	}
}

// ended is the connection ending while a message was awaited, as websocket-client said
// it: a close frame reads as an empty message, which isn't JSON; a socket that just went
// as lost.
func ended(err error) error {
	var ce ws.CloseError
	if errors.Is(err, ws.ErrNormalClose) || errors.As(err, &ce) {
		return &remoteErr{device.ErrRefused, restNotJSON}
	}
	return &remoteErr{device.ErrUnreachable, "Connection to remote host was lost."}
}

// request is a request as samsungtvws made it: {"method": method, "params": params}, the
// params' keys in its order.
func request(method string, params ...any) *jsonv.Object {
	return jsonv.NewObject().Set("method", method).Set("params", obj(params...))
}

// obj is a JSON object of keys and values, in order.
func obj(kv ...any) *jsonv.Object {
	o := jsonv.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// send sends one request, as samsungtvws's json.dumps wrote it: its separators, and only
// ASCII (\uXXXX past it), with & < > as they are.
func (c *channel) send(v *jsonv.Object) error {
	if err := c.conn.Send(jsonv.Dumps(v, true)); err != nil {
		if errors.Is(err, ws.ErrClosed) {
			return &remoteErr{device.ErrUnreachable, "socket is already closed."}
		}
		return &remoteErr{device.ErrUnreachable, osText(err)}
	}
	return nil
}

// close says goodbye, waits a moment for the TV's close, and hangs up.
func (c *channel) close() {
	c.conn.SendClose()
	select {
	case <-c.done:
	case <-time.After(closeWait):
	}
	c.conn.Abort()
}

// open is the session's remote WebSocket, opened (and paired, when it must be) at first
// use. A failure isn't kept: the next request tries again, as samsungtv connected anew.
func (s *session) open(ctx context.Context) (*channel, error) {
	if s.ch != nil {
		return s.ch, nil
	}
	defer keypress.Opening(ctx)()
	h, err := s.d.address()
	saysNothing := false
	if s.pairInto == "" { // pairing is with whichever TV is there
		h, saysNothing, err = s.d.whereNow(ctx)
	}
	if err != nil {
		return nil, err
	}
	tokenFile := s.pairInto
	if tokenFile == "" {
		if s.mode == device.PairNever {
			// A pairing check must not move a saved token to a new path.
			tokenFile = s.d.mainToken()
			if s.d.elsewhere() {
				tokenFile = overrideToken(h)
			}
		} else if tokenFile, err = s.d.tokenFile(); err != nil {
			return nil, &remoteErr{device.ErrCantDo, err.Error()}
		}
	}
	token := ""
	switch s.mode {
	case device.PairNever:
		data, err := os.ReadFile(tokenFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, &remoteErr{device.ErrCantDo, "can't read the saved pairing token: " + osText(err)}
		}
		token = textfmt.Strip(string(data))
		if token == "" {
			return nil, &remoteErr{device.ErrNotPaired, "not paired"}
		}
	case device.PairIfNeeded:
		token, _ = pair.Load(tokenFile)
	}
	if !pair.MayAsk(ctx) {
		if err := s.d.wouldAsk(ctx, tokenFile, token, h); err != nil {
			return nil, err
		}
	}
	if pair.IsOverAgain(ctx) && pair.WaitForSilent(tokenFile, token, h, clock()) {
		return nil, &remoteErr{errNoWord, "it said nothing the last time"}
	}
	rimokonlog.NoteSecret(token)
	c, issued, err := s.connectRemote(ctx, h, saysNothing, token, tokenFile)
	if err != nil {
		return nil, err
	}
	if s.mode == device.PairIfNeeded && issued != "" && issued != token {
		// Some TVs close the socket that raised the prompt as soon as they issue a
		// token. Start the command on one authenticated connection after pairing.
		c.close()
		c, _, err = s.connectRemote(ctx, h, saysNothing, issued, tokenFile)
		if err != nil {
			return nil, err
		}
	}
	s.ch = c
	return c, nil
}

// connectRemote connects to the TV at h, showing it token. saysNothing: what's there doesn't say which TV it
// is, so the neighbour table is asked once the connection is there, before the request with the token goes.
func (s *session) connectRemote(ctx context.Context, h string, saysNothing bool, token, tokenFile string) (*channel, string, error) {
	q := url.Values{"name": {clientName}}
	if token != "" {
		q.Set("token", token)
	}
	// built, not parsed: the token is never in an error url.Parse would make of it
	u := &url.URL{Scheme: "wss", Host: net.JoinHostPort(h, s.d.tlsPort),
		Path: "/api/v2/channels/samsung.remote.control", RawQuery: q.Encode()}
	rimokonlog.LogSafe("beam-core", "DEBUG", "samsung: connecting", h)
	dial, wait := dialWait, connectWait
	if token == "" {
		dial, wait = pairDialWait, pairWait
	}
	cfg := tlsConfig(h)
	if saysNothing {
		cfg.VerifyConnection = func(tls.ConnectionState) error { return s.d.notAStranger(h) }
	}
	dctx, cancel := context.WithTimeout(ctx, dial)
	conn, err := ws.DialURL(dctx, u, cfg)
	cancel()
	if err != nil {
		return nil, "", dialErr(err)
	}
	c := &channel{conn: conn, link: keypress.NewLink(conn.NetConn()), msgs: make(chan string, 256), done: make(chan struct{})}
	go c.read()
	began := time.Now()
	issued, err := s.handshake(ctx, c, wait, tokenFile)
	if s.pairInto == "" { // (a pairing does it itself)
		switch {
		case saysNo(err):
			pair.Refused(tokenFile, token, h)
		case err == nil && cmp.Or(issued, token) != "":
			pair.Taken(tokenFile)
		case err == nil:
			s.d.noteLetIn(ctx, tokenFile, h)
		case errors.Is(err, device.ErrRefused):
			pair.Answered(tokenFile)
		case errors.Is(err, errNoWord) && pair.IsOverAgain(ctx) && time.Since(began) >= connectWait:
			s.d.noteSilent(ctx, tokenFile, token, h)
		}
	}
	if err != nil {
		c.conn.Abort()
		return nil, "", err
	}
	return c, issued, nil
}

// dialErr is a connection that didn't open, said as websocket-client said it: the OS's
// error ("[Errno 111] Connection refused"), "timed out", or the handshake's status.
func dialErr(err error) error {
	var he ws.HandshakeError
	var ue *url.Error
	switch {
	case errors.Is(err, errDoesntSay):
		return errDoesntSay
	case errors.Is(err, ws.ErrBadURL) || errors.As(err, &ue): // never the URL, which holds the token
		return &remoteErr{device.ErrCantDo, "the TV's address isn't one Rimokon can connect to"}
	case errors.As(err, &he):
		return &remoteErr{device.ErrUnreachable, "Handshake status " + he.Status()}
	case errors.Is(err, context.DeadlineExceeded) || ws.IsTimeout(err):
		if s, ok := textfmt.OSError(err); ok && s != "timed out" { // an errno (ETIMEDOUT) says its own
			return &remoteErr{device.ErrNoAnswer, s}
		}
		return &remoteErr{device.ErrNoAnswer, "timed out"}
	case errors.Is(err, syscall.ECONNREFUSED):
		return &remoteErr{errPortShut, osText(err)}
	}
	return &remoteErr{device.ErrUnreachable, osText(err)}
}

// handshake reads what the TV says first, past the events it sends on the way: the
// connection's in (saving the token it issues, if any), or not (refused at the TV, the
// prompt timed out, or anything else, said as samsungtvws said it).
func (s *session) handshake(ctx context.Context, c *channel, wait time.Duration, tokenFile string) (string, error) {
	end := time.Now().Add(wait)
	for {
		raw, err := c.next(ctx, time.Until(end))
		if errors.Is(err, device.ErrNoAnswer) {
			return "", &remoteErr{errNoWord, err.Error()}
		}
		if err != nil {
			return "", err
		}
		v, err := jsonv.Load([]byte(raw))
		if err != nil {
			return "", &remoteErr{device.ErrRefused, restNotJSON}
		}
		msg, ok := v.(*jsonv.Object)
		if !ok {
			return "", &remoteErr{device.ErrRefused, fmt.Sprintf("'%s' object has no attribute 'get'", pyType(v))}
		}
		event := any("*")
		if msg.Has("event") {
			event = msg.Get("event")
		}
		if event == nil {
			continue
		}
		if e, _ := event.(string); startupEvents[e] {
			continue
		}
		data, _ := msg.Get("data").(*jsonv.Object)
		for _, o := range []*jsonv.Object{msg, data} { // a token it gives, taken or not
			if o != nil {
				rimokonlog.NoteSecret(tokenText(o.Get("token")))
			}
		}
		switch event {
		case "ms.channel.connect":
			if data != nil {
				if t := textfmt.Strip(tokenText(data.Get("token"))); t != "" {
					if _, err := s.d.keep(tokenFile, func() error { return config.WritePrivate(tokenFile, []byte(t)) }); err != nil {
						return "", &remoteErr{device.ErrCantDo, "can't save the TV's token: " + osText(err)}
					}
					return t, nil
				}
			}
			return "", nil
		case "ms.channel.timeOut":
			return "", &remoteErr{device.ErrPairPromptTimeout, said(msg)}
		case "ms.channel.unauthorized":
			return "", &remoteErr{errDenied, said(msg)}
		}
		return "", &remoteErr{device.ErrRefused, said(msg)}
	}
}

// tokenText is the token a TV issued, as text ("" for none).
func tokenText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case jsonv.Number:
		return t.String()
	}
	return ""
}

// knownEvent is an event's name Beam may repeat: the remote channel's own shape
// (ms.channel.unauthorized, ms.error), letters only, so a token, which is digits, never is
// one or part of one.
var knownEvent = regexp.MustCompile(`^ms(?:\.[A-Za-z]{1,24}){1,4}$`)

// said is what the TV said instead of letting the connection in, as samsungtvws's error
// printed it (the message's repr: {'event': 'ms.channel.unauthorized', 'from': 'host'}),
// but only its event, when that's one of the channel's (knownEvent), and who sent it, when
// that's the TV itself ("host"). Anything else is left out: a TV may put the token it was
// sent in any of it. (rimokonlog.NoteSecret is the second guard, on all that's said and logged.)
func said(msg *jsonv.Object) string {
	o := jsonv.NewObject()
	if v, ok := msg.Get("event").(string); ok && knownEvent.MatchString(v) {
		o.Set("event", v)
	}
	if msg.Get("from") == "host" {
		o.Set("from", "host")
	}
	return jsonv.Repr(o)
}

// pyType is the Python type name of a JSON value.
func pyType(v any) string {
	switch v.(type) {
	case []any:
		return "list"
	case string:
		return "str"
	case bool:
		return "bool"
	case jsonv.Number:
		if v.(jsonv.Number).IsFloat() {
			return "float"
		}
		return "int"
	case nil:
		return "NoneType"
	}
	return "object"
}

// PacesKeys: press spaces keys itself (device.KeyPacer).
func (s *session) PacesKeys() {}

// press sends one key, at least keyGap after the one before.
func (s *session) press(ctx context.Context, code string) error {
	return s.policyKey(ctx, code, false, func() error {
		_, err := s.sendKey(ctx, "Click", code)
		return s.keyErr(err)
	})
}

func (s *session) sendKey(ctx context.Context, cmd, code string) (*channel, error) {
	c, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	if wait := keyGap - time.Since(s.lastKey); !s.lastKey.IsZero() && wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.checkAudioKey(ctx, cmd, code); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var sent *channel // nil: it wasn't tried
	err = c.link.Send(ctx, func() error {
		sent = c
		err := c.send(remoteKey(cmd, code))
		s.lastKey = time.Now()
		return err
	})
	return sent, err
}

func remoteKey(cmd, code string) *jsonv.Object {
	return request("ms.remote.control", "Cmd", cmd, "DataOfCmd", code, "Option", "false", "TypeOfRemote", "SendRemoteKey")
}

// keyErr is a key that didn't go, said as samsungtv said it.
func (s *session) keyErr(err error) error {
	var re *remoteErr
	if !errors.As(err, &re) {
		return err // nil, or no TV set up (said as it is)
	}
	h := s.d.now()
	return device.Wrap(re.kind, fmt.Sprintf("TV at %s didn't take the key press (%s). Is it on and paired?", h, re.why), err)
}

// installedApps asks the TV for its list of apps (ed.installedApp.get), waiting up to
// appListWait for it among the other events it sends. listed is false when it said ms.error,
// or nothing in time; err is a connection that failed (and listed false).
func (s *session) installedApps(ctx context.Context) (apps []device.App, listed bool, err error) {
	c, err := s.open(ctx)
	if err != nil {
		return nil, false, err
	}
	if err := c.send(request("ms.channel.emit", "event", "ed.installedApp.get", "to", "host")); err != nil {
		return nil, false, err
	}
	end := time.Now().Add(appListWait)
	for {
		raw, err := c.next(ctx, time.Until(end))
		var re *remoteErr
		if errors.As(err, &re) && re.kind == device.ErrNoAnswer {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		v, err := jsonv.Load([]byte(raw))
		msg, ok := v.(*jsonv.Object)
		if err != nil || !ok {
			continue // not JSON (a binary frame, say), or not an event: not the answer
		}
		switch msg.Get("event") {
		case "ms.error": // this TV doesn't do it
			return nil, false, nil
		case "ed.installedApp.get":
			data, _ := msg.Get("data").(*jsonv.Object)
			if data == nil {
				return nil, false, nil
			}
			list, ok := data.Get("data").([]any)
			if !ok {
				return nil, false, nil
			}
			for _, a := range list {
				o, ok := a.(*jsonv.Object)
				if !ok || !jsonv.Truthy(o.Get("appId")) {
					continue
				}
				name := ""
				if jsonv.Truthy(o.Get("name")) {
					name = jsonv.Str(o.Get("name"))
				}
				apps = append(apps, device.App{ID: jsonv.Str(o.Get("appId")), Name: name})
			}
			return apps, len(apps) > 0, nil
		}
	}
}
