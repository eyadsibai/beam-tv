// Package lostnet is for what becomes of a remote's keys and text once they've been handed to a
// network that's gone (#760): each driver runs against its simulated TV, for which the system drops
// every packet until the test has the network return.
package lostnet

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/androidtv"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/lg"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/samsung"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

// TestMain gives the drivers a home of their own.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "rimokon-lostnet-")
	if err != nil {
		panic(err)
	}
	for k, dir := range map[string]string{"HOME": "", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "share",
		"XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run"} {
		os.Setenv(k, filepath.Join(home, dir))
	}
	for _, k := range []string{"BEAM_TV", "LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "BEAM_TEST_KEY_WAIT"} {
		os.Unsetenv(k)
	}
	testguard.Enable()
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// aTV is a simulated TV, what it has got, and the network to it.
type aTV struct {
	conf device.Config
	gate *simkit.Gate
	keys func() []string
	text func() string
	did  func() string // the keys and the volume
}

func newTV(t *testing.T, kind string) aTV {
	t.Helper()
	g := simkit.NewGate()
	switch kind {
	case "lg":
		s, err := lg.Start(lg.Options{Gate: g})
		must(t, err)
		t.Cleanup(func() { s.Close() })
		must(t, s.Set(map[string]any{"keyboard": true}))
		return aTV{device.Config{Kind: kind, Host: s.Host()}, g, func() []string { return s.State().Keys }, func() string { return s.State().Text },
			func() string { return fmt.Sprint(s.State().Keys, s.State().Media, s.State().Volume) }}
	case "samsung":
		s, err := samsung.Start(samsung.Options{Gate: g})
		must(t, err)
		t.Cleanup(func() { s.Close() })
		return aTV{device.Config{Kind: kind, Host: s.Host()}, g, func() []string { return s.State().Keys }, nil,
			func() string { return fmt.Sprint(s.State().Keys, s.State().Volume) }}
	}
	mine, err := identity()
	must(t, err)
	s, err := atvremote.Start(atvremote.Options{Paired: []*x509.Certificate{mine}, Gate: g})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	must(t, s.Set(map[string]json.RawMessage{"ime_field": json.RawMessage("true")}))
	conf := device.Config{Kind: kind, Host: s.Host(), Fields: map[string]string{"api_port": strconv.Itoa(s.APIPort()),
		"pair_port": strconv.Itoa(s.PairPort()), "mac": s.MAC()}}
	return aTV{conf, g, func() (keys []string) {
		for _, k := range s.State().Keys {
			keys = append(keys, fmt.Sprint(k))
		}
		return keys
	}, func() (text string) {
		for _, e := range s.State().Edits {
			text += e.Text
		}
		return text
	}, func() string { return fmt.Sprint(s.State().Keys) }}
}

// identity is the certificate every Android TV here knows the drivers by.
var identity = sync.OnceValues(func() (*x509.Certificate, error) {
	cert, key := filepath.Join(config.KeysDir(), "androidtv-cert.pem"), filepath.Join(config.KeysDir(), "androidtv-key.pem")
	if _, err := remotev2.EnsureIdentity(cert, key, "Beam", config.WritePrivate); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(cert)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	return x509.ParseCertificate(block.Bytes)
})

// remote is a pipe or a terminal remote under way.
type remote struct {
	enter func(string)
	out   *said
	ended chan error
}

type said struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *said) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(b)
}

func (s *said) has(what string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Contains(s.b.String(), what)
}

func start(t *testing.T, tv aTV, how string) remote {
	t.Helper()
	d, err := device.Open(tv.conf)
	must(t, err)
	out, ended := &said{}, make(chan error, 1)
	if how == "terminal" {
		master, tty := pty(t)
		over := make(chan struct{})
		t.Cleanup(func() { // it puts its terminal back by number, which may be another test's once it's closed
			select {
			case <-over:
			case <-time.After(40 * time.Second):
				t.Error("the remote didn't end with its test")
			}
		})
		go io.Copy(out, master)
		go func() {
			defer close(over)
			r, ok := d.(device.Remoter)
			if !ok {
				s, err := d.Connect(t.Context(), device.PairIfNeeded)
				if err != nil {
					ended <- err
					return
				}
				defer s.Close()
				r = s.(device.Remoter)
			}
			ended <- r.Remote(t.Context(), tty, tty)
		}()
		return remote{func(s string) { io.WriteString(master, s) }, out, ended}
	}
	s, err := d.Connect(t.Context(), device.PairIfNeeded)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	r, w := io.Pipe()
	p := keypress.New(func(string) { fmt.Fprintln(out, keypress.ErrLate) })
	p.AnswerTo(out)
	lines, stop := p.Lines(r)
	t.Cleanup(func() { w.Close(); stop() })
	go func() { ended <- s.(device.Piper).Pipe(p.In(t.Context()), lines, out) }()
	return remote{func(s string) { io.WriteString(w, s) }, out, ended}
}

