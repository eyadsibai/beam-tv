package lg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// beam remote (lgtv remote before it): the remote in a terminal.

const remoteHelp = `remote: arrows move · Enter OK · Backspace back · h home · i info · s settings
        + / - volume · m mute · space pause · p play · Tab typing · c mouse · q quit
        Typing: when the TV shows its system keyboard, typing goes to it; Esc or Tab
        returns to remote keys. (Plex/YouTube/Prime/Shahid grids take arrow keys only.)
        Mouse: arrows move the pointer (Shift = faster), Enter/space click,
        PgUp/PgDn scroll, Backspace back, Esc or c returns. Ctrl-C quits.`

var remoteKeys = map[string]string{"\x1b[A": "UP", "\x1b[B": "DOWN", "\x1b[C": "RIGHT", "\x1b[D": "LEFT",
	"\r": "ENTER", "\n": "ENTER", "\x7f": "BACK", "\x08": "BACK", "h": "HOME",
	"i": "INFO", "s": "MENU", "+": "VOLUMEUP", "=": "VOLUMEUP", "-": "VOLUMEDOWN",
	"m": "MUTE", " ": "PAUSE", "p": "PLAY"}

// Mouse mode: arrows move the pointer this far; Shift+arrow (\x1b[1;2X) further.
const mouseStep, mouseFast = 30, 120

var mouseDirs = map[byte][2]int{'A': {0, -1}, 'B': {0, 1}, 'C': {1, 0}, 'D': {-1, 0}}

var errNoTerminal = errors.New("remote needs a terminal")

// isPrintable is str.isprintable.
func isPrintable(s string) bool {
	for _, r := range s {
		if r == ' ' {
			continue
		}
		if !unicode.IsPrint(r) || unicode.Is(unicode.Zs, r) {
			return false
		}
	}
	return true
}

// mouseMove is how far a key moves the pointer in mouse mode: a direction and a step.
func mouseMove(k string) (dir [2]int, step int, ok bool) {
	switch {
	case len(k) == 3 && k[:2] == "\x1b[":
		dir, ok = mouseDirs[k[2]]
		return dir, mouseStep, ok
	case len(k) == 6 && k[:5] == "\x1b[1;2":
		dir, ok = mouseDirs[k[5]]
		return dir, mouseFast, ok
	}
	return dir, 0, false
}

// remote is the terminal remote's state. mu guards the modes and what's written to out:
// the keys and the TV's keyboard both change them.
type remote struct {
	tv                        *TV
	sock                      *ws.Conn
	out                       io.Writer
	mu                        sync.Mutex
	typing, tvKeyboard, mouse bool
	n                         int
	presses                   *keypress.Presses
	pointer                   *pointerWatch // sock's
	unsent                    bool          // what was typed last couldn't be sent
}

func (r *remote) show(msg string) { fmt.Fprintf(r.out, "\r\x1b[K%s", msg) }

func (r *remote) modeLine() {
	switch {
	case r.mouse:
		r.show("🖱  mouse  (arrows move, Shift faster, Enter click, PgUp/PgDn scroll, Esc/c: remote keys)")
	case r.typing && r.tvKeyboard:
		r.show("⌨  typing on the TV  (Esc/Tab: remote keys)")
	case r.typing:
		r.show("⌨  typing, but no TV system keyboard is open (Plex/YouTube grids: use arrows)")
	default:
		r.show("🎮 remote keys")
	}
}

// send sends a request without waiting for its answer: only the keyboard watcher reads
// the connection.
func (r *remote) send(uri string, payload any) error {
	r.n++
	msg := map[string]any{"type": "request", "id": "rk" + strconv.Itoa(r.n), "uri": uri}
	if payload != nil {
		msg["payload"] = payload
	}
	return r.tv.send(msg)
}

// button does write, which sends ctx's press on the pointer socket: after what was typed, which goes
// over the other connection, and once the TV has shown that it's there.
func (r *remote) button(ctx context.Context, write func() error) error {
	if err := r.tv.link.Settled(ctx); err != nil {
		return err
	}
	if err := r.pointer.ready(ctx, r.tv.done); err != nil {
		return err
	}
	return r.pointer.link.Send(ctx, write)
}

