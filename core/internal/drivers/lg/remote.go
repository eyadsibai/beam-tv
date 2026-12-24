package lg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/device"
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

// escWait is how long an Escape at the end of what was read waits for what may follow it
// (an arrow's sequence split over two reads, over SSH say) before it counts as the Escape
// key. Once ESC [ or ESC O has come, the sequence is waited for up to seqWait, then dropped.
const escWait, seqWait = 150 * time.Millisecond, time.Second

// waitFor is how long to wait for the rest of what's left over from a read.
func waitFor(rest []byte) time.Duration {
	if len(rest) > 1 && rest[0] == 0x1b && (rest[1] == '[' || rest[1] == 'O') {
		return seqWait
	}
	return escWait
}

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

// nextKey takes one key off the front of b (which isn't empty): an escape sequence
// (ESC [ ... final, or ESC O x), Escape and the character after it (Alt+key: a key
// nothing here knows, so it does nothing), a lone Escape, or one character; key is ""
// for bytes that are dropped (not UTF-8, or a sequence never finished). n is how many
// bytes it took, 0 when b ends in what may be the start of a longer key and more input
// may come.
func nextKey(b []byte, more bool) (key string, n int) {
	if b[0] == 0x1b {
		if len(b) == 1 {
			if more {
				return "", 0
			}
			return "\x1b", 1
		}
		switch b[1] {
		case '[':
			for i := 2; i < len(b); i++ {
				switch c := b[i]; {
				case c >= 0x20 && c <= 0x3f: // parameters and intermediates
					continue
				case c >= 0x40 && c <= 0x7e:
					return string(b[:i+1]), i + 1
				}
				return "", i // not a sequence after all: dropped, up to what broke it
			}
		case 'O':
			if len(b) > 2 {
				k := string(b[:3])
				if b[2] >= 'A' && b[2] <= 'D' { // the arrows in a terminal's application mode
					k = "\x1b[" + k[2:]
				}
				return k, 3
			}
		case 0x1b: // Escape, then another key that starts with one
			return "\x1b", 1
		default:
			if b[1] < 0x20 || b[1] == 0x7f { // Escape, then a control key (Ctrl-C, Enter, Tab, Backspace): never swallowed
				return "\x1b", 1
			}
			// Alt+key: Escape and a key that came with it in the same read
			// (keyReader keeps an Escape left alone at a read's end apart from the next read)
			_, size := utf8.DecodeRune(b[1:])
			if !utf8.FullRune(b[1:]) && more {
				return "", 0
			}
			return string(b[:1+size]), 1 + size
		}
		if more {
			return "", 0
		}
		return "", len(b) // a sequence that never finished: dropped
	}
	r, size := utf8.DecodeRune(b)
	if r == utf8.RuneError && size <= 1 {
		if more && !utf8.FullRune(b) {
			return "", 0
		}
		return "", 1
	}
	return string(b[:size]), size
}

// splitKeys splits what was read into keys. A key cut off at the end is left in rest,
// for the next read; with more false, nothing is.
func splitKeys(b []byte, more bool) (keys []string, rest []byte) {
	for len(b) > 0 {
		k, n := nextKey(b, more)
		if n == 0 {
			break
		}
		if k != "" {
			keys = append(keys, k)
		}
		b = b[n:]
	}
	return keys, b
}

// keyReader turns the terminal's reads into keys, keeping what a read cut off for the
// next one: Escape and a key are one (Alt+key) only when they came in one read; an
// Escape left alone at the end of a read is the Escape key, unless the next read goes on
// with a sequence ([ or O).
type keyReader struct{ pending []byte }

// read is the keys in what was just read (with what was left from before).
func (k *keyReader) read(b []byte) []string {
	var keys []string
	if len(k.pending) == 1 && k.pending[0] == 0x1b && len(b) > 0 && b[0] != '[' && b[0] != 'O' {
		keys, k.pending = []string{"\x1b"}, k.pending[:0]
	}
	return append(keys, k.split(append(k.pending, b...), true)...)
}

// expire is the keys in what was left, now that its wait is over (wait) and no more came.
func (k *keyReader) expire() []string { return k.split(k.pending, false) }

func (k *keyReader) split(b []byte, more bool) []string {
	keys, rest := splitKeys(b, more)
	k.pending = append(k.pending[:0:0], rest...)
	return keys
}