func pty(t *testing.T) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	must(t, err)
	var unlock, n int32
	for req, arg := range map[uintptr]*int32{syscall.TIOCSPTLCK: &unlock, syscall.TIOCGPTN: &n} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), req, uintptr(unsafe.Pointer(arg))); e != 0 {
			t.Fatal(e)
		}
	}
	tty, err = os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0)
	must(t, err)
	t.Cleanup(func() { master.Close(); tty.Close() })
	return master, tty
}

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited 30 s for %s", what)
		}
	}
}

// ready is a remote whose keys arrive.
func (r remote) ready(t *testing.T, tv aTV, key string) {
	t.Helper()
	next := time.Time{}
	until(t, "a first key", func() bool {
		if time.Now().After(next) {
			r.enter(key)
			next = time.Now().Add(2 * time.Second)
		}
		return len(tv.keys()) > 0
	})
}

func (r remote) end(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.ended:
		return err
	case <-time.After(40 * time.Second):
		t.Fatal("the remote didn't end")
		return nil
	}
}

// A key pressed as the network goes never comes, though the network is back 3 seconds later, and nor do
// those pressed after it.
func TestKeyNeverComesLate(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	for _, c := range []struct {
		name, kind, how, first, key string
		soon                        bool // right after the first key: an LG isn't asked again then
	}{
		{"lg pipe", "lg", "pipe", "key HOME\n", "key UP\n", false},
		{"lg pipe soon", "lg", "pipe", "key HOME\n", "key UP\n", true},
		{"lg terminal", "lg", "terminal", "h", "\x1b[A", false},
		{"lg terminal soon", "lg", "terminal", "h", "\x1b[A", true},
		{"lg terminal click", "lg", "terminal", "h", "\r", true},
		{"androidtv pipe", "androidtv", "pipe", "key HOME\n", "key UP\n", false},
		{"androidtv pipe volume", "androidtv", "pipe", "key HOME\n", "key VOLUMEUP\n", false},
		{"androidtv pipe mute", "androidtv", "pipe", "key HOME\n", "key MUTE\n", false},
		{"androidtv pipe info", "androidtv", "pipe", "key HOME\n", "key INFO\n", false},
		{"androidtv pipe move", "androidtv", "pipe", "key HOME\n", "move 200 0\n", false},
		{"androidtv terminal", "androidtv", "terminal", "h", "\x1b[A", false},
		{"samsung terminal", "samsung", "terminal", "h", "\x1b[A", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tv := newTV(t, c.kind)
			r := start(t, tv, c.how)
			if c.kind == "lg" && c.how == "terminal" { // it types while the TV's keyboard is open
				until(t, "the typing mode", func() bool { return r.out.has("typing on the TV") })
				r.enter("\t")
			}
			r.ready(t, tv, c.first)
			if !c.soon {
				time.Sleep(300 * time.Millisecond)
			}
			before := tv.keys()
			must(t, tv.gate.Deafen())
			gone := time.Now()
			for range 3 {
				r.enter(c.key)
				time.Sleep(50 * time.Millisecond)
			}
			if c.kind != "lg" || c.soon {
				select {
				case err := <-r.ended:
					if err == nil || strings.Contains(err.Error(), "typed") {
						t.Errorf("ended with %v", err)
					}
				case <-time.After(3 * time.Second):
					if !r.out.has(keypress.ErrLate.Error()) { // (a slow computer's LG is asked)
						t.Error("nothing was said")
					}
				}
			} else { // it's asked first whether it's there, so no key went out
				until(t, "the keys to be dropped", func() bool { return r.out.has(keypress.ErrLate.Error()) })
			}
			time.Sleep(time.Until(gone.Add(3 * time.Second)))
			tv.gate.Hear()
			time.Sleep(4 * time.Second)
			if got := tv.keys(); !slices.Equal(got, before) {
				t.Errorf("the TV got %q, and before that %q", got, before)
			}
		})
	}
}

