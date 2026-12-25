package caster

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/webserve"
)

// Server hands the TVs their videos, and ffmpeg a link's media.
//
// It listens only where it's needed, and only for as long: on the address that faces each TV
// being cast to (Open), and on 127.0.0.1 while there's a link to relay (Relay). Only those TVs,
// and this computer, get an answer, and only at an address with a random part; the rest get a
// 403 or a 404.
type Server struct {
	Port  int // 0 asks the kernel for a port when the first door opens
	Log   func(level, line string)
	Debug bool // log what the TVs ask for (CAST_DEBUG=1), to see why one won't play something

	boundPort atomic.Int32 // the kernel-selected port for Port == 0

	headerTime time.Duration    // a TV has to send its request's headers in; 10 s when it's 0
	quietTime  time.Duration    // a conversion may say nothing once its TV may have hung up; 30 s when it's 0
	now        func() time.Time // the clock what a TV fetched is timed by (the tests'); time.Now when nil

	mu     sync.Mutex
	doors  map[string]*door // by the address they listen on
	tvs    map[string]int   // the addresses that may connect, and how many TVs have each
	sent   map[string]*Sent // by token
	relays []*relay         // the oldest first
	inside func() *door     // releases the door the relays are behind
}

// door is one listener, shared by those that need its address.
type door struct {
	listener net.Listener
	server   *http.Server
	users    int
	close    context.CancelFunc // ends doorClosed
}

// shutdown waits for Accept to end. It must run outside Server.mu, which Accept
// can need to check whether the connecting TV is admitted.
func (d *door) shutdown() {
	if d != nil {
		d.server.Close()
		d.close()
	}
}

// doorClosed is, in a request's context, the one that's done when the request's door closes. The
// request's own is done sooner: once its TV has no more to say, though it may still read.
type doorClosed struct{}

// guarded turns strangers away as they connect, before they've sent a word to keep.
type guarded struct {
	net.Listener
	s *Server
}

func (g guarded) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		if ip = plainIP(ip); g.s.admits(ip) {
			return c, nil
		}
		if g.s.Debug { // a TV that asks from another address than the one it was given shows here
			g.s.log("", "refused "+ip+", which isn't a TV being cast to")
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(time.Second))
			io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			io.CopyN(io.Discard, c, 64<<10) // closed with its request unread, it might lose the answer
		}()
	}
}

// CannotListen is an address the server couldn't listen on.
type CannotListen struct {
	Address string
	Port    int
	Err     error
	holder  holder // when the port is taken
}

// Error says who has the port, and how to go on. Beam never takes another port by itself: the
// firewall lets TVs reach this one only.
func (e *CannotListen) Error() string {
	why, ok := py.OSError(e.Err)
	if !ok {
		why = e.Err.Error()
	}
	text := fmt.Sprintf("can't listen on %s port %d (%s)", e.Address, e.Port, why)
	if !errors.Is(e.Err, syscall.EADDRINUSE) {
		return text
	}
	if e.holder.pid == 0 {
		text += "; is something else casting? Stop it"
	} else {
		text += ": " + e.holder.String() + " has the port. Stop it"
	}
	return text + ", or set DLNA_PORT to a free port and run: cast quit; rimokon firewall"
}

func (e *CannotListen) Unwrap() error { return e.Err }

// port is the common port of the active doors (or the explicitly configured port).
func (s *Server) port() int {
	if s.Port != 0 {
		return s.Port
	}
	return int(s.boundPort.Load())
}

func (s *Server) log(level, line string) {
	if s.Log != nil {
		s.Log(level, line)
	}
}

// Open lets a TV in: its addresses, at this computer's address that faces it, which has to be
// one address and not all of them. The returned base is what the TV's links start with. done
// lets go of both; the last one closes the door, and with it what's still being sent there.
func (s *Server) Open(facing string, tv []string) (base string, done func(), err error) {
	base, done, err = s.letTV(facing, tv)
	return base, done, withHolder(err)
}

