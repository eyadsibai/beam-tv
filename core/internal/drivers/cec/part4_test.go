package cec

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
)

// What cec-client -l says (libcec's ListDevices), for one USB adapter and a kernel one.
const listTwo = "Found devices: 2\n\n" +
	"device:              1\ncom port:            /dev/cec0\nvendor id:           0000\nproduct id:          0000\n" +
	"firmware version:    0\ntype:                Linux\n\n" +
	"device:              2\r\ncom port:            /dev/ttyACM0\r\nvendor id:           2548\r\n" +
	"product id:          1002\r\nfirmware version:    12\r\nfirmware build date: Thu Aug 14 2014\r\n" +
	"type:                Pulse-Eight USB-CEC Adapter\r\n"

func TestParseAdapters(t *testing.T) {
	got := parseAdapters(universal(listTwo))
	if len(got) != 2 {
		t.Fatalf("%d adapters", len(got))
	}
	// The fields reported, in the order they came; others (the build date) left out
	if k := strings.Join(got[1].Keys, ","); k != "com_port,vendor_id,product_id,firmware_version,type" {
		t.Errorf("keys %s", k)
	}
	if v := got[1].Get("type"); v != "Pulse-Eight USB-CEC Adapter" {
		t.Errorf("type %q", v)
	}
	for _, text := range []string{
		"com port: /dev/cec0\n",                   // no device: line before it
		"device: 1\ntype: Linux\n",                // no com port
		"device: 1\ncom port: -bootloader\n",      // not a port cec-client takes
		"device: 1\ncom port:\n",                  // an empty one
		"device: 1\ncom port: /dev/cec0;reboot\n", // nor this
	} {
		if got := parseAdapters(text); len(got) != 0 {
			t.Errorf("%q: %d adapters", text, len(got))
		}
	}
	// A key said twice keeps its place, with the last value, as a Python dict does
	if got := parseAdapters("device: 1\ntype: a\ncom port: /dev/cec0\ntype: b\n"); len(got) != 1 ||
		strings.Join(got[0].Keys, ",") != "type,com_port" || got[0].Get("type") != "b" {
		t.Errorf("%+v", got)
	}
}