// A command that's run for a press says that the TV never had it, and it never comes.
func TestACommandsKeyIsLostForGood(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	does := map[string]func(context.Context, device.Session) error{
		"key": func(ctx context.Context, s device.Session) error { return s.Key(ctx, "UP") },
		"volume": func(ctx context.Context, s device.Session) error {
			return s.SetVolume(ctx, device.VolumeChange{Step: 1})
		},
		"media": func(ctx context.Context, s device.Session) error { return s.(device.MediaKeys).Media(ctx, "pause") },
	}
	for _, kind := range []string{"lg", "androidtv", "samsung"} {
		for name, do := range does {
			t.Run(kind+"/"+name, func(t *testing.T) {
				t.Parallel()
				tv := newTV(t, kind)
				d, err := device.Open(tv.conf)
				must(t, err)
				s, err := d.Connect(t.Context(), device.PairIfNeeded)
				must(t, err)
				defer s.Close()
				presses := keypress.New(func(string) {})
				press := func(do func(context.Context, device.Session) error) error {
					p := presses.Behind("key", time.Now())
					defer p.Done()
					return do(p.In(t.Context()), s)
				}
				until(t, "a first key", func() bool { return press(does["key"]) == nil })
				before := tv.did()
				must(t, tv.gate.Deafen())
				back := time.AfterFunc(3*time.Second, func() { tv.gate.Hear() })
				defer back.Stop()
				if err := press(do); err == nil {
					t.Error("it says that it was sent")
				}
				time.Sleep(7 * time.Second)
				if got := tv.did(); got != before {
					t.Errorf("the TV did %s, and before that %s", got, before)
				}
			})
		}
	}
}

// What the network lost isn't answered as sent, though it was handed over; what came through a gap is.
func TestLostLineIsAnsweredSo(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	for _, kind := range []string{"lg", "androidtv"} {
		for _, line := range []string{"key UP\n", "text ab\n"} {
			t.Run(kind+"/"+line[:3], func(t *testing.T) {
				t.Parallel()
				tv := newTV(t, kind)
				r := start(t, tv, "pipe")
				r.ready(t, tv, "key HOME\n")
				time.Sleep(300 * time.Millisecond) // it's acknowledged
				must(t, tv.gate.Deafen())
				if line[0] == 't' {
					r.enter("@1:0 " + line)
					time.Sleep(2 * time.Second)
					if r.out.has(`"id": 1`) {
						t.Error("answered before the TV had it")
					}
					must(t, tv.gate.Hear())
					until(t, "the answer", func() bool { return r.out.has(`{"id": 1, "sent": true}`) })
					must(t, tv.gate.Deafen())
				}
				r.enter("@2:0 " + line)
				until(t, "the answer", func() bool { return r.out.has(`{"id": 2, "sent": false}`) })
			})
		}
	}
}

// Text comes through a gap that would lose a key; a longer one ends the remote, which says so.
func TestTextIsntLostSilently(t *testing.T) {
	if !testguard.OwnNetwork(t) {
		return
	}
	for _, c := range []struct{ kind, how, first, text string }{
		{"lg", "pipe", "key HOME\n", "text ab\ntext c\n"},
		{"lg", "terminal", "", "abc"},
		{"androidtv", "pipe", "key HOME\n", "text ab\ntext c\n"},
		{"androidtv", "terminal", "h", "tabc\r"},
	} {
		t.Run(c.kind+"/"+c.how, func(t *testing.T) {
			t.Parallel()
			tv := newTV(t, c.kind)
			r := start(t, tv, c.how)
			if c.first != "" {
				r.ready(t, tv, c.first)
				time.Sleep(300 * time.Millisecond) // it's acknowledged
			} else {
				until(t, "the typing mode", func() bool { return r.out.has("typing on the TV") })
			}
			must(t, tv.gate.Deafen())
			r.enter(c.text)
			time.Sleep(3 * time.Second)
			must(t, tv.gate.Hear())
			until(t, "the text", func() bool { return strings.Contains(tv.text(), "c") })
			if got := tv.text(); !strings.HasSuffix(got, "abc") {
				t.Errorf("the TV got %q", got)
			}
			must(t, tv.gate.Deafen())
			r.enter(c.text)
			if err := r.end(t); err == nil || !strings.HasSuffix(err.Error(), "; what you typed last wasn't sent") {
				t.Errorf("ended with %v", err)
			}
		})
	}
}