// withHolder adds who has the port. It can take seconds to find out, so nothing waits for it.
func withHolder(err error) error {
	var failed *CannotListen
	if errors.As(err, &failed) && errors.Is(failed.Err, syscall.EADDRINUSE) {
		failed.holder = portHolder(failed.Address, failed.Port)
	}
	return err
}

func (s *Server) letTV(facing string, tv []string) (base string, done func(), err error) {
	ip, err := netip.ParseAddr(facing)
	// Without its zone: "::%lo" is every address too, and IsUnspecified says it isn't
	if ip = ip.WithZone("").Unmap(); err != nil || ip.IsUnspecified() || ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return "", nil, errors.New("can't tell which of this computer's addresses the TV can reach")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	closeDoor, err := s.open(facing)
	if err != nil {
		return "", nil, err
	}
	if s.tvs == nil {
		s.tvs = map[string]int{}
	}
	tv = slices.Clone(tv)
	for i, ip := range tv {
		tv[i] = plainIP(ip)
		s.tvs[tv[i]]++
	}
	return "http://" + net.JoinHostPort(facing, strconv.Itoa(s.port())), sync.OnceFunc(func() {
		s.mu.Lock()
		for _, ip := range tv {
			if s.tvs[ip]--; s.tvs[ip] == 0 {
				delete(s.tvs, ip)
			}
		}
		last := closeDoor()
		s.mu.Unlock()
		last.shutdown()
	}), nil
}

// open listens on an address, or counts one more user of it. The release
// callback runs under s.mu and returns the last user's door for shutdown.
func (s *Server) open(address string) (release func() *door, err error) {
	d := s.doors[address]
	if d == nil {
		// This address alone, never every one of them
		var l net.Listener
		var err error
		port := s.Port
		if len(s.doors) != 0 {
			port = s.port()
		}
		if everyAddressToo && port != 0 {
			err = heldOnEveryAddress(address, port)
		}
		if err == nil {
			l, err = net.Listen("tcp", net.JoinHostPort(address, strconv.Itoa(port)))
		}
		if err != nil {
			return nil, &CannotListen{Address: address, Port: port, Err: err}
		}
		if port == 0 {
			s.boundPort.Store(int32(l.Addr().(*net.TCPAddr).Port))
		}
		ended, end := context.WithCancel(context.Background())
		d = &door{listener: l, close: end, server: &http.Server{Handler: s, ErrorLog: log.New(io.Discard, "", 0),
			ReadHeaderTimeout: cmp.Or(s.headerTime, 10*time.Second), MaxHeaderBytes: 16 << 10, // a TV's are a few hundred bytes
			BaseContext: func(net.Listener) context.Context {
				return context.WithValue(context.Background(), doorClosed{}, ended)
			}}}
		if s.doors == nil {
			s.doors = map[string]*door{}
		}
		s.doors[address] = d
		go d.server.Serve(guarded{l, s})
	}
	d.users++
	return func() *door {
		if d.users--; d.users == 0 {
			delete(s.doors, address)
			// Free the port before another caller can try to open the same address.
			d.listener.Close()
			return d
		}
		return nil
	}, nil
}

// everyAddressToo is whether a door looks first for another program that listens on every
// address with its port. macOS lets a listener with SO_REUSEADDR, as Go's always are, have one
// address while another program has them all: the TV's connections there would come here, and
// neither would say a word. Linux refuses it itself, and there the look would find a door of
// this server's on another address.
var everyAddressToo = runtime.GOOS == "darwin"

// lookAgainAfter is how long a look that found the port taken waits to look once more: another
// program's look holds it for a moment too, and a listener is still there.
const lookAgainAfter = 20 * time.Millisecond

// heldOnEveryAddress is EADDRINUSE when another program listens on every address of address's
// kind (IPv4 or IPv6) with the port: what binding a socket there says, with
// SO_REUSEADDR as the listener would have it, so that a connection that's still closing isn't in
// the way. Nothing is listened on. An error that doesn't tell is none: listening says it then.
func heldOnEveryAddress(address string, port int) error {
	return heldOnEveryAddressWithWait(address, port, func() { time.Sleep(lookAgainAfter) })
}

