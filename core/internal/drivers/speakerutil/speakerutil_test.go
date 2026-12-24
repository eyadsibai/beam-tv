package speakerutil

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

func TestCheckHost(t *testing.T) {
	// as Python's ipaddress writes an address, and check_host's rule for a name
	for in, want := range map[string]string{"192.0.2.1": "192.0.2.1", "FE80::1": "fe80::1", "fe80::1%eth0": "fe80::1%eth0",
		"2001:db8:0:0:1:0:0:1": "2001:db8::1:0:0:1", "1:2:3:4:5:6:0:8": "1:2:3:4:5:6:0:8", "::ffff:192.0.2.1": "::ffff:192.0.2.1",
		"den.local": "den.local", "01.2.3.4": "01.2.3.4", "a-b.": "a-b.", strings.Repeat("x", 253): strings.Repeat("x", 253)} {
		if got, err := CheckHost(in); err != nil || got != want {
			t.Errorf("CheckHost(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "-x", ".x", "a..b", "a_b", "a/b", "a@b", "a?b", "a b", "é", "127.0.0.1:80", "[::1]", "x\n",
		strings.Repeat("x", 254)} {
		if got, err := CheckHost(in); !errors.Is(err, device.ErrCantDo) {
			t.Errorf("CheckHost(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := CheckHost("a'b"); err.Error() != `not a host name or IP address: "a'b"` {
		t.Errorf("%v", err)
	}
}

func TestPort(t *testing.T) {
	port := func(s string) (int, error) {
		return Port(device.SpeakerConfig{Fields: map[string]string{"port": s}}, 1255)
	}
	for in, want := range map[string]int{"": 1255, "1": 1, "65535": 65535, "0080": 80, "٣٤٥": 345} {
		if got, err := port(in); err != nil || got != want {
			t.Errorf("port %q = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"0", "65536", "-1", "+80", "1_0", "x", "8 0", " 80", "²", "99999999999999999999999", "18446744073709551696"} {
		if got, err := port(in); err == nil || !strings.HasPrefix(err.Error(), "not a port: '") {
			t.Errorf("port %q = %d, %v", in, got, err)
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

func TestWhyAndTimedOut(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	if why, ok := Why(refused); !ok || why != "Connection refused" || TimedOut(refused) {
		t.Errorf("refused: %q %v %v", why, ok, TimedOut(refused))
	}
	if _, ok := Why(errors.New("device text")); ok {
		t.Error("any error is the system's")
	}
	for _, err := range []error{context.DeadlineExceeded, os.ErrDeadlineExceeded,
		&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ETIMEDOUT)}} {
		if !TimedOut(err) {
			t.Errorf("%v isn't a timeout", err)
		}
	}
	// a name that doesn't resolve isn't one, even when the resolver timed out: Python's
	// gaierror isn't a TimeoutError
	if dns := (&net.DNSError{IsTimeout: true}); TimedOut(dns) {
		t.Error("a failed lookup is a timeout")
	}
}

func TestFirstLine(t *testing.T) {
	for _, c := range []struct {
		reads []string
		want  string
	}{
		{nil, ""},
		{[]string{"ICY 2", "00\r\nsecret"}, "ICY 200\r\n"},
		{[]string{"\nsecond\n", "third"}, "\n"},
		{[]string{"\xe9", "x"}, "\u00e9x"},
		{[]string{strings.Repeat("x", 60000), strings.Repeat("y", 60000), "z"}, strings.Repeat("x", 60000) + strings.Repeat("y", StatusLineLimit+1-60000)},
	} {
		var f FirstLine
		for _, r := range c.reads {
			f.add([]byte(r), nil)
		}
		if got := f.Line(); got != c.want {
			t.Errorf("%.20q: %.40q (%d), want %.40q", c.reads, got, len(got), c.want)
		}
	}
}

func TestLost(t *testing.T) {
	var f FirstLine
	f.add([]byte("x"), io.EOF)
	if f.Lost() != nil {
		t.Errorf("hanging up is %v", f.Lost())
	}
	f.add(nil, syscall.ECONNRESET)
	f.add(nil, io.EOF)
	if f.Lost() != syscall.ECONNRESET {
		t.Errorf("lost: %v", f.Lost())
	}
}

// Straight to the speaker, on a connection of its own, and the reply as it was sent.
func TestTransport(t *testing.T) {
	tr := Transport(context.Background(), nil, &FirstLine{})
	if tr.Proxy != nil || !tr.DisableKeepAlives || !tr.DisableCompression {
		t.Errorf("a proxy %v, DisableKeepAlives %v, DisableCompression %v", tr.Proxy != nil, tr.DisableKeepAlives, tr.DisableCompression)
	}
}

// A lookup that ran out of the call's time is that, not a name that can't be resolved.
func TestTransportOutOfTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	tr := Transport(ctx, func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	}, &FirstLine{})
	req, _ := http.NewRequest("GET", "http://den.local/", nil) // without ctx: its own end isn't what's tested
	if _, err := tr.RoundTrip(req); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
}

func TestJSONObject(t *testing.T) {
	long := strings.Repeat("1", textfmt.MaxIntDigits)
	for _, in := range []string{`{"a": 1}`, `{"a": [{"b": -` + long + `}]}`, `{"a": 1` + long + `.5}`, "\xef\xbb\xbf{\"a\": 1} \n"} {
		if o := JSONObject([]byte(in)); !o.Has("a") {
			t.Errorf("%q: %v", in, o)
		}
	}
	for _, in := range []string{`{"a": 1` + long + `}`, `{"a": [{"b": -1` + long + `}]}`, "", "[]", "null", "{", `{"a": 1} x`, `{"a": NaN}`, `{"a": Infinity}`, "{\x00\"\x00a\x00\"\x00:\x001\x00}\x00", "{\"a\": \"\xff\"}"} {
		if o := JSONObject([]byte(in)); o != nil {
			t.Errorf("%q: %v", in, o)
		}
	}
}
