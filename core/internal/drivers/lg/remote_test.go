package lg

import (
	"context"
	"net"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// What a terminal sends doesn't keep to one key a read: keys come several to a read, and
// a sequence can be cut between two.
func TestSplitKeys(t *testing.T) {
	for _, c := range []struct {
		in   string
		more bool
		keys []string
		rest string
	}{
		{"\x1b[A\x1b[A", true, []string{"\x1b[A", "\x1b[A"}, ""},
		{"q", true, []string{"q"}, ""},
		{"h\x1b[B+", true, []string{"h", "\x1b[B", "+"}, ""},
		{"\x1b", true, nil, "\x1b"},                    // maybe an arrow's start: wait
		{"\x1b", false, []string{"\x1b"}, ""},          // nothing came: the Escape key
		{"\x1b[", true, nil, "\x1b["},                  // cut after the bracket
		{"\x1b[1;2", true, nil, "\x1b[1;2"},            // and in a Shift+arrow
		{"\x1b[1;2C", true, []string{"\x1b[1;2C"}, ""}, // Shift+arrow
		{"\x1b[5~\x1b[6~", true, []string{"\x1b[5~", "\x1b[6~"}, ""},
		{"\x1bOA", true, []string{"\x1b[A"}, ""},         // an arrow in application mode
		{"\x1bc", true, []string{"\x1bc"}, ""},           // Alt+c: one key, not Escape then c
		{"\x1bq", true, []string{"\x1bq"}, ""},           // Alt+q doesn't quit
		{"\x1b\x7f", true, []string{"\x1b", "\x7f"}, ""}, // Escape, then Backspace: not swallowed
		{"\x1b\xc3", true, nil, "\x1b\xc3"},              // Alt+é, cut in two
		{"\x1b\xc3\xa9", true, []string{"\x1bé"}, ""},
		{"\x1b\x1b[D", true, []string{"\x1b", "\x1b[D"}, ""},
		{"\x1b[\x03", true, []string{"\x03"}, ""}, // a broken sequence is dropped
		{"\x1b[1;", false, nil, ""},               // and one never finished too
		{"\x1bO", false, nil, ""},
		{"héllo", true, []string{"h", "é", "l", "l", "o"}, ""},
		{"h\xc3", true, []string{"h"}, "\xc3"},   // a character cut in two
		{"h\xc3", false, []string{"h"}, ""},      // and never finished: dropped
		{"a\xffb", true, []string{"a", "b"}, ""}, // not UTF-8: dropped
		{"\r\x7f\t", true, []string{"\r", "\x7f", "\t"}, ""},
	} {
		keys, rest := splitKeys([]byte(c.in), c.more)
		if !reflect.DeepEqual(keys, c.keys) || string(rest) != c.rest {
			t.Errorf("splitKeys(%q, %v) = %q %q, want %q %q", c.in, c.more, keys, rest, c.keys, c.rest)
		}
	}
	// what's left joins what comes next
	keys, rest := splitKeys([]byte("\x1b[1;2"), true)
	keys2, _ := splitKeys(append(rest, "A"...), true)
	if len(keys) != 0 || !reflect.DeepEqual(keys2, []string{"\x1b[1;2A"}) {
		t.Errorf("a sequence over two reads: %q then %q", keys, keys2)
	}
}

// Escape and a key are Alt+key only when they come in one read: an Escape left alone at
// the end of one read is the Escape key, unless the next read goes on with [ or O.
func TestKeyReaderAcrossReads(t *testing.T) {
	for _, c := range []struct {
		reads []string
		keys  []string
	}{
		{[]string{"\x1b", "\x03"}, []string{"\x1b", "\x03"}}, // Esc, then Ctrl-C: still quits
		{[]string{"\x1b", "m"}, []string{"\x1b", "m"}},       // Esc, then m
		{[]string{"\x1b", "q"}, []string{"\x1b", "q"}},
		{[]string{"\x1bq"}, []string{"\x1bq"}},       // Alt+q, in one read
		{[]string{"\x1b", "[A"}, []string{"\x1b[A"}}, // an arrow split after its Escape
		{[]string{"\x1b", "OB"}, []string{"\x1b[B"}},
		{[]string{"\x1b[", "1;2", "C"}, []string{"\x1b[1;2C"}},
		{[]string{"\x1b", "\x1b[D"}, []string{"\x1b", "\x1b[D"}},
		{[]string{"h\xc3", "\xa9"}, []string{"h", "é"}},
		{[]string{"\x1b\x03"}, []string{"\x1b", "\x03"}}, // never swallowed, even in one read
		{[]string{"\x1b\x04"}, []string{"\x1b", "\x04"}},
		{[]string{"\x1b\r"}, []string{"\x1b", "\r"}},
		{[]string{"\x1b\x7f"}, []string{"\x1b", "\x7f"}}, // Escape, then Backspace, in one read
	} {
		var k keyReader
		var got []string
		for _, r := range c.reads {
			got = append(got, k.read([]byte(r))...)
		}
		got = append(got, k.expire()...)
		if !reflect.DeepEqual(got, c.keys) {
			t.Errorf("reads %q: keys %q, want %q", c.reads, got, c.keys)
		}
	}
	var k keyReader
	if keys := k.read([]byte("\x1b")); len(keys) != 0 || k.wait() != escWait {
		t.Errorf("a lone Escape: %q, wait %v", keys, k.wait())
	}
	if keys := k.expire(); !reflect.DeepEqual(keys, []string{"\x1b"}) || k.wait() != 0 {
		t.Errorf("its wait over: %q, wait %v", keys, k.wait())
	}
}

// Once ESC [ or ESC O has come, the rest is waited for longer than a lone Escape is.
func TestWaitFor(t *testing.T) {
	if waitFor([]byte("\x1b")) != escWait || waitFor([]byte("\xc3")) != escWait ||
		waitFor([]byte("\x1b[1;2")) != seqWait || waitFor([]byte("\x1bO")) != seqWait || escWait < 100*time.Millisecond {
		t.Error("waits")
	}
}

// Alt+key does nothing: not Escape and then the key (Alt+q mustn't quit, Alt+h press
// HOME, or Alt+é leave typing).
func TestAltKeysDoNothing(t *testing.T) {
	r, pointer, ssap := fakeRemote(t)
	keys, _ := splitKeys([]byte("\x1bq\x1bh\x1bc"), false)
	if quit, err := r.keys(context.Background(), keys); quit || err != nil || r.mouse {
		t.Fatal(quit, err, r.mouse)
	}
	r.typing = true
	keys, _ = splitKeys([]byte("\x1bé"), false)
	if quit, err := r.keys(context.Background(), keys); quit || err != nil || !r.typing {
		t.Fatal(quit, err, r.typing)
	}
	time.Sleep(200 * time.Millisecond)
	if m := pointer.Messages(); len(m) != 0 {
		t.Errorf("pointer socket got %q", m)
	}
	if m := ssap.Messages(); len(m) != 0 {
		t.Errorf("TV got %q", m)
	}
}

// fakeRemote is a remote whose pointer socket and SSAP connection are test servers: the
// keys' effects are what they receive.
func fakeRemote(t *testing.T) (r *remote, pointer, ssap *wstest.Server) {
	t.Helper()
	pointer = wstest.New(t, func(c *wstest.Conn, text string) {})
	ssap = wstest.New(t, func(c *wstest.Conn, text string) {})
	dial := func(s *wstest.Server) *ws.Conn {
		c, err := ws.Dial(context.Background(), s.WSURL())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Abort)
		return c
	}
	var out strings.Builder
	return &remote{tv: &TV{ws: dial(ssap)}, sock: dial(pointer), out: &out}, pointer, ssap
}

