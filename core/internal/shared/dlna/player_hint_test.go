package dlna

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// Two descriptions on one simulated TV. Restarting can move its HTTP port
// independently of its address. Disable SSDP without disabling the player.
type rendererFixture struct {
	host                            string
	ssdp                            *simkit.SSDP
	player                          *simkit.Player
	first, second                   string
	moved, changed, noService, hang atomic.Bool
	down                            atomic.Bool                  // the first can't be read yet
	downs                           atomic.Int32                 // reads of it meanwhile
	asked                           atomic.Pointer[atomic.Int32] // Insist's: answers only from the second request on
	reads, wrong                    atomic.Int32
	started, stopped                chan struct{}
}

func rendererWithFirewall(t *testing.T) *rendererFixture {
	t.Helper()
	simtest.Alone(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r := &rendererFixture{started: make(chan struct{}, 1), stopped: make(chan struct{}, 1)}
	if err := simkit.OwnHost(func(host string) (err error) {
		r.host = host
		r.ssdp, err = simkit.ListenSSDP(host, "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r.player = simkit.NewPlayer(r.host)
	t.Cleanup(r.player.Close)
	server := func(first bool) string {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/description.xml" {
				if first && r.down.Load() {
					r.downs.Add(1)
					http.Error(w, "not yet", http.StatusServiceUnavailable)
					select {
					case r.started <- struct{}{}:
					default:
					}
					return
				}
				if first && r.hang.Load() {
					select {
					case r.started <- struct{}{}:
					default:
					}
					<-req.Context().Done()
					select {
					case r.stopped <- struct{}{}:
					default:
					}
					return
				}
				if !first && r.hang.Load() {
					select {
					case <-r.started:
					case <-req.Context().Done():
						return
					}
				}
				r.reads.Add(1)
				id, service := "uuid:fixture", AVT
				if r.changed.Load() {
					id = "uuid:replacement"
				}
				if r.noService.Load() {
					service = RC
				}
				fmt.Fprintf(w, `<root><device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType><UDN>%s</UDN><serviceList><service><serviceType>%s</serviceType><controlURL>/control</controlURL></service></serviceList></device></root>`, id, service)
				return
			}
			if (first && r.changed.Load()) || req.URL.Path != "/control" || req.Method != "POST" {
				r.wrong.Add(1)
				http.NotFound(w, req)
				return
			}
			body, _ := io.ReadAll(req.Body)
			code, resp := r.player.Do(simkit.SOAPAction(req), string(body))
			w.WriteHeader(code)
			io.WriteString(w, resp)
		}))
		s.Listener.Close()
		ln, err := net.Listen("tcp4", net.JoinHostPort(r.host, "0"))
		if err != nil {
			t.Fatal(err)
		}
		s.Listener = ln
		s.Start()
		t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
		return s.URL
	}
	r.first, r.second = server(true), server(false)
	r.ssdp.AllowAnswer = func(a simkit.SSDPAnswer) bool {
		asked := r.asked.Load()
		return strings.HasPrefix(a.Location, r.second) == r.moved.Load() && (asked == nil || asked.Load() > 1)
	}
	answer := func(base string) simkit.SSDPAnswer {
		return simkit.SSDPAnswer{ST: AVT, Location: base + "/description.xml", USN: "uuid:fixture"}
	}
	r.ssdp.Serve("renderer", answer(r.first), answer(r.second))
	t.Cleanup(r.ssdp.Close)
	return r
}

func (r *rendererFixture) open(t *testing.T, base string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	p, err := FindPlayer(ctx, r.host, 0)
	if err != nil {
		t.Fatalf("open %s: %v", base, err)
	}
	if p.ctrl != base+"/control" || !p.Answers(ctx) {
		t.Fatalf("player %q did not answer at %s", p.ctrl, base)
	}
}