// typed sends what types, after the keys before it.
func (r *remote) typed(ctx context.Context, uri string, payload any) error {
	ctx = r.presses.In(ctx)
	if err := r.pointer.link.Settled(ctx); err != nil {
		return err
	}
	err := r.tv.link.Send(ctx, func() error { return r.send(uri, payload) })
	r.unsent = err != nil
	return err
}

// keys does what the keys read at once say, in order. A key is dropped once it's too late to send
// it, but for those that type. Pointer moves in a row go as one move, and text typed (or pasted)
// in a row as one insert. quit is true at q, Ctrl-C or Ctrl-D. Called with mu held.
func (r *remote) keys(ctx context.Context, read term.Read) (quit bool, err error) {
	dx, dy, text := 0, 0, ""
	// pressed does send as a press of a key, made when it was read
	pressed := func(send func(context.Context) error) error {
		p := r.presses.At("key", read.At)
		defer p.Done()
		err := send(p.In(ctx))
		if errors.Is(err, device.ErrVolumePolicy) && p.Late() {
			return keypress.ErrLate // that's what was said
		}
		return err
	}
	// button is pressed for what goes straight to the pointer socket
	button := func(send func() error) error {
		return pressed(func(ctx context.Context) error { return r.button(ctx, send) })
	}
	flush := func() error {
		if dx != 0 || dy != 0 {
			by := [2]int{dx, dy}
			dx, dy = 0, 0
			if err := button(func() error { return move(r.sock, by[0], by[1]) }); err != nil && !errors.Is(err, keypress.ErrLate) {
				return err
			}
		}
		if text != "" {
			t := text
			text = ""
			return r.typed(ctx, "ssap://com.webos.service.ime/insertText", map[string]any{"text": t, "replace": 0})
		}
		return nil
	}
	for _, k := range read.Keys {
		if r.mouse {
			if d, step, ok := mouseMove(k); ok {
				dx, dy = dx+d[0]*step, dy+d[1]*step
				continue
			}
		} else if r.typing && k != "\t" && isPrintable(k) {
			text += k
			continue
		}
		if err := flush(); err != nil {
			return false, err
		}
		if k == "\x03" && demomode.Active() != nil {
			return true, demomode.ErrInterrupted
		}
		if k == "\x03" || k == "\x04" {
			return true, nil
		}
		var err error
		switch {
		case r.mouse:
			switch k {
			case "\x1b[5~":
				err = button(func() error { return scroll(r.sock, -3) })
			case "\x1b[6~":
				err = button(func() error { return scroll(r.sock, 3) })
			case "\r", "\n", " ":
				err = button(func() error { return click(r.sock) })
			case "\x7f", "\x08":
				err = button(func() error { return press(r.sock, "BACK") })
			case "\x1b", "c":
				r.mouse = false
				r.modeLine()
			case "h":
				err = button(func() error { return press(r.sock, "HOME") })
			}
		case k == "\t":
			r.typing = !r.typing
			r.modeLine()
		case r.typing:
			switch k {
			case "\x1b":
				r.typing = false
				r.modeLine()
			case "\x1b[A", "\x1b[B", "\x1b[C", "\x1b[D":
				err = button(func() error { return press(r.sock, remoteKeys[k]) })
			case "\r", "\n":
				err = r.typed(ctx, "ssap://com.webos.service.ime/sendEnterKey", nil)
			case "\x7f", "\x08":
				err = r.typed(ctx, "ssap://com.webos.service.ime/deleteCharacters", map[string]any{"count": 1})
			}
		case k == "q":
			return true, nil
		case k == "c":
			r.mouse = true
			r.modeLine()
			err = move(r.sock, 0, 0) // wakes the pointer so it shows up
		case remoteKeys[k] != "":
			audio := &session{tv: r.tv}
			err = pressed(func(ctx context.Context) error {
				return audio.policyKey(ctx, remoteKeys[k], nil, func() error {
					return r.button(ctx, func() error { return press(r.sock, remoteKeys[k]) })
				})
			})
		}
		if errors.Is(err, keypress.ErrLate) {
			continue // said already
		}
		if errors.Is(err, device.ErrVolumePolicy) || errors.Is(err, device.ErrUnreachable) {
			select {
			case <-r.tv.done: // that's why the level wasn't known: the limits refused nothing
				return false, r.tv.gone()
			default:
			}
		}
		if errors.Is(err, device.ErrVolumePolicy) {
			r.show(err.Error())
			continue
		}
		if err != nil {
			return false, err
		}
	}
	return false, flush()
}

