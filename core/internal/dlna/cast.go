package dlna

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/webserve"
)

// escape is xml.sax.saxutils.escape: &, < and >.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// truncateUTF8 keeps a title under ~128 bytes of UTF-8: LG's player ignores longer ones.
func truncateUTF8(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return py.RStrip(py.DecodeIgnore([]byte(text[:max-3]))) + "…"
}

func didlVideoMetadata(title, url, mime, subsURL string) string {
	return didlVideo(title, url, "http-get:*:"+mime+":*", subsURL)
}

func didlVideo(title, url, protocol, subsURL string) string {
	sub := ""
	if subsURL != "" {
		sub = `<res protocolInfo="http-get:*:text/srt:*">` + escape(subsURL) + `</res>` +
			`<sec:CaptionInfoEx sec:type="srt">` + escape(subsURL) + `</sec:CaptionInfoEx>`
	}
	return `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" ` +
		`xmlns:sec="http://www.sec.co.kr/">` +
		`<item id="0" parentID="-1" restricted="1"><dc:title>` + escape(truncateUTF8(title, 110)) + `</dc:title>` +
		`<upnp:class>object.item.videoItem</upnp:class>` +
		`<res protocolInfo="` + protocol + `">` + escape(url) + `</res>` + sub + `</item></DIDL-Lite>`
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// findSubs: movie.mkv -> movie.srt, else the first of movie.*.srt.
func findSubs(path string) string {
	base, _ := py.Splitext(path)
	if isFile(base + ".srt") {
		return base + ".srt"
	}
	esc := strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`).Replace(base)
	found, _ := filepath.Glob(esc + ".*.srt")
	if len(found) > 0 {
		return found[0]
	}
	return ""
}

// findTime is how long localIPFor looks host up for (a var for tests).
var findTime = 10 * time.Second

// localIPFor is the address this machine reaches host from (no packet is sent).
func localIPFor(ctx context.Context, host string) (string, error) {
	c, err := netdial.Dialer{Timeout: findTime}.DialContext(ctx, "udp4", net.JoinHostPort(host, "9"))
	if err != nil {
		return "", fmt.Errorf("can't reach %s: %s", host, reasonFor(err))
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String(), nil
}

// ---------- the HTTP server the TV fetches from ----------

type server struct {
	path, mime, subs, subsURL string
	clients                   map[string]bool
	fetched                   atomic.Bool
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		webserve.Error(w, r, 501, fmt.Sprintf("Unsupported method (%s)", py.Repr(r.Method)))
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !s.clients[ip] {
		webserve.Error(w, r, 403, "") // another machine on the LAN
		return
	}
	body := r.Method == "GET"
	if s.subs != "" && strings.HasSuffix(r.RequestURI, ".srt") {
		data, err := os.ReadFile(s.subs)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		h := w.Header()
		h["Content-Type"] = []string{"text/srt"}
		h["Content-Length"] = []string{strconv.Itoa(len(data))}
		w.WriteHeader(200)
		if body {
			w.Write(data)
		}
		return
	}
	if body {
		s.fetched.Store(true)
	}
	webserve.File(w, r, s.path, s.mime, s.subsURL, nil)
}

// ---------- dlna cast ----------

// out writes to stdout until stopped: once Ctrl-C has been handled, the loop that
// follows playback mustn't print over "stopped.".
type out struct {
	mu      sync.Mutex
	stopped bool
}

func (o *out) print(s string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.stopped {
		io.WriteString(stdout, s)
	}
}

// dieBySignal ends the process as the signal would have (Python's uncaught
// KeyboardInterrupt does the same).
func dieBySignal(sig os.Signal) {
	signal.Reset()
	if s, ok := sig.(syscall.Signal); ok {
		syscall.Kill(os.Getpid(), s)
		time.Sleep(time.Second)
	}
	os.Exit(130)
}

// play starts the TV's player, which has wait to answer (a var for tests).
var play = func(ctx context.Context, ctrl string, wait time.Duration) error {
	_, err := soap(ctx, ctrl, AVT, "Play", []arg{{"InstanceID", "0"}, {"Speed", "1"}}, wait)
	return err
}

// cast is dlna cast: it serves the file on port and plays it on the TV at host until the
// TV stops or a signal stops it. A signal before the cast starts ends the process as the
// signal would (dieBySignal).
func cast(ctx context.Context, host, path, subs string, port int) error {
	if !isFile(path) {
		return errors.New("no such file: " + path)
	}
	if subs != "" && !isFile(subs) {
		return errors.New("no such subtitle file: " + subs)
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if subs == "" {
		subs = findSubs(path)
	}
	// The bar widget stops a cast with SIGTERM; both it and Ctrl-C stop the TV.
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGTERM)
	if !signal.Ignored(syscall.SIGINT) { // one a script runs in the background ignores it
		signal.Notify(sigs, syscall.SIGINT)
	}
	setupDone := make(chan struct{})
	late := make(chan os.Signal, 1) // a signal this goroutine took after setup was done
	handedOff := make(chan struct{})
	go func() {
		defer close(handedOff)
		select {
		case sig := <-sigs:
			select {
			case <-setupDone: // both were ready: the cast has started, so it stops the TV
				late <- sig
			default:
				dieBySignal(sig) // before the cast starts, as Python's traceback did
			}
		case <-setupDone:
		}
	}()

	mime := guessType(path)
	if mime == "" {
		mime = "video/mp4"
	}
	myIP, err := localIPFor(ctx, host)
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	base := "http://" + net.JoinHostPort(myIP, strconv.Itoa(port))
	url := base + "/" + py.Quote(name)
	subsURL := ""
	if subs != "" {
		subsURL = base + "/subtitles.srt"
	}
	clients := map[string]bool{"127.0.0.1": true, "::1": true, myIP: true}
	for a := range hostAddresses(ctx, host) {
		clients[a] = true
	}
	srv := &server{path: path, mime: mime, subs: subs, subsURL: subsURL, clients: clients}
	ln, err := net.Listen("tcp4", net.JoinHostPort(myIP, strconv.Itoa(port)))
	if err != nil {
		why, ok := py.OSError(err)
		if !ok {
			why = err.Error()
		}
		return fmt.Errorf("can't listen on port %d: %s", port, why)
	}
	go (&http.Server{Handler: srv, ReadHeaderTimeout: time.Minute, ErrorLog: log.New(io.Discard, "", 0)}).Serve(ln)

	didl := didlVideoMetadata(name, url, mime, subsURL)
	ctrl, err := findService(ctx, host, AVT, port)
	if err != nil {
		return err
	}
	soap(ctx, ctrl, AVT, "Stop", []arg{{"InstanceID", "0"}}, 10*time.Second) // clear a session an earlier run left stuck
	if _, err := soap(ctx, ctrl, AVT, "SetAVTransportURI", []arg{{"InstanceID", "0"}, {"CurrentURI", escape(url)},
		{"CurrentURIMetaData", escape(didl)}}, 10*time.Second); err != nil {
		return err
	}
	// LG holds the Play request ~30s while its player opens, then answers 500 and plays
	// anyway, so don't wait on the reply; watch the transport state instead.
	go play(ctx, ctrl, 60*time.Second)
	with := ""
	if subs != "" {
		with = " with subtitles " + filepath.Base(subs)
	}
	o := &out{}
	o.print("casting " + name + with + ". Ctrl-C to stop.\n")
	close(setupDone)
	<-handedOff // from here on, a signal reaches the select below (or is in late)
	tty := isatty(os.Stdout.Fd())

	done := make(chan struct{})
	followCtx, stopFollow := context.WithCancel(ctx)
	defer stopFollow()
	go func() {
		follow(followCtx, o, ctrl, host, srv, tty, port)
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-sigs:
	case <-late:
	}
	go func() { dieBySignal(<-sigs) }() // a second Ctrl-C while stopping
	o.mu.Lock()
	o.stopped = true
	o.mu.Unlock()
	// Finish the polling goroutine before telling the TV to stop, so a
	// delayed transport or position request cannot follow the Stop action.
	stopFollow()
	<-done
	soap(ctx, ctrl, AVT, "Stop", []arg{{"InstanceID", "0"}}, 10*time.Second)
	io.WriteString(stdout, "\nstopped.\n")
	return nil
}

// follow waits for the TV to play the file, then prints its position until it stops.
func follow(ctx context.Context, o *out, ctrl, host string, srv *server, tty bool, port int) {
	playing := false
	for i := 0; i < 60 && ctx.Err() == nil; i++ {
		if srv.fetched.Load() && transportState(ctx, ctrl) == "PLAYING" {
			o.print("playing on the TV.\n")
			playing = true
			break
		}
		if !waitPoll(ctx, time.Second) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	if !srv.fetched.Load() {
		o.print(fmt.Sprintf("\nThe TV hasn't fetched the file after 60s. The firewall is probably blocking it.\n"+
			"Fix it once with:  rimokon firewall   (or: sudo ufw allow from %s to any port %d)\n"+
			"Still waiting; Ctrl-C to stop.\n", host, port))
	}
	// Follow playback; once the TV has stopped (the video ended, or another app took over)
	// for a few seconds in a row, we're done.
	idle := 0
	for ctx.Err() == nil {
		state := transportState(ctx, ctrl)
		switch {
		case state == "PLAYING" || state == "PAUSED_PLAYBACK" || state == "TRANSITIONING":
			playing, idle = true, 0
			pos, posOK, total, totalOK := position(ctx, ctrl)
			if !totalOK {
				total = 0
			}
			if posOK {
				if tty {
					shown := "?"
					if total != 0 {
						shown = hms(total)
					}
					o.print(fmt.Sprintf("\r%s / %s  %s  ", hms(pos), shown,
						strings.ReplaceAll(py.Lower(state), "_playback", "")))
				} else {
					o.print(fmt.Sprintf("position %d %d %s\n", pos, total, state))
				}
			}
		case playing && (state == "STOPPED" || state == "NO_MEDIA_PRESENT"):
			idle++
			if idle >= 3 {
				if tty {
					o.print("\nfinished.\n")
				} else {
					o.print("finished.\n")
				}
				return
			}
		}
		if !waitPoll(ctx, 2*time.Second) {
			return
		}
	}
}

func waitPoll(ctx context.Context, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}