func TestFind(t *testing.T) {
	ctx := context.Background()
	find := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := driver("auto").ToolCommand(ctx, "find", args, &out)
		return out.String(), err
	}
	t.Setenv("BEAM_TEST_CEC_WAIT", "10") // cec-client -l's one wait, for a fake that starts slowly under -race
	log := newFakeLog(t, "FAKE_LIST="+listTwo)
	if out, err := find(); err != nil || out != "/dev/cec0        Linux\n/dev/ttyACM0     Pulse-Eight USB-CEC Adapter\n" {
		t.Errorf("find: %q %v", out, err)
	}
	if a := log.entries(t); len(a) != 1 || a[0]["argv"].([]any)[0] != "-l" {
		t.Errorf("ran %v", a)
	}
	want := `[{"com_port": "/dev/cec0", "vendor_id": "0000", "product_id": "0000", "firmware_version": "0", ` +
		`"type": "Linux"}, {"com_port": "/dev/ttyACM0", "vendor_id": "2548", "product_id": "1002", ` +
		`"firmware_version": "12", "type": "Pulse-Eight USB-CEC Adapter"}]` + "\n"
	if out, err := find("--json"); err != nil || out != want {
		t.Errorf("find --json: %q %v", out, err)
	}
	// No type: the port alone, its padding stripped; non-ASCII kept as is, but escaped in JSON
	newFakeLog(t, "FAKE_LIST=device: 1\ncom port: /dev/cec0\n\ndevice: 2\ncom port: /dev/cec1\ntype: Écran\n")
	if out, err := find(); err != nil || out != "/dev/cec0\n/dev/cec1        Écran\n" {
		t.Errorf("find: %q %v", out, err)
	}
	if out, _ := find("--json"); !strings.Contains(out, `"type": "\u00c9cran"`) {
		t.Errorf("find --json: %q", out)
	}
	newFakeLog(t)
	if out, err := find(); err != nil || out != "no HDMI-CEC adapter found (rimokon adapters lists /dev/cec* and USB-CEC adapters)\n" {
		t.Errorf("none: %q %v", out, err)
	}
	if out, err := find("--json"); err != nil || out != "[]\n" {
		t.Errorf("none, JSON: %q %v", out, err)
	}
	log = newFakeLog(t)
	for _, args := range [][]string{{"x"}, {"--json", "x"}, {"--JSON"}} {
		if _, err := find(args...); err == nil || err.Error() != "usage: rimokon tv find [--json]" {
			t.Errorf("find %q: %v", args, err)
		}
	}
	if n := len(log.entries(t)); n != 0 {
		t.Errorf("a bad find ran cec-client %d times", n)
	}
	newFakeLog(t, "FAKE_HANG=list", "BEAM_TEST_CEC_WAIT=0.3")
	start := time.Now()
	if _, err := find(); err == nil || err.Error() != "cec-client -l didn't finish within 0.3s" {
		t.Errorf("hung: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
	// Stopped (Ctrl-C): cec-client is stopped with it, long before its wait is over
	log = newFakeLog(t, "FAKE_HANG=list", "BEAM_TEST_CEC_WAIT=20")
	stopped, stop := context.WithCancel(ctx)
	go func() {
		defer stop() // whatever happens here, or find waits out its 20 s
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end) && log.count(t, "argv") == 0; {
			time.Sleep(10 * time.Millisecond)
		}
	}()
	start = time.Now()
	if err := driver("auto").ToolCommand(stopped, "find", nil, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	if d := time.Since(start); d > 18*time.Second {
		t.Errorf("stopped, took %v", d)
	}
	// Not UTF-8: said in a line (cectv died of it)
	newFakeLog(t, "BEAM_TEST_CEC_WAIT=10", "FAKE_LIST=device: 1\ncom port: /dev/cec0\ntype: \xff\n")
	if out, err := find(); err == nil || err.Error() != "cec-client -l said something that isn't UTF-8" || out != "" {
		t.Errorf("not UTF-8: %q %v", out, err)
	}
	// Busy: the adapter held by another command
	log = newFakeLog(t, "BEAM_TEST_CEC_WAIT=0.3")
	dir, err := runtime.Dir("cectv")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := runtime.Lock(filepath.Join(dir, "adapter.lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := find(); !errors.Is(err, device.ErrBusy) {
		t.Errorf("busy: %v", err)
	}
	unlock()
	if n := len(log.entries(t)); n != 0 {
		t.Errorf("busy, cec-client ran %d times", n)
	}
	// Not installed
	t.Setenv("PATH", t.TempDir())
	if _, err := find(); err == nil || !strings.HasPrefix(err.Error(), "cec-client isn't installed.") {
		t.Errorf("not installed: %v", err)
	}
	// Installed, but nothing the system can run
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "cec-client"), []byte("not a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bad)
	why := "[Errno 8] Exec format error: '" + filepath.Join(bad, "cec-client") + "'"
	if out, err := find(); !errors.Is(err, device.ErrCantDo) || err.Error() != why || out != "" {
		t.Errorf("can't be run: %q %v", out, err)
	}
}

func TestHost(t *testing.T) {
	host := func(d *Driver) (string, error) {
		var out bytes.Buffer
		err := d.ToolCommand(context.Background(), "host", []string{"ignored"}, &out)
		return out.String(), err
	}
	log := newFakeLog(t)
	t.Setenv("CECTV_ADAPTER", "")
	for _, c := range []struct{ host, env, want string }{
		{"", "", "auto\n"}, {"auto", "", "auto\n"}, {"/dev/cec0", "", "/dev/cec0\n"}, {"/dev/cec0", "/dev/cec1", "/dev/cec1\n"},
	} {
		t.Setenv("CECTV_ADAPTER", c.env)
		if out, err := host(driver(c.host)); err != nil || out != c.want {
			t.Errorf("%+v: %q %v", c, out, err)
		}
	}
	t.Setenv("CECTV_ADAPTER", "")
	if _, err := host(driver("-x")); err == nil || err.Error() != "'-x' isn't an adapter cec-client knows; see: rimokon adapters" {
		t.Errorf("bad: %v", err)
	}
	if err := driver("auto").ToolCommand(context.Background(), "dance", nil, &bytes.Buffer{}); err == nil {
		t.Error("dance")
	}
	if n := len(log.entries(t)); n != 0 {
		t.Errorf("cec-client ran %d times", n)
	}
}

// The pipe's side of a session: its power on the held bus, how often to ask, and letting
// the adapter go when idle; keys back to back.
func TestPipeSide(t *testing.T) {
	ctx := context.Background()
	var _ device.KeyPacer = (*session)(nil) // cectv pressed keys back to back: beam key adds no wait
	var _ device.PowerPoller = (*session)(nil)
	var _ device.Idler = (*session)(nil)
	var _ device.Remoter = (*session)(nil)
	var _ device.ToolCommander = (*Driver)(nil)
	log := newFakeLog(t)
	s := openSession(t, driver("auto"))
	if on, err := s.PowerOn(ctx); err != nil || !on {
		t.Errorf("on: %v %v", on, err)
	}
	if on, err := s.PowerOn(ctx); err != nil || !on { // the same cec-client
		t.Errorf("again: %v %v", on, err)
	}
	if n := log.count(t, "argv"); n != 1 {
		t.Errorf("cec-client ran %d times", n)
	}
	if s.IdleAfter() != 3*time.Second {
		t.Errorf("idle %v", s.IdleAfter())
	}
	s.Release()
	if s.b != nil || log.count(t, "signal") != 1 {
		t.Errorf("not let go")
	}
	if on, err := s.PowerOn(ctx); err != nil || !on { // opened again
		t.Errorf("after: %v %v", on, err)
	}
	if n := log.count(t, "argv"); n != 2 {
		t.Errorf("cec-client ran %d times", n)
	}
	newFakeLog(t, "FAKE_POWER=standby")
	if on, err := openSession(t, driver("auto")).PowerOn(ctx); err != nil || on {
		t.Errorf("standby: %v %v", on, err)
	}
	newFakeLog(t, "FAKE_POWER=unknown")
	if on, err := openSession(t, driver("auto")).PowerOn(ctx); err != nil || on {
		t.Errorf("no answer: %v %v", on, err)
	}
	newFakeLog(t, "FAKE_HANG=pow", "BEAM_TEST_CEC_WAIT=0.3")
	if _, err := openSession(t, driver("auto")).PowerOn(ctx); !errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("hung: %v", err)
	}
	if _, err := openSession(t, driver("auto", "addr=20")).PowerOn(ctx); err == nil {
		t.Error("addr=20")
	}
	t.Setenv("BEAM_TEST_CEC_WAIT", "")
	if every := openSession(t, driver("auto")).PollEvery(); every != 15*time.Second {
		t.Errorf("every %v", every)
	}
	t.Setenv("BEAM_TEST_CEC_WAIT", "2")
	if every := openSession(t, driver("auto")).PollEvery(); every != 2*time.Second {
		t.Errorf("every %v, capped", every)
	}
}

// Without a terminal the remote says so, before it shows anything or opens the adapter.
func TestRemoteNeedsATerminal(t *testing.T) {
	log := newFakeLog(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	var out bytes.Buffer
	err = openSession(t, driver("auto")).Remote(context.Background(), r, &out)
	if err == nil || err.Error() != "remote needs a terminal" || out.Len() != 0 {
		t.Errorf("%v, %q", err, out.String())
	}
	if n := len(log.entries(t)); n != 0 {
		t.Errorf("cec-client ran %d times", n)
	}
}

// Off Linux, what would run cec-client says why it can't (cectv's refusal), and runs nothing.
func TestOffLinux(t *testing.T) {
	log := newFakeLog(t, "FAKE_LIST="+listTwo)
	ctx := context.Background()
	d := driver("auto")
	s := openSession(t, d)
	if err := d.Supported(); err != nil {
		t.Errorf("on Linux: %v", err)
	}
	was := goos
	goos = "darwin"
	t.Cleanup(func() { goos = was })
	for what, run := range map[string]func() error{
		"find":      func() error { return d.ToolCommand(ctx, "find", nil, &bytes.Buffer{}) },
		"host":      func() error { return d.ToolCommand(ctx, "host", nil, &bytes.Buffer{}) },
		"wake":      func() error { _, err := d.Wake(ctx); return err },
		"key":       func() error { return s.Key(ctx, "up") },
		"status":    func() error { _, err := s.Status(ctx); return err }, // beam status [--json]
		"supported": d.Supported,
	} {
		if err := run(); !errors.Is(err, device.ErrCantDo) ||
			err.Error() != "HDMI-CEC needs Linux (libcec's cec-client); it isn't supported on macOS" {
			t.Errorf("%s: %v", what, err)
		}
	}
	if n := len(log.entries(t)); n != 0 {
		t.Errorf("cec-client ran %d times", n)
	}
}