// The wait separates the two real binds and is injectable for a test that
// holds the first probe's port. Production always waits lookAgainAfter.
func heldOnEveryAddressWithWait(address string, port int, waitBeforeRetry func()) error {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return nil
	}
	family, all := syscall.AF_INET, syscall.Sockaddr(&syscall.SockaddrInet4{Port: port})
	if ip = ip.Unmap(); ip.Is6() {
		family, all = syscall.AF_INET6, &syscall.SockaddrInet6{Port: port}
	}
	syscall.ForkLock.RLock() // as the net package does: not to be passed to a program started meanwhile
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil
	}
	defer syscall.Close(fd)
	if syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1) != nil ||
		family == syscall.AF_INET6 && syscall.SetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, 1) != nil {
		return nil
	}
	err = syscall.Bind(fd, all)
	if errors.Is(err, syscall.EADDRINUSE) {
		waitBeforeRetry()
		err = syscall.Bind(fd, all) // a failed bind leaves the socket as it was
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return os.NewSyscallError("bind", err)
	}
	return nil
}

// plainIP is an address as a connection's is written: an IPv4 one never as IPv6, and no zone.
func plainIP(s string) string {
	s, _, _ = strings.Cut(s, "%")
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return s
}

// secret is a random part of an address, n bytes of it.
func secret(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Sent is what a TV, or several, can fetch: a video as it is or converted, and its subtitles.
type Sent struct {
	File    string      // sent as it is
	Convert *Conversion // or this
	Shared  *sharing    // one run of it, for every TV in a broadcast that plays this format
	Subs    string      // a subtitle file, "" for none
	Cast    bool        // for Cast devices: their web player needs to be let in from another site

	server *Server
	token  string
	ended  context.Context // done once it's taken back
	end    context.CancelFunc
	done   atomic.Bool
	failed atomic.Bool

	mu      sync.Mutex
	fetches map[string]*Fetch // of a conversion, by the address of the TV that fetched it
}

// Fetch counts all bytes received and tracks the most recent continuous run of reads.
type Fetch struct {
	Bytes       int64
	First, Last time.Time // first and last parts of that run
}

// Fetched counts bytes across the requested addresses (all, when none are given).
// For timing, it takes the newest sustained run from one address.
func (v *Sent) Fetched(ips ...string) (f Fetch) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for ip, one := range v.fetches {
		if len(ips) > 0 && !slices.Contains(ips, ip) {
			continue
		}
		f.Bytes += one.Bytes
		if one.Last.Sub(one.First) >= flowFor && one.Last.After(f.Last) {
			f.First, f.Last = one.First, one.Last
		}
	}
	return f
}

// took notes that the TV at this address has taken n more bytes of it.
func (v *Sent) took(from string, n int) {
	if n <= 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.server.clock()
	if v.fetches == nil {
		v.fetches = map[string]*Fetch{}
	}
	f := v.fetches[from]
	if f == nil {
		f = &Fetch{First: now}
		v.fetches[from] = f
	} else if now.Sub(f.Last) > flowGap {
		f.First = now
	}
	f.Bytes, f.Last = f.Bytes+int64(n), now
}

// flowing: a TV that has taken the conversion for a while, and still takes more, plays it, as a
// TV only takes what it has room for. (One that fills its buffer and plays nothing stops taking
// any.) For a TV that never says that it plays (an LG, given a 4K one).
func (f Fetch) flowing(now time.Time) bool {
	return f.Last.Sub(f.First) >= flowFor && now.Sub(f.Last) <= flowGap
}

