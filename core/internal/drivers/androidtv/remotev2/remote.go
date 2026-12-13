package remotev2

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/pbwire"
)

var (
	// ErrClosed is a remote connection that's over: closed by either side, or (ErrIdle)
	// idle too long.
	ErrClosed = errors.New("the connection to the TV closed")
	// ErrIdle is a remote connection nothing came or went on for IdleTimeout. It is
	// ErrClosed.
	ErrIdle = fmt.Errorf("%w: idle", ErrClosed)
)

// Volume is the TV's volume, as it last said it.
type Volume struct {
	Level, Max int
	Muted      bool
}

// DeviceInfo is what the TV says it is, when the connection starts.
type DeviceInfo struct{ Vendor, Model, AppVersion string }

// State is what the TV has said on this connection. Until it has said a thing, that thing
// is its zero value: App "" and Volume nil until it says them.
type State struct {
	On     bool
	App    string // the package in front
	Volume *Volume
	Device DeviceInfo
	// Features is what both sides do (what this client asked for, and the TV has).
	Features int
	// The text field's counters, which text sent to it must carry.
	ImeCounter, FieldCounter int32
}

// EventKind says what an Event is.
type EventKind int

// The events a remote connection reports, as the TV sends them.
const (
	EventPower  EventKind = iota + 1 // remote_start: On
	EventApp                         // remote_ime_key_inject: App
	EventVolume                      // remote_set_volume_level: Volume
	EventError                       // remote_error: Refused
)

// Event is something the TV said. For an EventError, Refused names the request the TV
// refused by its field (remote_app_link_launch_request, say): what was in it (a link
// with a token in it, or text that was typed) is never kept.
type Event struct {
	Kind    EventKind
	On      bool
	App     string
	Volume  Volume
	Refused []string
}

// RefusedLink says whether the event is the TV refusing to open an app link.
func (e Event) RefusedLink() bool {
	return e.Kind == EventError && slices.Contains(e.Refused, "remote_app_link_launch_request")
}

// Remote is a remote connection to a TV: its state as it tells it, and keys, links and
// text to send it. Its methods may be called from any goroutine.
type Remote struct {
	conn net.Conn
	idle time.Duration
	on   func(Event)

	wmu sync.Mutex // one write at a time

	mu             sync.Mutex
	st             State
	started        bool // remote_start has come
	hasIme, hasFld bool // the IME counters came from the field's status (not a batch edit)
	err            error
	done           chan struct{}
	startedCh      chan struct{}
}

// Connect opens the remote channel on the TV's remote port (addr), answers the TV's setup
// as androidtvremote2 does, and returns once the TV says the remote has started (its
// remote_start, which says whether it's on). on, if not nil, is called with each Event,
// in order, on the connection's reader goroutine: it must not block for long, nor call
// Close.
//
// A TV that refuses the client's certificate (it was never paired, or has forgotten it)
// is ErrNotPaired. Not starting before ctx ends is ctx's error.
func (c *Client) Connect(ctx context.Context, addr string, on func(Event)) (*Remote, error) {
	if _, err := identityKey(c.Identity); err != nil {
		return nil, err
	}
	conn, err := c.dial(ctx, addr)
	if err != nil {
		if tlsRefused(err) {
			return nil, ErrNotPaired
		}
		return nil, err
	}
	idle := c.IdleTimeout
	if idle == 0 {
		idle = defaultIdleTimeout
	}
	r := newRemote(conn, idle, on)
	select {
	case <-r.startedCh:
		return r, nil
	case <-r.done:
		err := r.Err()
		if tlsRefused(err) {
			return nil, ErrNotPaired
		}
		return nil, err
	case <-ctx.Done():
		r.Close()
		return nil, ctx.Err()
	}
}

// newRemote starts a Remote's reader on conn.
func newRemote(conn net.Conn, idle time.Duration, on func(Event)) *Remote {
	r := &Remote{conn: conn, idle: idle, on: on, done: make(chan struct{}), startedCh: make(chan struct{}),
		st: State{Features: ClientFeatures}}
	go r.read()
	return r
}

// tlsRefused says whether err is the TV refusing the connection with a TLS alert (a
// client certificate it doesn't know: in TLS 1.3 the alert comes on the first read), which
// the library takes for "pair again".
func tlsRefused(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "remote error"
}

// State is what the TV has said so far.
func (r *Remote) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.st
	if st.Volume != nil {
		v := *st.Volume
		st.Volume = &v
	}
	return st
}

// Done is closed when the connection is over; Err then says why.
func (r *Remote) Done() <-chan struct{} { return r.done }

// Err is why the connection ended (ErrClosed, ErrIdle, or what reading failed with), or
// nil while it's open.
func (r *Remote) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// Close ends the connection, and waits for its reader to stop.
func (r *Remote) Close() error {
	r.conn.Close()
	<-r.done
	return nil
}

// SendKey presses a key.
func (r *Remote) SendKey(code KeyCode, dir Direction) error { return r.send(keyInject(code, dir)) }

// LaunchApp asks the TV to open an app link: a package (market://launch?id=<package>, as
// the library makes it) or a link an app on the TV opens. The TV answers only when it
// can't, with an EventError whose RefusedLink is true.
func (r *Remote) LaunchApp(link string) error { return r.send(appLinkLaunch(link)) }

