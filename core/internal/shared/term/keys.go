//go:build linux || darwin

package term

import (
	"bytes"
	"io"
	"os"
	"time"
	"unicode/utf8"
)

// Reading a terminal in raw mode as keys, however they come: several in one read (typed fast, or over
// a slow line), or one cut in two.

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

// Read is what one read of the terminal gave: its keys, and when they were pressed.
type Read struct {
	Keys []string
	At   time.Time
}

// Keys reads a terminal from now on, whatever its remote is doing.
type Keys struct {
	C       <-chan Read // closes at the end of the input, or when a read fails
	err     error
	release func()
	file    bool // in is one, so its reads can be ended
	quit    chan struct{}
	done    chan struct{}
}

// ReadKeys reads in's keys. waiting is when the first read's were pressed, for keys that were there
// before anybody read them (Waiting); zero for now.
func ReadKeys(in io.Reader, waiting time.Time) *Keys {
	ch := make(chan Read, 1024)
	_, file := in.(*os.File)
	in, release := Interruptible(in)
	k := &Keys{C: ch, release: release, file: file, quit: make(chan struct{}), done: make(chan struct{})}
	type read struct {
		b  []byte
		at time.Time
	}
	reads := make(chan read)
	go func() {
		defer close(k.done)
		defer close(reads)
		buf := make([]byte, 1024)
		for {
			n, err := in.Read(buf)
			at := time.Now()
			if !waiting.IsZero() {
				at, waiting = waiting, time.Time{}
			}
			if n > 0 {
				select {
				case reads <- read{bytes.Clone(buf[:n]), at}:
				case <-k.quit:
					return
				}
			}
			if err != nil {
				k.err = err
				return
			}
			if bytes.ContainsAny(buf[:n], "\x03\x04") {
				return // Ctrl-C and Ctrl-D end every remote: what comes after is the shell's
			}
		}
	}()
	go func() {
		defer close(ch)
		var split keyReader
		var last time.Time
		for {
			var expired <-chan time.Time
			if d := split.wait(); d > 0 {
				expired = time.After(d)
			}
			var keys []string
			select {
			case r, ok := <-reads:
				if !ok {
					return
				}
				keys, last = split.read(r.b), r.at
			case <-expired:
				keys = split.expire()
			}
			if len(keys) == 0 {
				continue
			}
			select {
			case ch <- Read{keys, last}:
			case <-k.quit:
				return
			}
		}
	}()
	return k
}

// Err is why the reading ended, once C is closed: nil after a Ctrl-C or Ctrl-D.
func (k *Keys) Err() error { return k.err }

// Stop ends the reading, and waits until it has: what's typed from then on is the shell's. (A read
// blocked on something other than a file isn't waited for.)
func (k *Keys) Stop() {
	close(k.quit)
	k.release()
	if k.file {
		<-k.done
	}
}

// Waiting is since when there's something to read on fd already; zero when there's nothing: then
// keys are pressed when they're read.
func Waiting(fd int, since time.Time) time.Time {
	if ready, err := Readable(fd, 0); err == nil && ready {
		return since
	}
	return time.Time{}
}