// How long a TV takes a conversion for before that says it plays it, and the longest it may take
// nothing in between
const (
	flowFor = 15 * time.Second
	flowGap = 3 * time.Second
)

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Send makes something fetchable, at an address of its own.
func (s *Server) Send(v *Sent) {
	v.server, v.token = s, secret(12)
	v.ended, v.end = context.WithCancel(context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sent == nil {
		s.sent = map[string]*Sent{}
	}
	s.sent[v.token] = v
}

// Back takes it back: its address means nothing from now on, and its conversions end.
func (v *Sent) Back() {
	v.server.mu.Lock()
	delete(v.server.sent, v.token)
	v.server.mu.Unlock()
	v.end()
	if v.Shared != nil {
		v.Shared.kill()
	}
}

// Done says whether a conversion has been sent to its end.
func (v *Sent) Done() bool { return v.done.Load() }

// Failed says whether ffmpeg gave up on it the last time: for a shared one, the ffmpeg that the
// TV at those addresses read.
func (v *Sent) Failed(tv ...string) bool {
	if v.Shared != nil {
		brokeOff, _ := v.Shared.end(tv)
		return brokeOff
	}
	return v.failed.Load()
}

// FilePath and StreamPath are what follows the base in the video's address. A conversion starts
// `at` seconds in, and n makes its address a new one for a TV that keeps what it has fetched.
func (v *Sent) FilePath() string {
	return "/file/" + v.token + "/" + py.Quote(v.File[strings.LastIndexByte(v.File, '/')+1:])
}

func (v *Sent) StreamPath(at, n int) string {
	if v.Convert.Music {
		return fmt.Sprintf("/stream/%s/audio.mp3?t=%d&n=%d", v.token, at, n)
	}
	ext := "mkv"
	if v.Convert.MP4 {
		ext = "mp4"
	}
	return fmt.Sprintf("/stream/%s/video.%s?t=%d&n=%d", v.token, ext, at, n)
}

// SubsPath is where the subtitles are, as srt or vtt. A conversion's start is in the path, so
// the name still ends in its kind for the TVs that look at it.
func (v *Sent) SubsPath(ext string, at float64) string {
	from := ""
	if at >= 1 {
		from = "/t" + strconv.Itoa(int(at))
	}
	return "/subs/" + v.token + from + "/subtitles." + ext
}

var mediaMIME = map[string]string{".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".mkv": "video/x-matroska",
	".webm": "video/webm", ".ts": "video/mp2t", ".avi": "video/x-msvideo",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4"}

// MIME is a media file's type, by its name.
func MIME(path string) string {
	_, ext := py.Splitext(path)
	if m := mediaMIME[py.Lower(ext)]; m != "" {
		return m
	}
	return "video/mp4"
}

// Relay gives ffmpeg an address on this computer for each of a link's media; page is the link,
// visited. Without it nothing at home is fetched.
func (s *Server) Relay(media []Media, page *Page) ([]string, error) {
	out, err := s.addRelays(media, page)
	return out, withHolder(err)
}

func (s *Server) addRelays(media []Media, page *Page) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inside == nil {
		inside, err := s.open("127.0.0.1")
		if err != nil {
			return nil, err
		}
		s.inside = inside
	}
	var out []string
	for _, m := range media {
		r := newRelay(secret(24), m, page, s.port())
		r.log = s.log
		s.relays = append(s.relays, r)
		out = append(out, r.address("v", m.URL))
	}
	s.relays = s.relays[max(0, len(s.relays)-relaysKept):] // the oldest: links long gone
	return out, nil
}

// ForgetRelays is for when no link plays, or waits to: their addresses go, and the door to
// them closes. One an ffmpeg still reads goes when that ffmpeg has ended (#625): asking to stop
// it isn't its end.
func (s *Server) ForgetRelays() {
	s.mu.Lock()
	for _, r := range s.relays {
		r.forgotten = true
	}
	last := s.dropRelays()
	s.mu.Unlock()
	last.shutdown()
}

// dropRelays lets go of the forgotten relays that no ffmpeg reads, and the door with the last
// relay, which the caller shuts. The lock is held.
func (s *Server) dropRelays() (last *door) {
	s.relays = slices.DeleteFunc(s.relays, func(r *relay) bool { return r.forgotten && r.readers == 0 })
	if len(s.relays) == 0 && s.inside != nil {
		last = s.inside()
		s.inside = nil
	}
	return last
}

// readRelays is for an ffmpeg that's about to read c: the relays it reads stay until done, after
// it has ended, even once they're forgotten.
func (s *Server) readRelays(c *Conversion) (done func()) {
	if s == nil || c == nil {
		return func() {}
	}
	s.mu.Lock()
	var held []*relay
	for _, in := range c.Inputs {
		u, err := url.Parse(in)
		if !IsURL(in) || err != nil {
			continue
		}
		if parts := strings.Split(u.Path, "/"); len(parts) > 2 && parts[1] == "relay" {
			for _, r := range s.relays {
				if subtle.ConstantTimeCompare([]byte(r.key), []byte(parts[2])) == 1 && !slices.Contains(held, r) {
					r.readers++
					held = append(held, r)
				}
			}
		}
	}
	s.mu.Unlock()
	return sync.OnceFunc(func() {
		if len(held) == 0 {
			return
		}
		s.mu.Lock()
		for _, r := range held {
			r.readers--
		}
		last := s.dropRelays()
		s.mu.Unlock()
		last.shutdown()
	})
}

// Refused is why some of the link's media wasn't fetched, nil when nothing was refused. A
// forgotten relay's reasons are an earlier link's.
func (s *Server) Refused() (why *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.relays {
		if r.forgotten {
			continue
		}
		if w := r.refused(); w != nil && (why == nil || why == errAround) {
			why = w
		}
	}
	return why
}

// wentAround notes that an ffmpeg asked for an address other than the relay's, if it's one of
// Beam's by its login: any program here can ask.
func (s *Server) wentAround(login string) bool {
	s.mu.Lock()
	relays := slices.Clone(s.relays)
	s.mu.Unlock()
	var from *relay
	for _, r := range relays {
		if subtle.ConstantTimeCompare([]byte("Basic "+base64.StdEncoding.EncodeToString([]byte("beam:"+r.login))), []byte(login)) == 1 {
			from = r
		}
	}
	if from == nil {
		return false
	}
	from.refuse(errAround)
	return true
}

// ffmpegEnv is the environment of an ffmpeg that reads a link: the relay is its proxy, for every
// address, so one it finds in the media by itself gets no further than here. The user's own proxy
// is the relay's to use. The login tells that it's this ffmpeg that asks; it isn't the key in the
// relay's address, which is on the command line for all to read. nil, this program's, for a file.
func (s *Server) ffmpegEnv(c *Conversion) []string {
	i := slices.IndexFunc(c.Inputs, IsURL)
	if i < 0 {
		return nil
	}
	login := ""
	if u, err := url.Parse(c.Inputs[i]); err == nil {
		if parts := strings.Split(u.Path, "/"); len(parts) > 2 {
			if r := s.relay(parts[2]); r != nil {
				login = "beam:" + r.login + "@"
			}
		}
	}
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return strings.HasSuffix(strings.ToLower(name), "_proxy")
	})
	return append(env, "http_proxy=http://"+login+"127.0.0.1:"+strconv.Itoa(s.port()), "no_proxy=")
}

