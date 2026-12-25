package textfmt

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
	"testing"
)

func TestDecodeIgnore(t *testing.T) {
	for in, want := range map[string]string{"ok": "ok", "a\xe2\x82b": "ab", "\xff\xfeA\xed\xa0\x80": "A", "\xc3\xa9": "\u00e9"} {
		if got := DecodeIgnore([]byte(in)); got != want {
			t.Errorf("DecodeIgnore(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDigitValue(t *testing.T) {
	for r, want := range map[rune]int{'0': 0, '9': 9, '\u0665': 5, '\u0966': 0, '\U0001D7D9': 1, 'a': -1, '\u00b2': -1} {
		if got := DigitValue(r); got != want {
			t.Errorf("DigitValue(%q) = %d, want %d", r, got, want)
		}
	}
}

// An errno, even ETIMEDOUT, and a failed lookup, even one that timed out, are named as
// Python names them; only a deadline is "timed out".
func TestOSErrorTimeouts(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ETIMEDOUT)},
			fmt.Sprintf("[Errno %d] %s", int(syscall.ETIMEDOUT), Strerror(syscall.ETIMEDOUT))},
		{&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
			fmt.Sprintf("[Errno %d] %s", int(syscall.ECONNREFUSED), Strerror(syscall.ECONNREFUSED))},
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "timed out"},
	}
	if runtime.GOOS != "darwin" {
		cases = append(cases, struct {
			err  error
			want string
		}{&net.DNSError{IsTimeout: true}, "[Errno -3] Temporary failure in name resolution"})
	}
	for _, c := range cases {
		if got, ok := OSError(c.err); !ok || got != c.want {
			t.Errorf("%v: %q, %v; want %q", c.err, got, ok, c.want)
		}
	}
}

func TestDecodeReplace(t *testing.T) {
	// as Python's errors="replace": one U+FFFD for each bad byte, or for the start of a
	// character that's cut short
	for in, want := range map[string]string{"a\xffb": "a\ufffdb", "\xe2\x82": "\ufffd", "\xe2\x82x": "\ufffdx",
		"\xf0\x9f\x98": "\ufffd", "\xed\xa0\x80": "\ufffd\ufffd\ufffd", "\xc0\xaf": "\ufffd\ufffd",
		"\xe0\x80\x80": "\ufffd\ufffd\ufffd", "\xf4\x90\x80\x80": "\ufffd\ufffd\ufffd\ufffd", "\xc3\xa9\x80": "\u00e9\ufffd"} {
		if got := DecodeReplace([]byte(in)); got != want {
			t.Errorf("DecodeReplace(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{"plain": "plain", " a\n\t b\u2028c\u0085d\u00a0e\u200b ": "a b c d e",
		"\x1b]0;x\x07": "]0;x", "": "", "a \x1b b": "a  b", "日本 é": "日本 é"} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}
