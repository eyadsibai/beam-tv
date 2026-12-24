package dbus

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dbus/dbustest"
)

func TestTypes(t *testing.T) {
	good := map[string][]string{
		"":           nil,
		"s":          {"s"},
		"a{sv}":      {"a{sv}"},
		"sa{sv}as":   {"s", "a{sv}", "as"},
		"a(yv)u":     {"a(yv)", "u"},
		"(i(sd))ay":  {"(i(sd))", "ay"},
		"aa{oa{sv}}": {"aa{oa{sv}}"},
	}
	for sig, want := range good {
		got, err := Signature(sig).Types()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Types(%q) = %q, %v; want %q", sig, got, err, want)
		}
	}
	for _, sig := range []string{"a", "(", "()", "a{vs}", "a{s}", "a{sss}", "{sv}", "z", "(s", "a{sv"} {
		if _, err := Signature(sig).Types(); err == nil {
			t.Errorf("Types(%q) took it", sig)
		}
	}
}

// What dbus-send would send for a call with these arguments, byte for byte: the header's
// fields, and the body with its padding.
func TestMarshal_Wire(t *testing.T) {
	m := &Message{Type: TypeCall, Serial: 7, Path: "/a", Member: "M", Signature: "yx", Body: []any{byte(1), int64(-2)}}
	b, err := m.marshal()
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		'l', 1, 0, 1, 16, 0, 0, 0, 7, 0, 0, 0, // a little-endian call, version 1; a body of 16 bytes; serial 7
		40, 0, 0, 0, // the header's fields: 40 bytes, from 16
		1, 1, 'o', 0, 2, 0, 0, 0, '/', 'a', 0, 0, 0, 0, 0, 0, // PATH: "/a", then padding to 8
		3, 1, 's', 0, 1, 0, 0, 0, 'M', 0, 0, 0, 0, 0, 0, 0, // MEMBER: "M"
		8, 1, 'g', 0, 2, 'y', 'x', 0, // SIGNATURE: "yx"; the header ends at 56, a multiple of 8
		1, 0, 0, 0, 0, 0, 0, 0, // the body: y 1, padding to 8
		0xfe, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, // x -2
	}
	if !bytes.Equal(b, want) {
		t.Errorf("got  % x\nwant % x", b, want)
	}
}

func TestRoundTrip(t *testing.T) {
	body := []any{
		byte(200), true, int16(-3), uint16(65000), int32(-70000), uint32(4e9), int64(-1 << 40), uint64(1 << 63), 2.5,
		"text", ObjectPath("/org/x"), Signature("a{sv}"),
		Variant{"s", "inside"},
		[]byte{1, 2, 3},
		[]any{"a", "b"},
		map[any]any{"k": Variant{"x", int64(5)}, "j": Variant{"as", []any{"x"}}},
		[]any{int32(1), []any{"s", 2.0}},
		[]any{},
	}
	m := &Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C",
		Signature: "ybnqiuxtdsogvayasa{sv}(i(sd))ai", Body: body}
	b, err := m.marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := readMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, m) {
		t.Errorf("got  %#v\nwant %#v", got, m)
	}
}

func TestMarshal_GoTypes(t *testing.T) {
	// Go's own slices and maps, and an int for any integer type it fits
	m := &Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: "asa{sv}ixo",
		Body: []any{[]string{"x", "y"}, map[string]Variant{"b": {"d", 1.0}, "a": {"b", true}}, 7, 8, "/q"}}
	b, err := m.marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := readMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	want := []any{[]any{"x", "y"}, map[any]any{"b": Variant{"d", 1.0}, "a": Variant{"b", true}}, int32(7), int64(8), ObjectPath("/q")}
	if !reflect.DeepEqual(got.Body, want) {
		t.Errorf("got %#v\nwant %#v", got.Body, want)
	}
}