func (s *Server) relay(key string) *relay {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *relay
	for _, r := range s.relays {
		if subtle.ConstantTimeCompare([]byte(r.key), []byte(key)) == 1 {
			found = r
		}
	}
	return found
}

func (s *Server) find(token string) *Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found *Sent
	for t, v := range s.sent {
		if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			found = v
		}
	}
	return found
}

// admits says whether an address may ask for anything: a TV that's been let in, or this computer.
func (s *Server) admits(ip string) bool {
	if ip == "127.0.0.1" || ip == "::1" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tvs[ip] > 0
}

// traced tells of an answer as it starts.
type traced struct {
	http.ResponseWriter
	answered func(code int)
}

func (t *traced) WriteHeader(code int) {
	t.answered(code)
	t.ResponseWriter.WriteHeader(code)
}

func (t *traced) Unwrap() http.ResponseWriter { return t.ResponseWriter }

var tokenRe = regexp.MustCompile(`^(/+[^/?]+/+)[^/?]+`)

// withoutToken is an address to log: anyone who read the token could fetch the file while it
// plays.
func withoutToken(address string) string { return tokenRe.ReplaceAllString(address, "${1}-") }

var subsAtRe = regexp.MustCompile(`^t([0-9]{1,9})$`)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	from = plainIP(from)
	own, around := "127.0.0.1:"+strconv.Itoa(s.port()), false
	asked := r.RequestURI
	if r.URL.Host != "" { // a whole address, as a proxy is asked: ffmpeg does (ffmpegEnv)
		around = from == "127.0.0.1" && (r.URL.Host != own || r.URL.Scheme != "http")
		if asked = r.URL.RequestURI(); around {
			asked = "another's" // in the log too
		}
	}
	path, query, _ := strings.Cut(asked, "?")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if s.Debug {
		w = &traced{w, func(code int) {
			s.log("", fmt.Sprintf(`%s "%s %s %s" %d - [%s]`, from, r.Method, withoutToken(asked), r.Proto, code, r.Header.Get("Range")))
		}}
	}
	if around {
		if !s.wentAround(r.Header.Get("Proxy-Authorization")) {
			w.Header()["Proxy-Authenticate"] = []string{`Basic realm="beam"`} // ffmpeg waits to be asked
			webserve.Error(w, r, 407, "")
			return
		}
		webserve.Error(w, r, 403, "")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		webserve.Error(w, r, 501, "Unsupported method ("+py.Repr(r.Method)+")")
		return
	}
	if !s.admits(from) { // let go of since it connected
		webserve.Error(w, r, 403, "")
		return
	}
	if parts[0] == "relay" {
		// For ffmpeg, which asks at the address it was given. Any page in a browser here can
		// reach this port too, under a name of its own that it has pointed at 127.0.0.1
		if from != "127.0.0.1" || r.Host != own {
			webserve.Error(w, r, 403, "")
			return
		}
		if len(parts) == 3 {
			if rel := s.relay(parts[1]); rel != nil {
				rel.serve(w, r, parts[2], func(name, host string) {
					s.log("DEBUG", "the link's header "+name+" wasn't sent to "+host+", which refused the request")
				})
				return
			}
		}
		webserve.Error(w, r, 404, "")
		return
	}
	var v *Sent
	if len(parts) > 1 {
		v = s.find(parts[1])
	}
	switch {
	case v != nil && parts[0] == "file" && v.File != "":
		webserve.File(w, r, v.File, MIME(v.File), v.captions(r, 0), v.letIn())
	case v != nil && parts[0] == "subs" && v.Subs != "":
		v.serveSubs(w, r, path, parts)
	case v != nil && parts[0] == "stream" && v.Convert != nil:
		at, ok := 0.0, true
		if q, _ := url.ParseQuery(query); q.Get("t") != "" {
			at, ok = py.ParseFloat(q.Get("t"))
		}
		if !ok || at < 0 || math.IsInf(at, 0) {
			webserve.Error(w, r, 404, "")
			return
		}
		v.serveStream(w, r, from, at)
	default:
		webserve.Error(w, r, 404, "")
	}
}