func waitMessages(t *testing.T, s *wstest.Server, n int) []string {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if m := s.Messages(); len(m) >= n {
			return m
		}
	}
	t.Fatalf("got %q, want %d messages", s.Messages(), n)
	return nil
}

func TestRemoteKeys(t *testing.T) {
	r, pointer, _ := fakeRemote(t)
	// two arrows in one read are two presses; c starts mouse mode, whose moves in a row
	// go as one; Escape goes back to remote keys
	keys, _ := splitKeys([]byte("\x1b[A\x1b[Ac\x1b[C\x1b[1;2B\r\x1b"), false)
	if quit, err := r.keys(context.Background(), keys); quit || err != nil {
		t.Fatal(quit, err)
	}
	want := []string{"type:button\nname:UP\n\n", "type:button\nname:UP\n\n",
		"type:move\ndx:0\ndy:0\ndown:0\n\n", "type:move\ndx:30\ndy:120\ndown:0\n\n", "type:click\n\n"}
	if got := waitMessages(t, pointer, len(want)); !reflect.DeepEqual(got, want) {
		t.Errorf("pointer socket got %q", got)
	}
	if r.mouse {
		t.Error("Escape didn't end mouse mode")
	}
	if quit, _ := r.keys(context.Background(), []string{"m", "q", "h"}); !quit {
		t.Error("q doesn't quit")
	}
	if got := waitMessages(t, pointer, len(want)+1); got[len(got)-1] != "type:button\nname:MUTE\n\n" || len(got) != len(want)+1 {
		t.Errorf("after q: %q", got)
	}
}

