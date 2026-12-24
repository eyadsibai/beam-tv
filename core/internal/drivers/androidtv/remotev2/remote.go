package remotev2

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/pbwire"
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
	// VolumeReports counts what the TV said of its volume, the same level again too.
	VolumeReports int
	Device        DeviceInfo
	// Features is what both sides do (what this client asked for, and the TV has).
	Features int
	// The text field's counters, which text sent to it must carry.
	ImeCounter, FieldCounter int32
	// FieldSeen is whether the last field status advertises an editor.
	FieldSeen bool
	// FieldAnnounced distinguishes a lost editor from receivers that never report one.
	// FieldUpdated is when the last key-inject/show field status arrived, including
	// another show of the same field during an input-method handover.
	FieldAnnounced bool
	FieldUpdated   time.Time
}

// EventKind says what an Event is.
type EventKind int

// The events a remote connection reports, as the TV sends them.
const (
	EventPower       EventKind = iota + 1 // remote_start: On
	EventApp                              // remote_ime_key_inject: App
	EventVolume                           // remote_set_volume_level: Volume
	EventError                            // remote_error: Refused
	EventUnsupported                      // remote_configure without a feature Beam needs: Unsupported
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
	// Unsupported says what the TV can't take and what may help, in the library's fixed words
	Unsupported []string
}

// What a TV without a feature is said to lack, as androidtvremote2 logs it.
const (
	noKeys     = "Device doesn't support sending keys. " + clearStorage
	noAppLinks = "Device doesn't support sending app links. " + clearStorage

	clearStorage = "Try clearing the storage of the Android TV Remote Service system app. " +
		"On the Android TV device, go to Settings > Apps > See all apps > Show system apps. " +
		"Then, select Android TV Remote Service > Storage > Clear data/storage."
)

// RefusedLink says whether the event is the TV refusing to open an app link.
func (e Event) RefusedLink() bool {
	return e.Kind == EventError && slices.Contains(e.Refused, "remote_app_link_launch_request")
}

// Remote is a remote connection to a TV: its state as it tells it, and keys, links and
// text to send it. Its methods may be called from any goroutine.
type Remote struct {
	conn         net.Conn
	link         *keypress.Link // what's on its way on conn
	idle         time.Duration
	writeTimeout time.Duration // how long a message may take to go (the step timeout)
	on           func(Event)

	wmu sync.Mutex // one write at a time

	mu             sync.Mutex
	st             State
	started        bool // remote_start has come
	hasIme, hasFld bool // the IME counters came from the field's status (not a batch edit)
	err            error
	done           chan struct{}
	startedCh      chan struct{}
}

// RemoteAddr is the address of the established remote channel.
func (r *Remote) RemoteAddr() net.Addr {
	if r.conn == nil {
		return nil
	}
	return r.conn.RemoteAddr()
}

// Connect opens the remote channel on the TV's remote port (addr), answers the TV's setup
// as androidtvremote2 does, and returns once the TV says the remote has started (its
// remote_start, which says whether it's on). on, if not nil, is called with each Event,
// in order, on the connection's reader goroutine: it must not block for long, nor call
// Close.
//
// A TV that refuses the client's certificate (it was never paired, or has forgotten it)
// is ErrNotPaired: as the library takes any TLS error on connecting, or on a connection
// lost before remote_start, for "pair again". Not starting before ctx ends is ctx's error.
func (c *Client) Connect(ctx context.Context, addr string, on func(Event)) (*Remote, error) {
	if _, err := identityKey(c.Identity); err != nil {
		return nil, err
	}
	conn, err := c.dial(ctx, addr)
	if err != nil {
		if tlsError(err) {
			return nil, fmt.Errorf("%w: %v", ErrNotPaired, err)
		}
		return nil, err
	}
	r := newRemote(conn, c.idleTimeout(), c.stepTimeout(), on)
	select {
	case <-r.startedCh:
		return r, nil
	case <-r.done:
		err := r.Err()
		if tlsError(err) {
			return nil, fmt.Errorf("%w: %v", ErrNotPaired, err)
		}
		return nil, err
	case <-ctx.Done():
		r.Close()
		return nil, ctx.Err()
	}
}

// newRemote starts a Remote's reader on conn.
func newRemote(conn net.Conn, idle, write time.Duration, on func(Event)) *Remote {
	r := &Remote{conn: conn, link: keypress.NewLink(conn), idle: idle, writeTimeout: write, on: on, done: make(chan struct{}), startedCh: make(chan struct{}),
		st: State{Features: ClientFeatures}}
	go r.read()
	return r
}

// tlsError says whether err is TLS's, not the network's: an alert (a client certificate
// the TV doesn't know: in TLS 1.3 it comes on the first read), a record that isn't TLS, a
// certificate that can't be read. crypto/tls starts each with "tls: ", under the
// net.OpError of an alert. The library takes any of them (Python's ssl.SSLError) for
// "pair again"; a refused or reset connection, or a timeout, is the network's.
func tlsError(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if strings.HasPrefix(err.Error(), "tls: ") {
			return true
		}
	}
	return false
}

// Peer is the name and MAC address the TV's certificate on this connection gives
// (NameAndMAC), either "" when it has none.
func (r *Remote) Peer() (name, mac string) {
	tc, ok := r.conn.(*tls.Conn)
	if !ok {
		return "", ""
	}
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", ""
	}
	return NameAndMAC(certs[0])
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
	st.FieldSeen = r.hasFld
	return st
}

