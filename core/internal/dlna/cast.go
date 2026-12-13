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

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

// dlnaFlags are the DLNA.ORG_FLAGS the server sends: streaming, with Range seeking.
const dlnaFlags = "01700000000000000000000000000000"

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
		`<res protocolInfo="http-get:*:` + mime + `:*">` + escape(url) + `</res>` + sub + `</item></DIDL-Lite>`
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

var errorPage = `<!DOCTYPE HTML>
<html lang="en">
    <head>
        <meta charset="utf-8">
        <style type="text/css">
            :root {
                color-scheme: light dark;
            }
        </style>
        <title>Error response</title>
    </head>
    <body>
        <h1>Error response</h1>
        <p>Error code: %d</p>
        <p>Message: %s.</p>
        <p>Error code explanation: %d - %s.</p>
    </body>
</html>
`

var errorText = map[int][2]string{
	403: {"Forbidden", "Request forbidden -- authorization will not help"},
	416: {"Range Not Satisfiable", "Cannot satisfy request range"},
	501: {"Not Implemented", "Server does not support this operation"},
}

// sendError answers as Python's BaseHTTPRequestHandler.send_error does.
func sendError(w http.ResponseWriter, r *http.Request, code int, message string) {
	t := errorText[code]
	if message == "" {
		message = t[0]
	}
	body := fmt.Sprintf(errorPage, code, htmlEscape(message), code, htmlEscape(t[1]))
	h := w.Header()
	h["Connection"] = []string{"close"}
	h["Content-Type"] = []string{"text/html;charset=utf-8"}
	h["Content-Length"] = []string{strconv.Itoa(len(body))}
	w.WriteHeader(code)
	if r.Method != "HEAD" {
		io.WriteString(w, body)
	}
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		sendError(w, r, 501, fmt.Sprintf("Unsupported method (%s)", py.Repr(r.Method)))
		return
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !s.clients[ip] {
		sendError(w, r, 403, "") // another machine on the LAN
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
	serveRangeFile(w, r, s.path, s.mime, body, s.subsURL)
}

// parseByteRange reads a Range header against a file of size bytes: "full", "partial"
// (start to end) or "invalid" (416), as tvcommon.parse_byte_range.
func parseByteRange(header string, size int64) (kind string, start, end int64) {
	rest, ok := strings.CutPrefix(header, "bytes=")
	if !ok {
		return "full", 0, size - 1
	}
	a := leadingDigits(rest)
	rest = rest[len(a):]
	if !strings.HasPrefix(rest, "-") {
		return "full", 0, size - 1
	}
	b := leadingDigits(rest[1:])
	if a == "" && b == "" {
		return "full", 0, size - 1
	}
	if size <= 0 {
		return "invalid", 0, -1
	}
	if a != "" {
		start = digitsValue(a)
		end = size - 1
		if b != "" {
			end = digitsValue(b)
		}
	} else {
		suffix := digitsValue(b)
		if suffix <= 0 {
			return "invalid", 0, -1
		}
		start = max(0, size-suffix)
		end = size - 1
	}
	end = min(end, size-1)
	if start >= size || start > end {
		return "invalid", 0, -1
	}
	return "partial", start, end
}

// latin1 is a header's bytes as Python's http.server reads them (ISO-8859-1): one
// character per byte, so a UTF-8 digit like "٣" isn't a digit there.
func latin1(s string) string {
	r := make([]rune, len(s))
	for i := 0; i < len(s); i++ {
		r[i] = rune(s[i])
	}
	return string(r)
}

func leadingDigits(s string) string {
	for i, r := range s {
		if py.DigitValue(r) < 0 {
			return s[:i]
		}
	}
	return s
}

// serveRangeFile serves path with Range seeking and the DLNA streaming headers, with
// their names in the case TVs expect.
func serveRangeFile(w http.ResponseWriter, r *http.Request, path, mime string, body bool, subsURL string) {
	st, err := os.Stat(path)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	size := st.Size()
	kind, start, end := parseByteRange(latin1(r.Header.Get("Range")), size)
	if kind == "invalid" {
		sendError(w, r, 416, "")
		return
	}
	h := w.Header()
	status := 200
	if kind == "partial" {
		status = 206
		h["Content-Range"] = []string{fmt.Sprintf("bytes %d-%d/%d", start, end, size)}
	}
	length := int64(0)
	if size != 0 {
		length = end - start + 1
	}
	h["Content-Type"] = []string{mime}
	h["Accept-Ranges"] = []string{"bytes"}
	h["Content-Length"] = []string{strconv.FormatInt(length, 10)}
	h["transferMode.dlna.org"] = []string{"Streaming"}
	h["contentFeatures.dlna.org"] = []string{"DLNA.ORG_OP=01;DLNA.ORG_FLAGS=" + dlnaFlags}
	if subsURL != "" {
		h["CaptionInfo.sec"] = []string{subsURL}
	}
	w.WriteHeader(status)
	if !body || length == 0 {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return
	}
	io.CopyN(w, f, length)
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
	go soap(ctx, ctrl, AVT, "Play", []arg{{"InstanceID", "0"}, {"Speed", "1"}}, 60*time.Second)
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
	go func() {
		follow(ctx, o, ctrl, host, srv, tty, port)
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
	soap(ctx, ctrl, AVT, "Stop", []arg{{"InstanceID", "0"}}, 10*time.Second)
	io.WriteString(stdout, "\nstopped.\n")
	return nil
}

// follow waits for the TV to play the file, then prints its position until it stops.
func follow(ctx context.Context, o *out, ctrl, host string, srv *server, tty bool, port int) {
	playing := false
	for i := 0; i < 60; i++ {
		if srv.fetched.Load() && transportState(ctx, ctrl) == "PLAYING" {
			o.print("playing on the TV.\n")
			playing = true
			break
		}
		time.Sleep(time.Second)
	}
	if !srv.fetched.Load() {
		o.print(fmt.Sprintf("\nThe TV hasn't fetched the file after 60s. The firewall is probably blocking it.\n"+
			"Fix it once with:  beam firewall   (or: sudo ufw allow from %s to any port %d)\n"+
			"Still waiting; Ctrl-C to stop.\n", host, port))
	}
	// Follow playback; once the TV has stopped (the video ended, or another app took over)
	// for a few seconds in a row, we're done.
	idle := 0
	for {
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
		time.Sleep(2 * time.Second)
	}
}