// letIn is what a Cast device's web player needs, on the video too when it has subtitles.
func (v *Sent) letIn() map[string]string {
	if !v.Cast {
		return nil
	}
	return map[string]string{"Access-Control-Allow-Origin": "*"}
}

// captions is the subtitles' address for the TV that asks, "" for none.
func (v *Sent) captions(r *http.Request, at float64) string {
	if v.Subs == "" {
		return ""
	}
	return "http://" + r.Host + v.SubsPath("srt", at)
}

func (v *Sent) serveSubs(w http.ResponseWriter, r *http.Request, path string, parts []string) {
	data, err := os.ReadFile(v.Subs)
	if err != nil {
		webserve.Error(w, r, 404, "")
		return
	}
	if len(parts) > 3 { // /subs/<token>/t<seconds>/subtitles.vtt
		if at := subsAtRe.FindStringSubmatch(parts[2]); at != nil {
			n, _ := strconv.Atoi(at[1])
			data = ShiftSubs(data, float64(n))
		}
	}
	h := w.Header()
	h["Content-Type"] = []string{"text/srt"}
	if strings.HasSuffix(path, ".vtt") {
		data = ToVTT(data)
		h["Content-Type"] = []string{"text/vtt"}
	}
	for k, x := range v.letIn() {
		h[k] = []string{x}
	}
	h["Content-Length"] = []string{strconv.Itoa(len(data))}
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		w.Write(data)
	}
}

