package caster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/webserve"
)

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
		if v != nil && len(v.only) > 0 && !thisComputer(from) && !slices.Contains(v.only, from) {
			webserve.Error(w, r, 403, "")
			return
		}
	}
	switch {
	case v != nil && parts[0] == "file" && v.File != "":
		if r.Method == http.MethodGet {
			v.asks(from)
		}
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
	var from float64
	if len(parts) > 3 { // /subs/<token>/t<seconds>/subtitles.vtt
		if at := subsAtRe.FindStringSubmatch(parts[2]); at != nil {
			n, _ := strconv.Atoi(at[1])
			from = float64(n)
		}
	}
	if v.delay != 0 {
		data, err = v.delay.render(data, from)
		if err != nil {
			webserve.Error(w, r, 500, "")
			return
		}
	} else {
		data = ShiftSubs(data, from)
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

// ---------- a conversion on its way to a TV ----------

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