// gone is the error for a connection to the TV that has ended: "lost the connection to
// the TV", and why, when the TV didn't just close it.
func (tv *TV) gone() errTVGone { return connectionGone(tv.readErr) }

// runRemote is the remote on an open connection: keys from tty, in raw mode until it
// ends; what it shows to out. It ends on q, Ctrl-C or Ctrl-D (nil), when ctx is done
// (ctx.Err()), or when the TV goes away, idle or not (errTVGone), and puts the terminal
// back each time.
func runRemote(ctx context.Context, tv *TV, tty *os.File, out io.Writer) error {
	fd := int(tty.Fd())
	old, err := term.Get(uintptr(fd))
	if err != nil {
		return errNoTerminal
	}
	fmt.Fprintln(out, remoteHelp)
	r := &remote{tv: tv, out: out}
	r.presses = keypress.New(func(string) { r.show(keypress.ErrLate.Error()) })
	defer r.presses.End()
	connected := keypress.Opening(r.presses.In(ctx)) // since tv.began
	sock, err := tv.buttonsCtx(ctx)
	if err != nil {
		return err
	}
	pointer := watchPointer(sock)
	defer pointer.close()
	finishWatch := pointer.abortOnLoss(ctx, tv.ws, tv.done)
	defer finishWatch()
	r.sock, r.pointer = sock, pointer
	if err := tv.subscribe("kbd", "ssap://com.webos.service.ime/registerRemoteKeyboard"); err != nil {
		return errLost{err}
	}
	raw := *old
	term.MakeRaw(&raw)
	if err := term.Set(uintptr(fd), &raw); err != nil {
		return errNoTerminal
	}
	stop := make(chan struct{})
	connected()
	input := term.ReadKeys(tty, term.Waiting(fd, tv.began)) // what was typed while it connected is as old as that
	watching := make(chan struct{})
	defer func() {
		close(stop)
		input.Stop() // nothing typed from here on is read by the remote
		<-watching   // nor is a mode line shown
		r.mu.Lock()
		defer r.mu.Unlock()
		term.Set(uintptr(fd), old)
		fmt.Fprintln(out)
	}()
	go func() {
		defer close(watching)
		r.followKeyboard(stop)
	}()
	r.mu.Lock()
	r.modeLine()
	r.mu.Unlock()
	err = r.run(ctx, pointer, input)
	return keypress.Ended(err, ctx.Err() == nil && (r.unsent || tv.link.TextLost()))
}

// followKeyboard follows the TV's keyboard until stop closes or the TV goes: typing mode
// switches on when it opens, off when it closes.
func (r *remote) followKeyboard(stop <-chan struct{}) {
	for {
		select {
		case msg := <-r.tv.events:
			focus, ok := keyboardFocus(msg, "kbd")
			if !ok {
				continue
			}
			r.mu.Lock()
			if focus != r.tvKeyboard {
				r.tvKeyboard, r.typing = focus, focus
				if !r.mouse {
					r.modeLine()
				}
			}
			r.mu.Unlock()
		case <-r.tv.done:
			return
		case <-stop:
			return
		}
	}
}

// run does what's typed until one of runRemote's ends, which it returns.
func (r *remote) run(ctx context.Context, pointer *pointerWatch, input *term.Keys) error {
	// the pointer socket's own reason is the one said when that went
	pointerLost := func() bool {
		select {
		case <-pointer.done:
			return true
		default:
			return false
		}
	}
	for {
		var read term.Read
		var lost, eof bool
		select {
		case k, ok := <-input.C:
			read, eof = k, !ok
		case <-r.tv.done:
			lost = true
		case <-pointer.done:
			lost = true
		case <-ctx.Done():
			return ctx.Err()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if eof {
			return nil
		}
		if lost && pointerLost() {
			return pointer.gone()
		}
		if lost {
			return r.tv.gone()
		}
		r.mu.Lock()
		quit, err := r.keys(ctx, read)
		r.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err() // the press failed because the sockets were aborted
		}
		if errors.Is(err, demomode.ErrInterrupted) {
			return err
		}
		if err != nil && pointerLost() {
			return pointer.gone()
		}
		if err != nil {
			return errLost{err}
		}
		if quit {
			return nil
		}
	}
}