func TestMarshal_Refuses(t *testing.T) {
	for _, c := range []struct {
		sig Signature
		v   any
	}{
		{"y", 256}, {"y", -1}, {"i", int64(1 << 40)}, {"u", -1}, {"t", -1}, {"n", 40000}, {"b", 1}, {"d", 1},
		{"s", 5}, {"s", "a\x00b"}, {"s", "\xff"}, {"o", "x"}, {"o", "/a/"}, {"o", "/a-b"}, {"g", "a{"},
		{"v", "plain"}, {"v", Variant{"ss", "x"}}, {"as", "x"}, {"as", []any{1}}, {"a{sv}", []any{}},
		{"(is)", []any{int32(1)}},
	} {
		m := &Message{Type: TypeSignal, Path: "/p", Interface: "a.b", Member: "C", Signature: c.sig, Body: []any{c.v}}
		if _, err := m.marshal(); err == nil {
			t.Errorf("%q took %#v", c.sig, c.v)
		}
	}
}

func TestReadMessage_Bad(t *testing.T) {
	m := &Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: "s", Body: []any{"hello"}}
	good, err := m.marshal()
	if err != nil {
		t.Fatal(err)
	}
	for i := range good { // cut short anywhere
		if _, err := readMessage(bytes.NewReader(good[:i])); err == nil {
			t.Fatalf("a message cut to %d bytes was read", i)
		}
	}
	bad := bytes.Clone(good)
	bad[0] = 'x'
	if _, err := readMessage(bytes.NewReader(bad)); err == nil {
		t.Error("a message in no byte order was read")
	}
	bad = bytes.Clone(good)
	bad[len(bad)-1] = 'x' // the string's closing NUL
	if _, err := readMessage(bytes.NewReader(bad)); err == nil {
		t.Error("a string with no NUL was read")
	}
	huge := bytes.Clone(good)
	huge[4], huge[5], huge[6], huge[7] = 0xff, 0xff, 0xff, 0x7f
	if _, err := readMessage(bytes.NewReader(huge)); err == nil || !strings.Contains(err.Error(), "128 MiB") {
		t.Errorf("a 2 GiB body: %v", err)
	}
}

func TestReadMessage_BigEndian(t *testing.T) {
	// A signal from a big-endian computer, as the bus passes it on: member "M", body (u 1)
	b := []byte{
		'B', 4, 0, 1, 0, 0, 0, 4, 0, 0, 0, 9, // a body of 4 bytes, serial 9
		0, 0, 0, 55, // the fields
		1, 1, 'o', 0, 0, 0, 0, 2, '/', 'a', 0, 0, 0, 0, 0, 0,
		2, 1, 's', 0, 0, 0, 0, 1, 'x', 0, 0, 0, 0, 0, 0, 0,
		3, 1, 's', 0, 0, 0, 0, 1, 'M', 0, 0, 0, 0, 0, 0, 0,
		8, 1, 'g', 0, 1, 'u', 0, 0, // ...and padding to 72
		0, 0, 0, 1,
	}
	m, err := readMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if m.Serial != 9 || m.Path != "/a" || m.Member != "M" || !reflect.DeepEqual(m.Body, []any{uint32(1)}) {
		t.Errorf("got %#v", m)
	}
}