func TestRemoteTyping(t *testing.T) {
	r, pointer, ssap := fakeRemote(t)
	// Tab types; what's typed (or pasted) in a row is one insert, and q is a letter then
	keys, _ := splitKeys([]byte("\tqué\x1b[B\x7f\r\x1b"), false) // a lone Escape, its wait over
	if quit, err := r.keys(context.Background(), append(keys, "m")); quit || err != nil {
		t.Fatal(quit, err)
	}
	got := waitMessages(t, ssap, 3)
	want := []string{`{"id":"rk1","payload":{"replace":0,"text":"qué"},"type":"request","uri":"ssap://com.webos.service.ime/insertText"}`,
		`{"id":"rk2","payload":{"count":1},"type":"request","uri":"ssap://com.webos.service.ime/deleteCharacters"}`,
		`{"id":"rk3","type":"request","uri":"ssap://com.webos.service.ime/sendEnterKey"}`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("TV got %q", got)
	}
	// the arrow is a key even while typing; after Escape, m is mute again
	if got := waitMessages(t, pointer, 2); !reflect.DeepEqual(got, []string{"type:button\nname:DOWN\n\n", "type:button\nname:MUTE\n\n"}) {
		t.Errorf("pointer socket got %q", got)
	}
	for _, k := range []string{"\x03", "\x04"} {
		if quit, _ := r.keys(context.Background(), []string{"\t", k}); !quit {
			t.Errorf("%q doesn't quit while typing", k)
		}
	}
}

// fileFlags are fd's open-file flags (O_NONBLOCK and the rest).
func fileFlags(t *testing.T, fd uintptr) uintptr {
	t.Helper()
	fl, _, e := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
	if e != 0 {
		t.Fatal(e)
	}
	return fl
}

// A read blocked on stdin ends when the pipe does, and stdin's flags (shared with the
// shell and the terminal) are never changed, during the run or after it.
func TestInterruptibleStdin(t *testing.T) {
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	defer wr.Close()
	before := fileFlags(t, rd.Fd())
	in, release := interruptible(rd)
	wr.Write([]byte("ab"))
	buf := make([]byte, 8)
	if n, err := in.Read(buf); err != nil || string(buf[:n]) != "ab" {
		t.Fatalf("read %q %v", buf[:n], err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := in.Read(make([]byte, 8))
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	if fileFlags(t, rd.Fd()) != before {
		t.Error("stdin's flags changed while the pipe reads it")
	}
	release()
	select {
	case err := <-done:
		if err == nil {
			t.Error("the read returned no error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the read is still blocked")
	}
	if fileFlags(t, rd.Fd()) != before {
		t.Error("stdin's flags changed after the pipe")
	}
	wr.Write([]byte("x"))
	if n, err := rd.Read(buf); err != nil || string(buf[:n]) != "x" {
		t.Errorf("stdin after the pipe: %q %v", buf[:n], err)
	}
}

// Off asks the port Connect uses.
func TestOffKnocksTheDriversPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	d := &Driver{conf: tvConf{"living", "127.0.0.1", ""}, port: port}
	if d.Off(context.Background()) {
		t.Error("a TV that answers on its port is off")
	}
	ln.Close()
	if !d.Off(context.Background()) {
		t.Error("a TV that doesn't answer isn't off")
	}
}

// The terminal's reader stops when asked, with no key pressed, and leaves the input to
// whoever reads it next.
func TestTermKeysStopsWhenAsked(t *testing.T) {
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	defer wr.Close()
	stop := make(chan struct{})
	keys, done := termKeys(int(rd.Fd()), stop)
	wr.Write([]byte("\x1b[A"))
	select {
	case b := <-keys:
		if string(b) != "\x1b[A" {
			t.Errorf("read %q", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing read")
	}
	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the reader didn't stop")
	}
	wr.Write([]byte("q"))
	buf := make([]byte, 4)
	if n, _ := rd.Read(buf); string(buf[:n]) != "q" {
		t.Errorf("after the remote, the next reader got %q", buf[:n])
	}
}
