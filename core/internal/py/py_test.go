package py

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// The inputs every helper is checked on, against CPython itself when python3 is here.
var samples = []string{
	"", "a", "it's", `say "hi"`, `both ' and "`, "tab\there", "nl\n", "\x00\x1f\x7f", "caf\u00e9", "\u00ad\u200b",
	"\U0001f4fa tv", "\u0130STANBUL", "\u039f\u0394\u039f\u03a3 \u03a3", "  spaced\u3000", "a\x1cb\x1dc\u0085d\u2028e\r\nf\rg",
	"a@b%c+d=e:f,g.h/i-j_k", "x y", "\u0665\u0660", "\u00b2",
	"\u00aa\u03a3", "A\u03a3\u2018A", "A\u03a3\u2019A", "A\u03a3\u0387A", "\u00ba\u03a3 x", "A\u03a3\uff0eA",
}

var urls = [][2]string{
	{"http://192.0.2.10:1234/desc.xml", "/upnp/control/AVTransport1"},
	{"http://192.0.2.10:1234/a/b/desc.xml", "ctl/rc"},
	{"http://192.0.2.10:1234/a/b/desc.xml", "../ctl"},
	{"http://192.0.2.10:1234/a/b/", "./x/../y/."},
	{"http://192.0.2.10/desc.xml", "http://192.0.2.99/ctl"},
	{"http://192.0.2.10/desc.xml", "//other/ctl"},
	{"http://192.0.2.10/desc.xml?q=1#f", ""},
	{"http://192.0.2.10/desc.xml?q=1#f", "?z"},
	{"http://192.0.2.10/desc.xml", "#frag"},
	{"HTTP://TV.Lan:80/d.xml", "ctl"},
	{"http://[fe80::1%25eth0]:80/d", "c"},
	{"http://user:pw@TV:1/d", "/c"},
	{"https://tv.lan/d.xml", "file:///etc/passwd"},
	{"http://tv/d", "ftp://tv/x"},
	{"http://tv/a/b/c", "../../../../x"},
	{"http://tv", "x"},
	{"  http://tv/\td", "x\ny"},
	{"http://[::1]:80/x", "y"},
	{"http://[1.2.3.4]/x", "y"},
	{"http://[bad/x", "y"},
}

func python(t *testing.T, script string, input any) []any {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to compare with")
	}
	in, _ := json.Marshal(input)
	cmd := exec.Command(py, "-I", "-c", script)
	cmd.Stdin = strings.NewReader(string(in))
	outb, err := cmd.Output()
	if err != nil {
		t.Fatalf("python3: %v", err)
	}
	var out []any
	if err := json.Unmarshal(outb, &out); err != nil {
		t.Fatalf("python3 output: %v: %s", err, outb)
	}
	return out
}

func TestTextHelpersMatchPython(t *testing.T) {
	want := python(t, `
import json, shlex, sys, urllib.parse, os.path
out = []
for s in json.load(sys.stdin):
    out.append([s.strip(), s.rstrip(), s.split(), s.splitlines(), s.lower(), repr(s), shlex.quote(s),
                json.dumps(s), urllib.parse.quote(s), list(os.path.splitext(s)), s.isdigit() and s.isdecimal()])
print(json.dumps(out))`, samples)
	for i, s := range samples {
		root, ext := Splitext(s)
		fields := Fields(s)
		if fields == nil {
			fields = []string{}
		}
		lines := SplitLines(s)
		if lines == nil {
			lines = []string{}
		}
		got := []any{Strip(s), RStrip(s), fields, lines, Lower(s), Repr(s), ShellQuote(s), DumpsString(s), Quote(s),
			[]string{root, ext}, IsDigits(s)}
		gotJSON, _ := json.Marshal(got)
		var g any
		json.Unmarshal(gotJSON, &g)
		if !reflect.DeepEqual(g, want[i]) {
			t.Errorf("%q:\n go     %v\n python %v", s, g, want[i])
		}
	}
}

func TestURLHelpersMatchPython(t *testing.T) {
	want := python(t, `
import json, sys, urllib.parse as u
out = []
for base, ref in json.load(sys.stdin):
    try:
        joined = u.urljoin(base, ref)
    except ValueError:
        joined = None
    try:
        p = u.urlsplit(base)
        split = [p.scheme, p.netloc, p.path, p.query, p.fragment, p.hostname or ""]
    except ValueError:
        split = None
    out.append([joined, split])
print(json.dumps(out))`, urls)
	for i, c := range urls {
		var joined, split any
		if j, err := Join(c[0], c[1]); err == nil {
			joined = j
		}
		if u, err := SplitURL(c[0]); err == nil {
			split = []any{u.Scheme, u.Netloc, u.Path, u.Query, u.Fragment, u.Hostname()}
		}
		got := []any{joined, split}
		gotJSON, _ := json.Marshal(got)
		var g any
		json.Unmarshal(gotJSON, &g)
		if !reflect.DeepEqual(g, want[i]) {
			t.Errorf("%q:\n go     %v\n python %v", c, g, want[i])
		}
	}
}

// Every character past ASCII, in a host, as urlsplit takes it.
func TestCheckNetlocMatchesPython(t *testing.T) {
	var hosts []string
	for c := rune(0x80); c <= 0x10ffff; c++ {
		if c < 0xd800 || c > 0xdfff {
			hosts = append(hosts, "a"+string(c)+"b")
		}
	}
	want := python(t, `
import json, sys, urllib.parse as u
out = []
for host in json.load(sys.stdin):
    try:
        u.urlsplit("http://" + host + "/")
        out.append(True)
    except ValueError:
        out.append(False)
print(json.dumps(out))`, hosts)
	for i, host := range hosts {
		if got := CheckNetloc(host) == nil; got != want[i] {
			t.Errorf("%q: %v, python %v", host, got, want[i])
		}
	}
}

func TestCheckNetloc(t *testing.T) {
	for host, ok := range map[string]bool{"x\uff0fy": false, "a\u2100b": false, "\ufe6bx": false, "b\u00fccher.de": true,
		"tv.local:8080": true, "user@host": true, "": true} {
		if err := CheckNetloc(host); (err == nil) != ok {
			t.Errorf("%q: %v", host, err)
		}
	}
}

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