// serveStream converts the video for this one request, from `at` seconds in, until the TV hangs
// up, the video is taken back, or the TV's door closes.
func (v *Sent) serveStream(w http.ResponseWriter, r *http.Request, from string, at float64) {
	h := w.Header()
	h["Content-Type"] = []string{v.Convert.mime()}
	for k, x := range v.letIn() {
		h[k] = []string{x}
	}
	h["transferMode.dlna.org"] = []string{"Streaming"}
	h["contentFeatures.dlna.org"] = []string{"DLNA.ORG_OP=00;DLNA.ORG_FLAGS=" + webserve.DLNAFlags}
	if subs := v.captions(r, at); subs != "" {
		h["CaptionInfo.sec"] = []string{subs}
	}
	// It ends with the connection: no length is known, and a TV's player may not know chunks
	h["Connection"], h["Transfer-Encoding"] = []string{"close"}, []string{"identity"}
	w.WriteHeader(200)
	if r.Method == http.MethodHead {
		return
	}
	out := http.NewResponseController(w)
	out.Flush() // the TV has its headers before ffmpeg has anything
	// Not the request's context: that's done as soon as a TV shuts its side of the connection
	// for writing, which one that still reads may do
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	end := func() {
		stop()
		out.SetWriteDeadline(time.Now()) // a TV that has stopped reading holds nothing up
	}
	defer context.AfterFunc(v.ended, end)()
	if closed, ok := r.Context().Value(doorClosed{}).(context.Context); ok {
		defer context.AfterFunc(closed, end)()
	}
	log := v.server.log
	to := &watched{ResponseWriter: w, took: func(n int) { v.took(from, n) }}
	// Once the TV has shut its side it may have hung up, which shows only when something is sent
	// to it. ffmpeg may have nothing to send for as long as it likes (a server that doesn't
	// answer), so then it has some time to say something
	defer context.AfterFunc(r.Context(), func() {
		shut := time.Now().UnixNano()
		quiet := cmp.Or(v.server.quietTime, 30*time.Second)
		for ctx.Err() == nil {
			wait, expired := to.quietDelay(to.last.Load(), shut, quiet)
			if expired {
				end()
				return
			}
			if wait == 0 { // a newer write won; observe it before waiting
				continue
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	})()
	if v.Shared != nil {
		if rd := v.Shared.attach(from, end); rd != nil {
			v.Shared.read(ctx, rd, to)
			return
		}
		log("INFO", "a TV asked for the broadcast's stream after its start had gone; it gets one of its own")
		v.Shared.goesAlone(from)
		at = v.Shared.at
	}
	read := v.server.readRelays(v.Convert)
	wrote, err := v.Convert.run(ctx, v.server.ffmpegEnv(v.Convert), to, at, log)
	read() // ffmpeg has ended
	var failed *exec.ExitError
	if v.Shared != nil {
		v.Shared.endsAlone(from, errors.As(err, &failed)) // that TV's, and no other's
	} else {
		v.failed.Store(errors.As(err, &failed))
	}
	if v.server.Debug {
		how := "ffmpeg ended"
		if errors.Is(err, errHungUp) {
			how = "the TV hung up"
		}
		log("INFO", fmt.Sprintf("stream ended: %d bytes sent, %s", wrote, how))
	}
	if err == nil && v.Shared != nil {
		v.Shared.finish(from)
	} else if err == nil {
		v.done.Store(true)
	}
}

// watched notes when something was last sent to a TV.
type watched struct {
	http.ResponseWriter
	last atomic.Int64 // a Unix timestamp, sending or quietExpired
	took func(n int)  // for each part the TV has taken
}

// sending is while the TV takes what it's sent, which can be long when it's paused. One that has
// gone makes the sending fail, so it needs no time limit.
const (
	sending      = math.MaxInt64
	quietExpired = math.MinInt64
)

func (w *watched) quietDelay(last, shut int64, quiet time.Duration) (time.Duration, bool) {
	if last == sending {
		return quiet, false
	}
	if since := time.Since(time.Unix(0, max(last, shut))); since < quiet {
		return quiet - since, false
	}
	// Claim expiration only for the observed idle period, before the
	// converter can begin another write. Otherwise observe its newer state.
	return 0, w.last.CompareAndSwap(last, quietExpired)
}

func (w *watched) Write(p []byte) (int, error) {
	for {
		last := w.last.Load()
		if last == quietExpired {
			return 0, errHungUp
		}
		if w.last.CompareAndSwap(last, sending) {
			break
		}
	}
	defer func() { w.last.Store(time.Now().UnixNano()) }()
	n, err := w.ResponseWriter.Write(p)
	if err == nil {
		err = http.NewResponseController(w.ResponseWriter).Flush()
	}
	if err == nil && w.took != nil {
		w.took(n)
	}
	return n, err
}

var errHungUp = errors.New("the TV hung up")

// converting counts the conversions that run: a service that ends waits for theirs to.
var converting atomic.Int32

// run converts the video into w, with ffmpeg in this environment (ffmpegEnv), on the CPU when the
// graphics card's encoder refuses it.
func (c *Conversion) run(ctx context.Context, env []string, w io.Writer, at float64, log func(level, line string)) (wrote int64, err error) {
	converting.Add(1)
	defer converting.Add(-1)
	wrote, err = c.stream(ctx, env, w, at, false, log)
	var failed *exec.ExitError
	if wrote == 0 && c.Fallback != nil && errors.As(err, &failed) { // before anything came out of it
		log("WARN", "hardware encode produced no output; falling back to libx264")
		wrote, err = c.stream(ctx, env, w, at, true, log)
	}
	return wrote, err
}

// stream runs ffmpeg once, its output going to w, and says how much it wrote. There's no error
// when ffmpeg got to the end of the video. Stopped by ctx, or by w failing (errHungUp), ffmpeg
// is killed, and it has gone when this returns.
func (c *Conversion) stream(ctx context.Context, env []string, w io.Writer, at float64, onCPU bool, log func(level, line string)) (wrote int64, err error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	cmd := exec.CommandContext(ctx, "ffmpeg", c.Args(at, onCPU)...)
	cmd.Env, cmd.WaitDelay = env, time.Second
	said := &tail{}
	cmd.Stderr = said
	made, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		log("WARN", "ffmpeg can't run")
		return 0, err
	}
	chunk := make([]byte, 1<<16)
	for {
		n, rerr := made.Read(chunk)
		if n > 0 {
			m, werr := w.Write(chunk[:n])
			wrote += int64(m)
			if werr != nil {
				stop(errHungUp)
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return wrote, context.Cause(ctx)
	}
	if errors.Is(err, exec.ErrWaitDelay) { // it ended well; a child of its own hadn't
		err = nil
	}
	if line := said.line(); err != nil && line != "" {
		log("", "ffmpeg: "+withoutLinks(line)) // the relay's address has its key in it
	}
	return wrote, err
}

// tail keeps the end of what's written to it: ffmpeg says last why it failed, and can say a
// great deal before.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	t.buf = t.buf[max(0, len(t.buf)-1<<16):]
	return len(p), nil
}

// line is the last one that says something.
func (t *tail) line() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(py.Strip(py.DecodeIgnore(t.buf)), "\n")
	return py.Strip(lines[len(lines)-1])
}