// Done is closed when the connection is over; Err then says why.
func (r *Remote) Done() <-chan struct{} { return r.done }

// Link is asked before a remote's key or text goes out.
func (r *Remote) Link() *keypress.Link { return r.link }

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
	return r.sendText(text, nil)
}

// ErrEditorChanged means the editor changed before an edit was sent.
var ErrEditorChanged = errors.New("the TV's text field changed while connecting; focus it and try again")

// SendTextToField checks the last observed field status while preparing one edit.
// A zero updated time selects the legacy fallback, allowed only while no field
// has been announced. A changed editor is refused, and edits are never retried.
// Connected remote typing uses SendText directly.
func (r *Remote) SendTextToField(text string, updated time.Time) error {
	return r.sendText(text, &updated)
}

func (r *Remote) sendText(text string, updated *time.Time) error {
	if text == "" {
		return errors.New("no text to send")
	}
	r.mu.Lock()
	if updated != nil {
		unchanged := r.hasFld && r.st.FieldUpdated == *updated
		if updated.IsZero() {
			unchanged = !r.st.FieldAnnounced
		}
		if !unchanged {
			r.mu.Unlock()
			return ErrEditorChanged
		}
	}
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
	r.conn.SetWriteDeadline(time.Now().Add(r.writeTimeout))
	if _, err := r.conn.Write(pbwire.AppendFrame(nil, msg)); err != nil {
		// a write that failed (or half went) leaves the stream unusable: end it, so Done
		// says so
		r.link.End()
		r.conn.Close()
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
		r.link.End()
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
			case tlsError(err):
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
		cfg, ok := sub(m, rmConfigure)
		if !ok {
			return nil, nil
		}
		info, ok := sub(cfg, 2)
		if !ok {
			return nil, nil
		}
		r.st.Device = DeviceInfo{Vendor: info.String(2), Model: info.String(1), AppVersion: info.String(6)}
		has := int(cfg.Int32(1))
		var lacks []string
		if has&FeatureKey == 0 {
			lacks = append(lacks, noKeys)
		}
		if has&FeatureAppLink == 0 {
			lacks = append(lacks, noAppLinks)
		}
		if lacks != nil {
			ev = &Event{Kind: EventUnsupported, Unsupported: lacks}
		}
		r.st.Features &= has
		return configureReply(r.st.Features), ev
	case m.Has(rmSetActive):
		return setActiveReply(r.st.Features), nil
	case m.Has(rmImeKeyInject):
		inj, ok := sub(m, rmImeKeyInject)
		if !ok {
			return nil, nil
		}
		app, ok := sub(inj, 1)
		if !ok {
			return nil, nil
		}
		field, ok := sub(inj, 2)
		if !ok {
			return nil, nil
		}
		r.st.App = app.String(12)
		r.st.ImeCounter, r.st.FieldCounter = app.Int32(1), field.Int32(1)
		r.hasIme, r.hasFld = r.st.ImeCounter != 0, r.st.FieldCounter != 0
		r.noteEditor()
		return nil, &Event{Kind: EventApp, App: r.st.App}
	case m.Has(rmImeShowRequest):
		show, ok := sub(m, rmImeShowRequest)
		if !ok {
			return nil, nil
		}
		if show.Has(2) {
			field, ok := sub(show, 2)
			if !ok {
				return nil, nil
			}
			r.st.FieldCounter, r.hasFld = field.Int32(1), true
			r.noteEditor()
		}
	case m.Has(rmImeBatchEdit):
		edit, ok := sub(m, rmImeBatchEdit)
		if !ok {
			return nil, nil
		}
		if !r.hasIme {
			r.st.ImeCounter = edit.Int32(1)
		}
		if !r.hasFld {
			r.st.FieldCounter = edit.Int32(2)
		}
	case m.Has(rmSetVolumeLevel):
		v, ok := sub(m, rmSetVolumeLevel)
		if !ok {
			return nil, nil
		}
		vol := Volume{Level: int(v.Uint(7)), Max: int(v.Uint(6)), Muted: v.Bool(8)}
		r.st.Volume = &vol
		r.st.VolumeReports++
		return nil, &Event{Kind: EventVolume, Volume: vol}
	case m.Has(rmStart):
		s, ok := sub(m, rmStart)
		if !ok {
			return nil, nil
		}
		r.st.On = s.Bool(1)
		if !r.started {
			r.started = true
			close(r.startedCh)
		}
		return nil, &Event{Kind: EventPower, On: r.st.On}
	case m.Has(rmPingRequest):
		p, ok := sub(m, rmPingRequest)
		if !ok {
			return nil, nil
		}
		return pingResponse(p.Int32(1)), nil
	case m.Has(rmError):
		e, ok := sub(m, rmError)
		if !ok {
			return nil, nil
		}
		inner, ok := sub(e, 2)
		if !ok {
			return nil, nil
		}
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

// noteEditor records a field announcement, with r.mu held.
func (r *Remote) noteEditor() {
	r.st.FieldAnnounced = r.st.FieldAnnounced || r.hasFld
	r.st.FieldUpdated = time.Now()
}

// sub is message field num of m, parsed (nil when it isn't there). ok is false when it
// doesn't parse: the library's ParseFromString fails on the whole message then, and the
// message is skipped.
func sub(m pbwire.Message, num int) (pbwire.Message, bool) {
	v, _, err := m.Message(num)
	return v, err == nil
}
