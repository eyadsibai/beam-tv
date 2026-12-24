//go:build linux || darwin

package term

import (
	"errors"
	"io"
	"os"
	"reflect"
	"syscall"
	"testing"
	"time"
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

// next is what the keys say next, "end" at their end.
func next(t *testing.T, k *Keys) (Read, bool) {
	t.Helper()
	select {
	case r, ok := <-k.C:
		return r, ok
	case <-time.After(5 * time.Second):
		t.Fatal("nothing read")
		return Read{}, false
	}
}

// The keys are read with nobody asking for them, each with the time it was pressed; Stop ends that
// at once, with no key pressed, and leaves the input to whoever reads it next.
func TestReadKeys(t *testing.T) {
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	defer wr.Close()
	k := ReadKeys(rd, time.Time{})
	start := time.Now()
	wr.Write([]byte("\x1b[A+"))
	time.Sleep(300 * time.Millisecond)
	between := time.Now()
	wr.Write([]byte("\x1b")) // an Escape, once nothing follows it
	time.Sleep(300 * time.Millisecond)
	if r, _ := next(t, k); !reflect.DeepEqual(r.Keys, []string{"\x1b[A", "+"}) || r.At.Before(start) || r.At.After(between) {
		t.Errorf("read %q, pressed %v after it began", r.Keys, r.At.Sub(start))
	}
	if r, _ := next(t, k); !reflect.DeepEqual(r.Keys, []string{"\x1b"}) || r.At.Before(between) {
		t.Errorf("read %q, pressed %v after the first", r.Keys, r.At.Sub(between))
	}
	stopped := make(chan struct{})
	go func() { k.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the reader didn't stop")
	}
	wr.Write([]byte("q"))
	buf := make([]byte, 4)
	if n, _ := rd.Read(buf); string(buf[:n]) != "q" {
		t.Errorf("after the remote, the next reader got %q", buf[:n])
	}
}

// Keys that were there before anybody read them are as old as the caller says.
func TestReadKeysThatWaited(t *testing.T) {
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	defer wr.Close()
	began := time.Now().Add(-time.Minute)
	if at := Waiting(int(rd.Fd()), began); !at.IsZero() {
		t.Errorf("nothing is waiting, since %v", at)
	}
	wr.Write([]byte("h"))
	k := ReadKeys(rd, Waiting(int(rd.Fd()), began))
	defer k.Stop()
	if r, _ := next(t, k); !r.At.Equal(began) {
		t.Errorf("it was pressed at %v, want %v", r.At, began)
	}
	wr.Write([]byte("h"))
	if r, _ := next(t, k); time.Since(r.At) > 30*time.Second {
		t.Errorf("the next was pressed at %v", r.At)
	}
}

// The keys end where the input does, with why; and at a Ctrl-C or Ctrl-D, which end every remote:
// what's typed after it is the shell's.
func TestReadKeysEnd(t *testing.T) {
	ends := func(in io.Reader) (keys []string, err error) {
		k := ReadKeys(in, time.Time{})
		for {
			r, ok := next(t, k)
			if !ok {
				return keys, k.Err()
			}
			keys = append(keys, r.Keys...)
		}
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	for _, c := range []string{"\x03", "\x04"} {
		wr.Write([]byte("h" + c))
		if keys, err := ends(rd); !reflect.DeepEqual(keys, []string{"h", c}) || err != nil {
			t.Errorf("%q: %q, %v", c, keys, err)
		}
	}
	wr.Write([]byte("h"))
	wr.Close()
	if keys, err := ends(rd); !reflect.DeepEqual(keys, []string{"h"}) || err != io.EOF {
		t.Errorf("%q, %v", keys, err)
	}
	if _, err := ends(failing{}); !errors.Is(err, syscall.EIO) {
		t.Errorf("a read that fails: %v", err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, syscall.EIO }