// wait is how long to wait for the rest of what's left, 0 when nothing is.
func (k *keyReader) wait() time.Duration {
	if len(k.pending) == 0 {
		return 0
	}
	return waitFor(k.pending)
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

// keys does what the keys read at once say, in order. Pointer moves in a row go as one
// move, and text typed (or pasted) in a row as one insert. quit is true at q, Ctrl-C or
// Ctrl-D. Called with mu held.
func (r *remote) keys(ctx context.Context, keys []string) (quit bool, err error) {
	dx, dy, text := 0, 0, ""
	flush := func() error {
		if dx != 0 || dy != 0 {
			if err := move(r.sock, dx, dy); err != nil {
				return err
			}
			dx, dy = 0, 0
		}
		if text != "" {
			t := text
			text = ""
			return r.send("ssap://com.webos.service.ime/insertText", map[string]any{"text": t, "replace": 0})
		}
		return nil
	}
	for _, k := range keys {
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
		if k == "\x03" || k == "\x04" {
			return true, nil
		}
		var err error
		switch {
		case r.mouse:
			switch k {
			case "\x1b[5~":
				err = scroll(r.sock, -3)
			case "\x1b[6~":
				err = scroll(r.sock, 3)
			case "\r", "\n", " ":
				err = click(r.sock)
			case "\x7f", "\x08":
				err = press(r.sock, "BACK")
			case "\x1b", "c":
				r.mouse = false
				r.modeLine()
			case "h":
				err = press(r.sock, "HOME")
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
				err = press(r.sock, remoteKeys[k])
			case "\r", "\n":
				err = r.send("ssap://com.webos.service.ime/sendEnterKey", nil)
			case "\x7f", "\x08":
				err = r.send("ssap://com.webos.service.ime/deleteCharacters", map[string]any{"count": 1})
			}
		case k == "q":
			return true, nil
		case k == "c":
			r.mouse = true
			r.modeLine()
			err = move(r.sock, 0, 0) // wakes the pointer so it shows up
		case remoteKeys[k] != "":
			audio := &session{tv: r.tv}
			err = audio.policyKey(ctx, remoteKeys[k], nil, func() error {
				return press(r.sock, remoteKeys[k])
			})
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

// termKeys reads the terminal's input as it comes, a read at a time, until stop closes
// or the input ends (the channel closes). done closes once it has stopped reading, so
// nothing it reads is lost to the shell after the remote.
func termKeys(fd int, stop <-chan struct{}) (keys <-chan []byte, done <-chan struct{}) {
	ch, fin := make(chan []byte), make(chan struct{})
	go func() {
		defer close(fin)
		defer close(ch)
		buf := make([]byte, 1024)
		for {
			select {
			case <-stop:
				return
			default:
			}
			ready, err := term.Readable(fd, 100*time.Millisecond)
			if err == syscall.EINTR {
				continue
			}
			if err != nil {
				return
			}
			if !ready {
				continue
			}
			n, err := syscall.Read(fd, buf)
			if err == syscall.EINTR || err == syscall.EAGAIN {
				continue
			}
			if err != nil || n <= 0 {
				return
			}
			select {
			case ch <- append([]byte(nil), buf[:n]...):
			case <-stop:
				return
			}
		}
	}()
	return ch, fin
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
	sock, err := tv.buttonsCtx(ctx)
	if err != nil {
		return err
	}
	pointer := watchPointer(sock)
	defer pointer.close()
	finishWatch := pointer.abortOnLoss(ctx, tv.ws, tv.done)
	defer finishWatch()
	r := &remote{tv: tv, sock: sock, out: out}
	if err := tv.subscribe("kbd", "ssap://com.webos.service.ime/registerRemoteKeyboard"); err != nil {
		return errLost{err}
	}
	raw := *old
	term.MakeRaw(&raw)
	if err := term.Set(uintptr(fd), &raw); err != nil {
		return errNoTerminal
	}
	stop := make(chan struct{})
	input, reading := termKeys(fd, stop)
	watching := make(chan struct{})
	defer func() {
		close(stop)
		<-reading  // nothing typed from here on is read by the remote
		<-watching // nor is a mode line shown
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
	return r.run(ctx, pointer, input)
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
func (r *remote) run(ctx context.Context, pointer *pointerWatch, input <-chan []byte) error {
	// the pointer socket's own reason is the one said when that went
	pointerLost := func() bool {
		select {
		case <-pointer.done:
			return true
		default:
			return false
		}
	}
	var kr keyReader
	var wait <-chan time.Time
	for {
		var keys []string
		var lost, eof bool
		select {
		case b, ok := <-input:
			eof = !ok
			if ok {
				keys = kr.read(b)
			}
		case <-wait:
			keys = kr.expire()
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
		wait = nil
		if d := kr.wait(); d > 0 {
			wait = time.After(d)
		}
		r.mu.Lock()
		quit, err := r.keys(ctx, keys)
		r.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err() // the press failed because the sockets were aborted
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