func TestPlayerBehindFirewall(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	r.ssdp.Enable(false)
	r.open(t, r.first)
	if r.reads.Load() != 2 || r.wrong.Load() != 0 {
		t.Fatalf("description reads %d, unexpected requests %d", r.reads.Load(), r.wrong.Load())
	}
	files, err := filepath.Glob(filepath.Join(config.StateDir(), "renderers", "*"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	info, err := os.Stat(files[0])
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("hint permissions %v %v", info, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || strings.Contains(string(data), "uuid:fixture") || strings.Contains(string(data), "/control") {
		t.Fatal("stored raw identity or control endpoint", err)
	}
}

func TestStaleRendererDoesNotDelaySearch(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	r.moved.Store(true)
	r.hang.Store(true)
	r.open(t, r.second)
	select {
	case <-r.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stale description was not cancelled")
	}
	r.hang.Store(false)
	r.ssdp.Enable(false)
	r.open(t, r.second)
}

func TestRendererHintCannotAuthorizeReplacement(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	r.changed.Store(true)
	r.ssdp.Enable(false)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if p, err := FindPlayer(ctx, r.host, 0); err == nil {
		t.Errorf("accepted a replacement at the old address: %s", p.ctrl)
	}
	if r.wrong.Load() != 0 {
		t.Fatal("sent a command to the replacement")
	}
}

func TestRendererRelearnsIdentityFromSearch(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	r.changed.Store(true)
	r.moved.Store(true)
	r.open(t, r.second)
	r.ssdp.Enable(false)
	r.open(t, r.second)
	if r.wrong.Load() != 0 {
		t.Fatal("used the old hint on an unrecognized player")
	}
}

func TestRendererHintIsOptional(t *testing.T) {
	r := rendererWithFirewall(t)
	r.noService.Store(true)
	if _, err := FindPlayer(t.Context(), r.host, 0); err == nil {
		t.Fatal("accepted renderer without AVTransport")
	}
	dir := filepath.Join(config.StateDir(), "renderers")
	if files, _ := os.ReadDir(dir); len(files) > 0 {
		t.Fatal("saved an invalid renderer")
	}
	r.noService.Store(false)
	r.open(t, r.first)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("no hint after valid answer", err)
	}
	if err := os.WriteFile(filepath.Join(dir, files[0].Name()), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	r.open(t, r.first)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.WriteFile(config.StateDir(), nil, 0600); err != nil {
		t.Fatal(err)
	}
	r.open(t, r.first)
	r.ssdp.Enable(false)
	if _, err := FindPlayer(t.Context(), r.host, 0); !errors.Is(err, ErrDiscoveryTimeout) || !strings.Contains(err.Error(), "rimokon firewall") {
		t.Fatal(err)
	}
}

func TestRendererStateDoesNotFollowLinks(t *testing.T) {
	r := rendererWithFirewall(t)
	target := t.TempDir()
	if err := os.MkdirAll(config.StateDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(config.StateDir(), "renderers")); err != nil {
		t.Fatal(err)
	}
	r.open(t, r.first)
	if entries, err := os.ReadDir(target); err != nil || len(entries) > 0 {
		t.Fatalf("modified an unrelated folder: %v %v", entries, err)
	}
}

func TestRendererCacheBoundaries(t *testing.T) {
	host := "127.0.0.1"
	base := "http://" + host
	for _, loc := range []string{"http://127.0.0.2/description.xml", "http://localhost/dmr", "http://u@" + host + "/dmr", base + "/dmr?q=one", base + "/dmr#fragment", "file:///dmr"} {
		if usableLocation(loc, map[string]bool{host: true, "localhost": true}) {
			t.Fatalf("cacheable %s", loc)
		}
	}
	// A second device element can't contribute the ID for a first one's service.
	const prefix = `<device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>`
	const service = `<serviceList><service><serviceType>` + AVT + `</serviceType><controlURL>/av</controlURL></service></serviceList>`
	const id = `<UDN>uuid:one</UDN>`
	for _, bad := range []string{prefix + service + "</device>" + prefix + id + "</device>", prefix + id + id + service + "</device>", prefix + id + service + "</device>" + prefix + id + "</device>"} {
		if rendererID([]byte("<root>"+bad+"</root>"), base+"/dmr", base+"/av") != "" {
			t.Error("learned an ambiguous renderer identity")
		}
	}
}

func TestReadOnlyRendererHintCannotBlockFreshDiscovery(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	path := hintPath(r.host)
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	r.changed.Store(true)
	r.moved.Store(true)
	r.open(t, r.second)
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(old, after) {
		t.Fatal("read-only hint replaced", err)
	}
}

func TestRendererTimeoutKeepsFirewallAdvice(t *testing.T) {
	r := rendererWithFirewall(t)
	r.open(t, r.first)
	r.ssdp.Enable(false)
	r.hang.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := FindPlayer(ctx, r.host, 0); result <- err }()
	select {
	case <-r.started:
	case <-ctx.Done():
		t.Fatal("direct check never started")
	}
	select {
	case <-r.stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("the direct check used the search budget")
	}
	err := <-result
	if !errors.Is(err, ErrDiscoveryTimeout) || !strings.Contains(err.Error(), "rimokon firewall") {
		t.Fatal(err)
	}
}

// With discovery off, Rimokon looks for no TV it wasn't given the address of. One in the settings is still
// asked for its player, whether or not it has been cast to before: that request goes to its address alone.
func TestRendererWithDiscoveryOff(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	// A name, as only a numeric loopback address is let through while discovery is off. It leads to this computer.
	const host = "localhost"
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	ctx, asked := Insist(ctx)
	if _, err := FindPlayer(ctx, host, 0); err == nil || asked.Load() == 0 {
		t.Fatalf("the TV wasn't asked for its player: %d requests, %v", asked.Load(), err)
	}
	const desc = `<root><device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType><UDN>uuid:local</UDN><serviceList><service><serviceType>` + AVT + `</serviceType><controlURL>/av</controlURL></service></serviceList></device></root>`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, desc)
	}))
	defer s.Close()
	loc, ctrl := s.URL+"/description", s.URL+"/av"
	h := rendererHint{Location: loc, Identity: rendererID([]byte(desc), loc, ctrl)}
	h.save(hintPath(host), hostAddresses(t.Context(), host))
	if p, err := FindPlayer(t.Context(), host, 0); err != nil || p.ctrl != ctrl {
		t.Fatalf("direct check with discovery off: %v, %v", p, err)
	}
}

// A search asks one TV, so an address that stands for a group of devices gets no request.
func TestSearchRefusesAGroupsAddress(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, host := range []string{"239.255.255.250", "224.0.0.1", "255.255.255.255"} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		ctx, asked := Insist(ctx)
		_, err := FindPlayer(ctx, host, 0)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "not one TV's address") || asked.Load() != 0 {
			t.Errorf("%s: %d requests, %v", host, asked.Load(), err)
		}
	}
}