func TestSessionAddress(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/x")
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if a, err := SessionAddress(); a != "unix:path=/x" || err != nil {
		t.Errorf("got %q, %v", a, err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	if _, err := SessionAddress(); err == nil {
		t.Error("no bus, and no error")
	}
	os.WriteFile(filepath.Join(dir, "bus"), nil, 0o600)
	if a, err := SessionAddress(); a != "unix:path="+filepath.Join(dir, "bus") || err != nil {
		t.Errorf("got %q, %v", a, err)
	}
}

func TestDial_Bad(t *testing.T) {
	for _, a := range []string{"", "tcp:host=localhost,port=1", "unix:", "unix:path=" + t.TempDir() + "/none"} {
		if c, err := Dial(a); err == nil {
			c.Close()
			t.Errorf("Dial(%q) connected", a)
		}
	}
}

// bus is a session bus of the test's own.
func bus(t *testing.T) string {
	dir, err := os.MkdirTemp("", "dbus") // short: a socket's path has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dbustest.Start(t, filepath.Join(dir, "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "").Address
}

func dial(t *testing.T, addr string) *Conn {
	t.Helper()
	c, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestBus(t *testing.T) {
	addr := bus(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	server, client := dial(t, addr), dial(t, addr)
	if !strings.HasPrefix(server.Name(), ":") || server.Name() == client.Name() {
		t.Fatalf("names %q and %q", server.Name(), client.Name())
	}
	server.Handle(func(m *Message) {
		switch {
		case m.Type != TypeCall:
		case m.Member == "Echo":
			server.Reply(m, m.Signature, m.Body...)
		case m.Member == "Ask": // a call of its own, from the handler
			owner, err := server.NameOwner(ctx, "x.Server")
			if err != nil {
				server.ReplyError(m, "x.Failed", err.Error())
				return
			}
			server.Reply(m, "s", owner)
		default:
			server.ReplyError(m, "org.freedesktop.DBus.Error.UnknownMethod", "no "+m.Member)
		}
	})
	if n, err := server.RequestName(ctx, "x.Server", NameDoNotQueue); n != NamePrimaryOwner || err != nil {
		t.Fatalf("RequestName: %d, %v", n, err)
	}
	if n, err := client.RequestName(ctx, "x.Server", NameDoNotQueue); n != NameExists || err != nil {
		t.Fatalf("RequestName of a taken name: %d, %v", n, err)
	}
	if owner, err := client.NameOwner(ctx, "x.Server"); owner != server.Name() || err != nil {
		t.Errorf("NameOwner: %q, %v", owner, err)
	}
	args := []any{"hi", map[string]Variant{"n": {"x", int64(3)}}}
	body, err := client.Call(ctx, "x.Server", "/x", "x.I", "Echo", "sa{sv}", args...)
	if want := []any{"hi", map[any]any{"n": Variant{"x", int64(3)}}}; err != nil || !reflect.DeepEqual(body, want) {
		t.Errorf("Echo: %#v, %v", body, err)
	}
	if body, err := client.Call(ctx, "x.Server", "/x", "x.I", "Ask", ""); err != nil || !reflect.DeepEqual(body, []any{server.Name()}) {
		t.Errorf("Ask: %#v, %v", body, err)
	}
	_, err = client.Call(ctx, "x.Server", "/x", "x.I", "Nope", "")
	var e *Error
	if !errors.As(err, &e) || e.Name != "org.freedesktop.DBus.Error.UnknownMethod" || e.Message != "no Nope" {
		t.Errorf("Nope: %v", err)
	}

	// Signals, to those that asked for them
	got := make(chan *Message, 10)
	client.Handle(func(m *Message) {
		if m.Type == TypeSignal && m.Interface == "x.I" {
			got <- m
		}
	})
	if err := client.AddMatch(ctx, "type='signal',interface='x.I'"); err != nil {
		t.Fatal(err)
	}
	if err := server.Emit("/x", "x.I", "Changed", "x", int64(42)); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if m.Member != "Changed" || m.Sender != server.Name() || !reflect.DeepEqual(m.Body, []any{int64(42)}) {
			t.Errorf("signal %#v", m)
		}
	case <-ctx.Done():
		t.Fatal("no signal")
	}

	if err := server.ReleaseName(ctx, "x.Server"); err != nil {
		t.Fatal(err)
	}
	if owner, err := client.NameOwner(ctx, "x.Server"); owner != "" || err != nil {
		t.Errorf("after ReleaseName: %q, %v", owner, err)
	}
	server.Close()
	<-server.Done()
	if _, err := server.Call(ctx, BusName, BusPath, BusInterface, "ListNames", ""); err == nil {
		t.Error("a call on a closed connection")
	}
}

func TestBus_Gone(t *testing.T) {
	dir, err := os.MkdirTemp("", "dbus")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	b := dbustest.Start(t, filepath.Join(dir, "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
	c := dial(t, b.Address)
	b.Stop()
	select {
	case <-c.Done():
		if c.Err() == nil {
			t.Error("ended with no error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the connection didn't end with the bus")
	}
}

// raw is a little-endian message with these header fields ([]any{code, Variant}) and body,
// as it is: no field is checked, so a test can send what marshal wouldn't.
func raw(t *testing.T, typ byte, fields []any, body []byte) []byte {
	t.Helper()
	e := &encoder{b: []byte{'l', typ, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0}}
	if err := e.value("a(yv)", fields); err != nil {
		t.Fatal(err)
	}
	e.align(8)
	binary.LittleEndian.PutUint32(e.b[4:], uint32(len(body)))
	return append(e.b, body...)
}

func field(code byte, sig Signature, v any) []any { return []any{code, Variant{sig, v}} }

// The header's fields are read by their wire types, UNIX_FDS of 0 is no file descriptors, and
// the padding after the fields is zeros.
func TestReadMessage_Header(t *testing.T) {
	reply := func(fs ...[]any) []byte {
		all := []any{field(fieldReplySerial, "u", uint32(5))}
		for _, f := range fs {
			all = append(all, f)
		}
		return raw(t, TypeReturn, all, nil)
	}
	if m, err := readMessage(bytes.NewReader(reply())); err != nil || m.ReplySerial != 5 {
		t.Errorf("a reply to 5: %#v, %v", m, err)
	}
	if m, err := readMessage(bytes.NewReader(reply(field(fieldUnixFDs, "u", uint32(0))))); err != nil || m.ReplySerial != 5 {
		t.Errorf("UNIX_FDS 0: %#v, %v", m, err)
	}
	for name, b := range map[string][]byte{
		"REPLY_SERIAL of type h": raw(t, TypeReturn, []any{field(fieldReplySerial, "h", uint32(5))}, nil),
		"UNIX_FDS 1":             reply(field(fieldUnixFDs, "u", uint32(1))),
		"UNIX_FDS of type i":     reply(field(fieldUnixFDs, "i", int32(0))),
	} {
		if _, err := readMessage(bytes.NewReader(b)); err == nil {
			t.Errorf("%s was read", name)
		}
	}

	// PATH "/ab" is 12 bytes of fields, from 16 to 28; then 4 of padding, to 32
	b := raw(t, TypeSignal, []any{field(fieldPath, "o", ObjectPath("/ab"))}, nil)
	if len(b) != 32 {
		t.Fatalf("% x", b)
	}
	if _, err := readMessage(bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	b[29] = 1
	if _, err := readMessage(bytes.NewReader(b)); err == nil {
		t.Error("padding that isn't zero, after the header's fields, was read")
	}
}

// A decoded string has no NUL inside, and a decoded signature ends with its NUL and is one.
func TestReadMessage_Text(t *testing.T) {
	signal := func(sig Signature, body ...any) []byte {
		t.Helper()
		b, err := (&Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: sig, Body: body}).marshal()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Still read: an empty string, an empty signature
	good := signal("sgv", "", Signature(""), Variant{"s", "x"})
	if m, err := readMessage(bytes.NewReader(good)); err != nil || !reflect.DeepEqual(m.Body, []any{"", Signature(""), Variant{"s", "x"}}) {
		t.Fatalf("%#v, %v", m, err)
	}
	patch := func(b []byte, old, new string) []byte {
		t.Helper()
		i := bytes.LastIndex(b, []byte(old))
		if i < 0 {
			t.Fatalf("no %q in % x", old, b)
		}
		b = bytes.Clone(b)
		copy(b[i:], new)
		return b
	}
	for name, b := range map[string][]byte{
		"a NUL in a string":             patch(signal("s", "a_b"), "a_b", "a\x00b"),
		"a signature with no NUL":       patch(signal("g", Signature("as")), "as\x00", "asx"),
		"a signature that isn't one":    patch(signal("g", Signature("as")), "as\x00", "a{\x00"),
		"a variant's type with no NUL":  patch(signal("v", Variant{"s", "x"}), "\x01s\x00", "\x01sx"),
		"a NUL in a signature's middle": patch(signal("g", Signature("as")), "as\x00", "\x00s\x00"),
	} {
		if m, err := readMessage(bytes.NewReader(b)); err == nil {
			t.Errorf("%s was read: %#v", name, m.Body)
		}
	}
}

// A signature nests at most 32 arrays and 32 structs.
func TestTypes_Depth(t *testing.T) {
	r := strings.Repeat
	for _, sig := range []string{
		r("a", 32) + "y", r("(", 32) + "y" + r(")", 32), r("a", 32) + r("(", 32) + "y" + r(")", 32),
		r("a{s", 32) + "y" + r("}", 32), r("(a", 32) + "y" + r(")", 32), r("a{s(", 32) + "y" + r(")}", 32),
	} {
		if _, err := Signature(sig).Types(); err != nil {
			t.Errorf("%q: %v", sig, err)
		}
	}
	for _, sig := range []string{
		r("a", 33) + "y", r("(", 33) + "y" + r(")", 33), r("a{s", 33) + "y" + r("}", 33), r("(a", 33) + "y" + r(")", 33),
		"y" + r("a", 33) + "y", r("a", 256),
	} {
		if _, err := Signature(sig).Types(); err == nil {
			t.Errorf("%q was taken", sig)
		}
	}
}

// A value nests at most 64 containers (arrays, structs and variants), going out and coming in.
func TestValueDepth(t *testing.T) {
	r := strings.Repeat
	signal := func(sig Signature, body []byte) []byte {
		return raw(t, TypeSignal, []any{field(fieldPath, "o", ObjectPath("/p")), field(fieldInterface, "s", "a.b"),
			field(fieldMember, "s", "C"), field(fieldSignature, "g", sig)}, body)
	}
	roundTrip := func(sig Signature, v any) error {
		b, err := (&Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: sig, Body: []any{v}}).marshal()
		if err != nil {
			return err
		}
		_, err = readMessage(bytes.NewReader(b))
		return err
	}
	// At the limit: 32 arrays around 32 structs
	var deep any = byte(1)
	for range 32 {
		deep = []any{deep}
	}
	for range 32 {
		deep = []any{deep}
	}
	deepSig := Signature(r("a", 32) + r("(", 32) + "y" + r(")", 32))
	if err := roundTrip(deepSig, deep); err != nil {
		t.Errorf("64 deep: %v", err)
	}
	if err := roundTrip("v", Variant{deepSig, deep}); err == nil {
		t.Error("65 deep, in a variant, was sent")
	}

	// Variants of arrays of variants...: each signature is short, but the value is deep. n of
	// them is 2n+1 deep: 31 is 63, 32 is 65.
	nested := func(n int) any {
		var v any = Variant{"y", byte(7)}
		for range n {
			v = Variant{"av", []any{v}}
		}
		return v
	}
	if err := roundTrip("v", nested(31)); err != nil {
		t.Errorf("63 deep: %v", err)
	}
	if err := roundTrip("v", nested(32)); err == nil {
		t.Error("65 deep was sent")
	}
	// A Go value that contains itself: an error, not a stack that grows until it's fatal
	loop := []any{nil}
	loop[0] = Variant{"av", loop}
	if err := roundTrip("av", loop); err == nil {
		t.Error("a value that contains itself was sent")
	}
	// ...and the same, as the bus would pass it on
	var write func(e *encoder, n int)
	write = func(e *encoder, n int) {
		if n == 0 {
			e.b = append(e.b, 1, 'y', 0, 7)
			return
		}
		e.b = append(e.b, 2, 'a', 'v', 0)
		e.u32(0)
		at := len(e.b) - 4
		write(e, n-1)
		binary.LittleEndian.PutUint32(e.b[at:], uint32(len(e.b)-at-4))
	}
	for n, ok := range map[int]bool{31: true, 32: false} {
		e := &encoder{}
		write(e, n)
		_, err := readMessage(bytes.NewReader(signal("v", e.b)))
		if (err == nil) != ok {
			t.Errorf("%d deep, read: %v", 2*n+1, err)
		}
	}
}

// A map's entries are sent as they are (a NaN key too, which can't be looked up again), and
// two keys that are one value on the wire are refused.
func TestMarshal_DictKeys(t *testing.T) {
	send := func(sig Signature, v any) (body []any, err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("panic: %v", p)
			}
		}()
		b, err := (&Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: sig, Body: []any{v}}).marshal()
		if err != nil {
			return nil, err
		}
		m, err := readMessage(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return m.Body, nil
	}
	if body, err := send("a{ds}", map[float64]string{math.NaN(): "x", 1: "y"}); err != nil {
		t.Errorf("a NaN key: %v", err)
	} else {
		got := body[0].(map[any]any)
		if len(got) != 2 || got[1.0] != "y" {
			t.Errorf("a NaN key: %#v", got)
		}
		for k, v := range got {
			if f := k.(float64); f != f && v != "x" {
				t.Errorf("NaN's value: %#v", v)
			}
		}
	}
	if _, err := send("a{us}", map[any]any{int32(7): "a", uint32(7): "b"}); err == nil {
		t.Error("two keys of 7 were sent")
	}
	body, err := send("a{us}", map[any]any{int32(7): "a", uint64(8): "b"})
	if want := (map[any]any{uint32(7): "a", uint32(8): "b"}); err != nil || !reflect.DeepEqual(body[0], want) {
		t.Errorf("keys of two Go types: %#v, %v", body, err)
	}
	// The same message for the same map
	m := map[string]int{"b": 2, "a": 1, "c": 3, "bb": 4}
	first, _ := (&Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: "a{si}", Body: []any{m}}).marshal()
	for range 20 {
		again, _ := (&Message{Type: TypeSignal, Serial: 1, Path: "/p", Interface: "a.b", Member: "C", Signature: "a{si}", Body: []any{m}}).marshal()
		if !bytes.Equal(first, again) {
			t.Fatal("the same map, sent twice, was two messages")
		}
	}
}

// $XDG_RUNTIME_DIR/bus is written as a D-Bus address: a folder with a % or a , in its name
// is still dialled; $DBUS_SESSION_BUS_ADDRESS is taken as it is, already an address.
func TestSessionAddress_Escaped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a%b,c d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "bus"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", dir)
	a, err := SessionAddress()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a, "unix:path=") || strings.ContainsAny(a, ", ") {
		t.Errorf("address %q", a)
	}
	nc, err := dialOne(a)
	if err != nil {
		t.Fatalf("%q: %v", a, err)
	}
	nc.Close()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/x%2cy")
	if a, err := SessionAddress(); a != "unix:path=/x%2cy" || err != nil {
		t.Errorf("got %q, %v", a, err)
	}
}

// A test's bus can be in a folder whose name has what an address or the daemon's config
// would need escaped.
func TestBus_OddFolder(t *testing.T) {
	dir, err := os.MkdirTemp("", "dbus&%,;= <'\">")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	b := dbustest.Start(t, filepath.Join(dir, "bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
	if c := dial(t, b.Address); !strings.HasPrefix(c.Name(), ":") {
		t.Errorf("name %q", c.Name())
	}
}

// fakeBus is the other end of a connection, played by the test: it lets the client log in,
// answers its Hello with hello's body, and then does only what the test does.
type fakeBus struct {
	t  *testing.T
	nc net.Conn
	r  *bufio.Reader
}

// dialFake is a Conn to a fakeBus, and the bus; err is Dial's.
func dialFake(t *testing.T, sig Signature, hello ...any) (*Conn, *fakeBus, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bus")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	served := make(chan *fakeBus, 1)
	go func() {
		defer close(served)
		nc, err := l.Accept()
		if err != nil {
			return
		}
		t.Cleanup(func() { nc.Close() })
		b := &fakeBus{t: t, nc: nc, r: bufio.NewReader(nc)}
		nul := make([]byte, 1)
		if _, err := io.ReadFull(b.r, nul); err != nil {
			return
		}
		if line, err := b.r.ReadString('\n'); err != nil || !strings.HasPrefix(line, "AUTH EXTERNAL ") {
			return
		}
		io.WriteString(nc, "OK 0123456789abcdef0123456789abcdef\r\n")
		if line, err := b.r.ReadString('\n'); err != nil || line != "BEGIN\r\n" {
			return
		}
		m, err := readMessage(b.r)
		if err != nil || m.Member != "Hello" {
			return
		}
		served <- b
		b.reply(m, sig, hello...)
	}()
	c, err := Dial("unix:path=" + escapeValue(path))
	b := <-served
	if b == nil && err == nil {
		t.Fatal("the fake bus wasn't dialled")
	}
	if c != nil {
		t.Cleanup(func() { c.Close() })
	}
	return c, b, err
}

// next is the next message the client sent (nil, and an error for the test, if there's none).
// Like send, it may be called from any goroutine.
func (b *fakeBus) next() *Message {
	m, err := readMessage(b.r)
	if err != nil {
		b.t.Errorf("the fake bus read: %v", err)
	}
	return m
}

func (b *fakeBus) send(m *Message) {
	m.Serial = 1
	out, err := m.marshal()
	if err == nil {
		_, err = b.nc.Write(out)
	}
	if err != nil {
		b.t.Errorf("the fake bus sent: %v", err)
	}
}

func (b *fakeBus) reply(call *Message, sig Signature, body ...any) {
	b.send(&Message{Type: TypeReturn, ReplySerial: call.Serial, Sender: BusName, Signature: sig, Body: body})
}

// A bus's answer that isn't what it should be is an error: Hello's must be a unique name, and
// GetNameOwner's one; only NameHasNoOwner is nobody.
func TestBusAnswers_Malformed(t *testing.T) {
	if c, _, err := dialFake(t, "s", ":1.7"); err != nil || c.Name() != ":1.7" {
		t.Fatalf("Hello: %v", err)
	}
	for name, hello := range map[string][]any{"a number": {uint32(5)}, "an empty name": {""}, "a well-known name": {"x.Y"}} {
		sig := Signature("s")
		if _, ok := hello[0].(uint32); ok {
			sig = "u"
		}
		if c, _, err := dialFake(t, sig, hello...); err == nil {
			t.Errorf("Hello's answer was %s, and Dial connected as %q", name, c.Name())
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for name, answer := range map[string]func(b *fakeBus, call *Message){
		"a number":       func(b *fakeBus, call *Message) { b.reply(call, "u", uint32(5)) },
		"an empty name":  func(b *fakeBus, call *Message) { b.reply(call, "s", "") },
		"nothing":        func(b *fakeBus, call *Message) { b.reply(call, "") },
		"two names":      func(b *fakeBus, call *Message) { b.reply(call, "ss", ":1.2", ":1.3") },
		"a name, and ok": nil,
	} {
		c, b, err := dialFake(t, "s", ":1.7")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			call := b.next()
			if call == nil {
				return
			}
			if answer == nil {
				b.reply(call, "s", ":1.2")
				return
			}
			answer(b, call)
		}()
		owner, err := c.NameOwner(ctx, "x.Y")
		if answer == nil {
			if owner != ":1.2" || err != nil {
				t.Errorf("NameOwner: %q, %v", owner, err)
			}
		} else if err == nil {
			t.Errorf("GetNameOwner's answer was %s, and NameOwner said %q", name, owner)
		}
	}
}

// While the handler is slow, what waits for it is kept within limits (more is dropped), and
// once it has all been handled the queue holds none of it.
func TestQueue(t *testing.T) {
	c, b, err := dialFake(t, "s", ":1.7")
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var handled atomic.Int32
	c.Handle(func(*Message) { <-release; handled.Add(1) })
	for range 5000 {
		b.send(&Message{Type: TypeSignal, Path: "/x", Interface: "x.I", Member: "S", Sender: ":1.2"})
	}
	// An answer after them: once it's here, they've all been read
	go func() {
		if call := b.next(); call != nil {
			b.reply(call, "s", ":1.2")
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.NameOwner(ctx, "x.Y"); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	queued := len(c.queue)
	c.mu.Unlock()
	if queued != maxQueued {
		t.Errorf("%d waiting", queued)
	}
	close(release)
	for end := time.Now().Add(20 * time.Second); int(handled.Load()) < queued+1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d of %d handled", handled.Load(), queued+1)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queue != nil {
		t.Errorf("the queue, handled, still has its array: %d of %d", len(c.queue), cap(c.queue))
	}
}

// Big messages are held back by their size: one always waits, however big.
func TestQueue_Bytes(t *testing.T) {
	c, b, err := dialFake(t, "s", ":1.7")
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.maxQueuedBytes = 10_000
	c.mu.Unlock()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	busy := make(chan struct{}, 1)
	c.Handle(func(*Message) {
		select {
		case busy <- struct{}{}:
		default:
		}
		<-release
	})
	big := strings.Repeat("x", 20_000)
	b.send(&Message{Type: TypeSignal, Path: "/x", Interface: "x.I", Member: "Busy", Sender: ":1.2"})
	<-busy // the handler has it: nothing waits now
	b.send(&Message{Type: TypeSignal, Path: "/x", Interface: "x.I", Member: "Big", Sender: ":1.2", Signature: "s", Body: []any{big}})
	for range 50 {
		b.send(&Message{Type: TypeSignal, Path: "/x", Interface: "x.I", Member: "S", Sender: ":1.2", Signature: "s", Body: []any{big[:1000]}})
	}
	go func() {
		if call := b.next(); call != nil {
			b.reply(call, "s", ":1.2")
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.NameOwner(ctx, "x.Y"); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) != 1 || c.queue[0].m.Member != "Big" || c.queuedBytes != c.queue[0].size {
		t.Errorf("%d waiting, %d bytes", len(c.queue), c.queuedBytes)
	}
}

// A call ends with its context, even while the bus takes nothing it writes: one waiting to
// write, or one stuck writing. One that wrote part of a message ends the connection (the
// rest of what's sent couldn't be read); one that wrote nothing doesn't.
func TestCall_WriteBlocked(t *testing.T) {
	c, _, err := dialFake(t, "s", ":1.7") // the fake bus reads nothing more
	if err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context, member string, sig Signature, args ...any) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := c.Call(ctx, "x.Y", "/x", "x.I", member, sig, args...)
			done <- err
		}()
		return done
	}
	wait := func(what string, done <-chan error, want error) {
		t.Helper()
		select {
		case err := <-done:
			if !errors.Is(err, want) {
				t.Errorf("%s: %v, want %v", what, err, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s didn't end with its context", what)
		}
	}
	stuckCtx, cancelStuck := context.WithCancel(context.Background())
	defer cancelStuck()
	stuck := call(stuckCtx, "Big", "ay", make([]byte, 8<<20)) // far more than a socket holds
	time.Sleep(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	wait("a call waiting to write", call(ctx, "Small", ""), context.DeadlineExceeded)
	select {
	case <-c.Done():
		t.Fatalf("a call that wrote nothing ended the connection: %v", c.Err())
	default:
	}
	cancelStuck()
	wait("a call stuck writing", stuck, context.Canceled)
	select {
	case <-c.Done():
		if c.Err() == nil {
			t.Error("the connection ended with no error")
		}
	case <-time.After(5 * time.Second):
		t.Error("a message half written, and the connection went on")
	}
}