// SendText puts text in the TV's focused text field, with the cursor after it, as the
// library's send_text: with the counters the TV last gave for the field.
func (r *Remote) SendText(text string) error {
	if text == "" {
		return errors.New("no text to send")
	}
	r.mu.Lock()
	ime, fld := r.st.ImeCounter, r.st.FieldCounter
	r.mu.Unlock()
	return r.send(imeBatchEdit(ime, fld, text))
}

func (r *Remote) send(msg []byte) error {
	select {
	case <-r.done:
		return ErrClosed
	default:
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.touch()
	r.conn.SetWriteDeadline(time.Now().Add(defaultStepTimeout))
	if _, err := r.conn.Write(pbwire.AppendFrame(nil, msg)); err != nil {
		return fmt.Errorf("%w: %v", ErrClosed, err)
	}
	return nil
}

// touch moves the idle deadline on: something came or went.
func (r *Remote) touch() {
	if r.idle > 0 {
		r.conn.SetReadDeadline(time.Now().Add(r.idle))
	}
}

// read is the connection's one reader: it answers the TV's setup and pings, keeps the
// state, and reports events, until the connection ends.
func (r *Remote) read() {
	br := bufio.NewReader(r.conn)
	var err error
	defer func() {
		r.mu.Lock()
		r.err = err
		r.mu.Unlock()
		r.conn.Close()
		close(r.done)
	}()
	for {
		r.touch()
		var raw []byte
		raw, err = pbwire.ReadFrame(br, maxFrame)
		if err != nil {
			var ne net.Error
			switch {
			case errors.As(err, &ne) && ne.Timeout():
				err = ErrIdle
			case errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF):
				err = ErrClosed
			case tlsRefused(err):
				// kept as it is: Connect says ErrNotPaired
			default:
				err = fmt.Errorf("%w: %v", ErrClosed, err)
			}
			return
		}
		m, perr := pbwire.Parse(raw)
		if perr != nil {
			continue // the library skips a message it can't parse
		}
		if reply, ev := r.handle(m); reply != nil || ev != nil {
			if reply != nil {
				if werr := r.send(reply); werr != nil {
					err = werr
					return
				}
			}
			if ev != nil && r.on != nil {
				r.on(*ev)
			}
		}
	}
}

// handle takes in one message from the TV, as the library's _handle_message: the reply it
// needs, if any, and the event it is, if any.
func (r *Remote) handle(m pbwire.Message) (reply []byte, ev *Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case m.Has(rmConfigure):
		cfg, _, _ := m.Message(rmConfigure)
		info, _, _ := cfg.Message(2)
		r.st.Device = DeviceInfo{Vendor: info.String(2), Model: info.String(1), AppVersion: info.String(6)}
		r.st.Features &= int(cfg.Int32(1))
		return configureReply(r.st.Features), nil
	case m.Has(rmSetActive):
		return setActiveReply(r.st.Features), nil
	case m.Has(rmImeKeyInject):
		inj, _, _ := m.Message(rmImeKeyInject)
		app, _, _ := inj.Message(1)
		field, _, _ := inj.Message(2)
		r.st.App = app.String(12)
		r.st.ImeCounter, r.st.FieldCounter = app.Int32(1), field.Int32(1)
		r.hasIme, r.hasFld = r.st.ImeCounter != 0, r.st.FieldCounter != 0
		return nil, &Event{Kind: EventApp, App: r.st.App}
	case m.Has(rmImeShowRequest):
		show, _, _ := m.Message(rmImeShowRequest)
		if field, ok, _ := show.Message(2); ok {
			r.st.FieldCounter, r.hasFld = field.Int32(1), true
		}
	case m.Has(rmImeBatchEdit):
		edit, _, _ := m.Message(rmImeBatchEdit)
		if !r.hasIme {
			r.st.ImeCounter = edit.Int32(1)
		}
		if !r.hasFld {
			r.st.FieldCounter = edit.Int32(2)
		}
	case m.Has(rmSetVolumeLevel):
		v, _, _ := m.Message(rmSetVolumeLevel)
		vol := Volume{Level: int(v.Uint(7)), Max: int(v.Uint(6)), Muted: v.Bool(8)}
		r.st.Volume = &vol
		return nil, &Event{Kind: EventVolume, Volume: vol}
	case m.Has(rmStart):
		s, _, _ := m.Message(rmStart)
		r.st.On = s.Bool(1)
		if !r.started {
			r.started = true
			close(r.startedCh)
		}
		return nil, &Event{Kind: EventPower, On: r.st.On}
	case m.Has(rmPingRequest):
		p, _, _ := m.Message(rmPingRequest)
		return pingResponse(p.Int32(1)), nil
	case m.Has(rmError):
		e, _, _ := m.Message(rmError)
		inner, _, _ := e.Message(2)
		var refused []string
		for _, f := range inner {
			if name, ok := remoteFieldNames[f.Num]; ok {
				refused = append(refused, name)
			}
		}
		return nil, &Event{Kind: EventError, Refused: refused}
	}
	return nil, nil
}
