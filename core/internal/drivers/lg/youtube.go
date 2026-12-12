package lg

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
)

// Driving the YouTube app the way a phone's cast button does (ytlounge.py): DIAL (the TV's
// port 36866) starts the app and names its screen, and YouTube's lounge service tells that
// screen what to play.

const youtubeApp = "youtube.leanback.v4"

// lounge is YouTube's lounge service (tests serve their own).
var lounge = "https://www.youtube.com/api/lounge"

// dialPort is the TV's DIAL port (tests change it).
var dialPort = 36866

var ytOrigin = map[string]string{"Origin": "https://www.youtube.com"}

// youtubeError is the TV's YouTube app that can't be reached or started.
type youtubeError struct{ msg string }

func (e youtubeError) Error() string { return e.msg }

// httpStatusError is urllib's HTTPError.
type httpStatusError struct {
	code   int
	reason string
}

func (e httpStatusError) Error() string { return fmt.Sprintf("HTTP Error %d: %s", e.code, e.reason) }

// urlError is how urllib says a request didn't get through: "<urlopen error ...>".
type urlError struct {
	reason        string
	headerTimeout bool // no answer in time once connected: Python's bare TimeoutError from getresponse()
}

func (e urlError) Error() string { return "<urlopen error " + e.reason + ">" }

// deadlineConn sets a deadline before each read and write: a timeout as Python's socket
// timeout is, per operation, not for the whole request.
type deadlineConn struct {
	net.Conn
	timeout time.Duration
}

func (c deadlineConn) Read(b []byte) (int, error) {
	c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	return c.Conn.Read(b)
}

func (c deadlineConn) Write(b []byte) (int, error) {
	c.Conn.SetWriteDeadline(time.Now().Add(c.timeout))
	return c.Conn.Write(b)
}

func client(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	return &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return deadlineConn{c, timeout}, nil
		},
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}}
}

// errClosed is a server that hung up without answering: http.client's RemoteDisconnected,
// which urlopen lets through as it is.
var errClosed = errors.New("Remote end closed connection without response")

// pyURLError turns a request's failure into what urllib raises. Go's *url.Error names the
// whole link, which may carry a secret (devmode's ?sessionToken=), so only what's inside
// it is said, and scrub takes out any link left.
func pyURLError(err error, rawURL string) error {
	var he httpStatusError
	if errors.As(err, &he) {
		return he
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errClosed
	}
	if s, ok := py.OSError(err); ok {
		return urlError{reason: scrub(s, rawURL)}
	}
	return urlError{reason: scrub(err.Error(), rawURL)}
}

// scrub takes the link, and its query on its own, out of an error's text.
func scrub(text, rawURL string) string {
	if rawURL != "" {
		text = strings.ReplaceAll(text, rawURL, "the link")
	}
	if i := strings.IndexByte(rawURL, '?'); i >= 0 && i < len(rawURL)-1 {
		text = strings.ReplaceAll(text, rawURL[i+1:], "...")
	}
	return text
}

// openURL is urllib.request.urlopen: GET, or POST data. A response that isn't 2xx is an
// httpStatusError.
func openURL(rawURL string, data []byte, headers map[string]string, timeout time.Duration) (*http.Response, error) {
	method := "GET"
	var body io.Reader
	if data != nil {
		method, body = "POST", strings.NewReader(string(data))
	}
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		return nil, pyURLError(err, rawURL)
	}
	req.Header.Set("User-Agent", "Python-urllib/3")
	if data != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client(timeout).Do(req)
	if err != nil {
		var op *net.OpError
		if ws.IsTimeout(err) && !(errors.As(err, &op) && op.Op == "dial") {
			return nil, urlError{reason: "timed out", headerTimeout: true}
		}
		return nil, pyURLError(err, rawURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, httpStatusError{resp.StatusCode, strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)))}
	}
	return resp, nil
}

// fetchText is tvcommon.http: the body as text (bad UTF-8 dropped).
func fetchText(rawURL string, data []byte, headers map[string]string, timeout time.Duration) (string, error) {
	resp, err := openURL(rawURL, data, headers, timeout)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return "", errors.New("IncompleteRead") // a body cut short
		}
		if s, ok := py.OSError(err); ok {
			return "", errors.New(scrub(s, rawURL))
		}
		return "", errors.New(scrub(err.Error(), rawURL))
	}
	return py.DecodeIgnore(b), nil
}

// kv is one form or query field, in order.
type kv struct{ k, v string }

// urlencode is urllib.parse.urlencode of a dict, in its order.
func urlencode(fields []kv) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = url.QueryEscape(f.k) + "=" + url.QueryEscape(f.v)
	}
	return strings.Join(parts, "&")
}

func with(fields []kv, more ...kv) []kv {
	out := append([]kv(nil), fields...)
	for _, m := range more {
		found := false
		for i := range out {
			if out[i].k == m.k {
				out[i].v, found = m.v, true
			}
		}
		if !found {
			out = append(out, m)
		}
	}
	return out
}

var (
	screenIDRe = regexp.MustCompile(`<screenId>([^<]+)</screenId>`)
	dialState  = regexp.MustCompile(`<state>([^<]*)</state>`)
)

// dialApps are the webOS apps DIAL knows, by their DIAL name: what it launched, SSAP
// can't close (#147).
var dialApps = map[string]string{youtubeApp: "YouTube"}

// dialWait is how long youtubeScreen takes at most; reattach how many seconds a running
// app launched over DIAL again has to name its screen; ytSettle how long a just-started one
// gets to reach YouTube before it's told what to play (tests shorten them).
var (
	dialWait = 45 * time.Second
	reattach = 10
	ytSettle = 5 * time.Second
)

func dialURL(host, name string) string {
	return fmt.Sprintf("http://%s/apps/%s", net.JoinHostPort(host, fmt.Sprint(dialPort)), name)
}

// dialYoutube is the YouTube app's DIAL state ("running", "stopped", ...) and its lounge
// screen id.
func dialYoutube(host string) (state, screen string, err error) {
	return dialYoutubeIn(host, 5*time.Second)
}

func dialYoutubeIn(host string, timeout time.Duration) (state, screen string, err error) {
	xml, err := fetchText(dialURL(host, "YouTube"), nil, ytOrigin, timeout)
	if err != nil {
		return "", "", err
	}
	m := dialState.FindStringSubmatch(xml)
	if m == nil {
		return "", "", errors.New("'NoneType' object has no attribute 'group'")
	}
	if s := screenIDRe.FindStringSubmatch(xml); s != nil {
		screen = s[1]
	}
	return m[1], screen, nil
}

// dialStop stops an app over DIAL (DELETE its run link), all of it (the reply's body
// too) within timeout.
func dialStop(host, name string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	link := dialURL(host, name) + "/run"
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, link, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Python-urllib/3")
	for k, v := range ytOrigin {
		req.Header.Set(k, v)
	}
	resp, err := client(timeout).Do(req)
	if err != nil {
		return pyURLError(err, link)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpStatusError{resp.StatusCode, strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)))}
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return pyURLError(err, link)
	}
	return nil
}

// launched is when this process last launched YouTube over DIAL, by host.
var (
	launchedMu sync.Mutex
	launched   = map[string]time.Time{}
)

// youtubeScreen starts the YouTube app if needed and returns its lounge screen id. It
// gives up after about wait in all, the requests' own timeouts included.
//
// A YouTube started on the TV (its launcher, lgtv app) and then left in the background
// says "running" over DIAL without a screen id. Launched over DIAL again it re-attaches
// and names one; if it still doesn't within reattach seconds, it's stopped over DIAL and
// started afresh (#148). Only one that was running before: never one this process
// launched over DIAL moments ago, which may only be starting.
func youtubeScreen(host string, wait time.Duration) (string, error) {
	deadline := time.Now().Add(wait)
	left := func() time.Duration { return time.Until(deadline) }
	timeout := func() time.Duration { return max(500*time.Millisecond, min(5*time.Second, left())) }
	didLaunch := false
	launch := func() error {
		didLaunch = true
		if _, err := fetchText(dialURL(host, "YouTube"), []byte{}, ytOrigin, timeout()); err != nil {
			return err
		}
		launchedMu.Lock()
		launched[host] = time.Now()
		launchedMu.Unlock()
		return nil
	}
	// poll is the screen id once the app runs with one; "" at until
	poll := func(until time.Time) (string, error) {
		for time.Now().Before(until) {
			time.Sleep(max(0, min(time.Second, time.Until(until))))
			st, screen, err := dialYoutubeIn(host, timeout())
			if err != nil {
				return "", err
			}
			if st == "running" && screen != "" {
				return screen, nil
			}
		}
		return "", nil
	}
	screen, err := func() (string, error) {
		st, screen, err := dialYoutubeIn(host, timeout())
		if err != nil || st == "running" && screen != "" {
			return screen, err
		}
		launchedMu.Lock()
		last, ok := launched[host]
		launchedMu.Unlock()
		stoppable := st == "running" && (!ok || time.Since(last) > dialWait)
		if err := launch(); err != nil {
			return "", err
		}
		until := deadline
		if stoppable {
			until = time.Now().Add(time.Duration(reattach) * time.Second)
			if until.After(deadline) {
				until = deadline
			}
		}
		if screen, err = poll(until); err != nil || screen != "" || !stoppable || left() <= 0 {
			return screen, err
		}
		if err := dialStop(host, "YouTube", timeout()); err != nil { // the TV answers DIAL, but won't stop it
			return "", youtubeError{fmt.Sprintf("couldn't stop the TV's YouTube app over DIAL to start it again (%v)", err)}
		}
		for left() > 0 {
			now, _, err := dialYoutubeIn(host, timeout())
			if err != nil {
				return "", err
			}
			if now != "running" {
				break
			}
			time.Sleep(max(0, min(time.Second, left())))
		}
		if left() <= 0 {
			return "", nil
		}
		if err := launch(); err != nil {
			return "", err
		}
		return poll(deadline)
	}()
	var ye youtubeError
	if errors.As(err, &ye) {
		return "", ye
	}
	if err != nil {
		return "", youtubeError{fmt.Sprintf("can't reach the TV's YouTube app over DIAL (%v); is the TV on?", err)}
	}
	if screen == "" {
		return "", youtubeError{"the TV's YouTube app didn't give a screen id"}
	}
	if didLaunch {
		time.Sleep(ytSettle) // let the app reach YouTube before it's told what to play
	}
	return screen, nil
}

type loungeEvent struct {
	n    int
	name string
	data any
}

// loungeEvents are the events in a lounge reply. A reply is pieces of "<length>\n<json
// list>", a list spread over several lines; a piece is taken as whole once it parses.
func loungeEvents(lines func() (string, bool), each func(loungeEvent) bool) {
	var piece []string
	inPiece := false
	for {
		line, ok := lines()
		if !ok {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if !inPiece {
			if py.IsDigits(line) {
				inPiece, piece = true, nil
			}
			continue
		}
		piece = append(piece, line)
		if !strings.HasSuffix(line, "]") {
			continue
		}
		v, err := py.Load([]byte(strings.Join(piece, "\n")))
		if err != nil {
			continue
		}
		inPiece = false
		list, _ := v.([]any)
		for _, e := range list {
			pair, _ := e.([]any)
			if len(pair) < 2 {
				continue
			}
			num, _ := pair[0].(py.Number)
			ev, _ := pair[1].([]any)
			if len(ev) == 0 {
				continue
			}
			name, _ := ev[0].(string)
			var data any
			if len(ev) > 1 {
				data = ev[1]
			}
			n := 0
			fmt.Sscan(string(num), &n)
			if !each(loungeEvent{n, name, data}) {
				return
			}
		}
	}
}

func linesOf(text string) func() (string, bool) {
	ls := py.SplitLines(text)
	i := 0
	return func() (string, bool) {
		if i >= len(ls) {
			return "", false
		}
		i++
		return ls[i-1], true
	}
}

func uuid4() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

// uuid5 is uuid.uuid5(uuid.NAMESPACE_DNS, name).
func uuid5DNS(name string) string {
	ns := []byte{0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1, 0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8}
	h := sha1.Sum(append(ns, name...))
	b := h[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

func formatUUID(b []byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// loungeBind links to a YouTube screen as a remote. Returns the parameters every request
// on the link carries, and the events it opens with.
func loungeBind(screen, capabilities, device string) ([]kv, []loungeEvent, error) {
	text, err := fetchText(lounge+"/pairing/get_lounge_token_batch", []byte(urlencode([]kv{{"screen_ids", screen}})), nil, 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	v, err := py.Load([]byte(text))
	if err != nil {
		return nil, nil, err
	}
	screens, _ := py.AsObject(v).Get("screens").([]any)
	if len(screens) == 0 {
		return nil, nil, keyError{"screens"}
	}
	tok, ok := py.AsObject(screens[0]).Get("loungeToken").(string)
	if !ok {
		return nil, nil, keyError{"loungeToken"}
	}
	if device == "" {
		device = uuid4()
	}
	q := []kv{{"device", "REMOTE_CONTROL"}, {"id", device}, {"name", "lgtv"}, {"app", "youtube-desktop"},
		{"mdx-version", "3"}, {"loungeIdToken", tok}, {"VER", "8"}, {"v", "2"}, {"theme", "cl"},
		{"capabilities", capabilities}, {"ui", ""}, {"TYPE", ""}, {"CVER", "1"}, {"zx", "x"}, {"t", "1"}}
	raw, err := fetchText(lounge+"/bc/bind?"+urlencode(with(q, kv{"RID", "1"})), []byte(urlencode([]kv{{"count", "0"}})), nil, 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	var events []loungeEvent
	ids := map[string]any{}
	loungeEvents(linesOf(raw), func(e loungeEvent) bool {
		events = append(events, e)
		ids[e.name] = e.data
		return true
	})
	sid, ok1 := ids["c"].(string)
	gs, ok2 := ids["S"].(string)
	if !ok1 || !ok2 {
		return nil, nil, keyError{"c"}
	}
	return with(q, kv{"SID", sid}, kv{"gsessionid", gs}), events, nil
}

// loungeSend sends a link's nth command (from 0); aid is the last event received on it.
func loungeSend(q []kv, n, aid int, command string, args []kv) error {
	form := []kv{{"count", "1"}, {"ofs", fmt.Sprint(n)}, {"req0__sc", command}}
	for _, a := range args {
		form = append(form, kv{"req0_" + a.k, a.v})
	}
	_, err := fetchText(lounge+"/bc/bind?"+urlencode(with(q, kv{"RID", fmt.Sprint(n + 2)}, kv{"AID", fmt.Sprint(aid)})),
		[]byte(urlencode(form)), nil, 10*time.Second)
	return err
}

// errLinkGone is a lounge stream that ended at once: the link itself is gone.
var errLinkGone = errors.New("the link is gone")

// streamEvents reads a lounge stream (RID=rpc), each event to each until it says stop;
// a read that times out ends it with timedOut.
func streamEvents(q []kv, aid int, timeout time.Duration, each func(loungeEvent) bool) (timedOut bool, err error) {
	u := lounge + "/bc/bind?" + urlencode(with(q, kv{"RID", "rpc"}, kv{"AID", fmt.Sprint(aid)}, kv{"CI", "0"}, kv{"TYPE", "xmlhttp"}))
	resp, err := openURL(u, nil, nil, timeout)
	if err != nil {
		if ue, ok := err.(urlError); ok && ue.headerTimeout { // Python's TimeoutError: listen again
			return true, nil
		}
		return false, err
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	var readErr error
	loungeEvents(func() (string, bool) {
		line, err := br.ReadString('\n')
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			if line == "" {
				return "", false
			}
		}
		return py.DecodeIgnore([]byte(line)), true
	}, each)
	if readErr != nil && ws.IsTimeout(readErr) {
		return true, nil
	}
	return false, readErr
}

// ---------- playing a video, and seeing that it plays ----------
// Telling the app once isn't enough: just after it starts, or while it asks "who's
// watching?", it queues the video and plays nothing. So say it again until the app itself
// reports this video playing.

// resend is how long a video asked for may take to play before it's asked for again, and
// playWait how long playVideo tries in all (tests shorten them).
var resend, playWait = 10 * time.Second, 90 * time.Second

var playingStates = map[string]bool{"1": true, "1081": true} // playing, or an ad before it

func playVideo(host, vid string, start int, say func(string)) error {
	deadline := time.Now().Add(playWait)
	asked := false
	slow := func() {
		if !asked {
			asked = true
			say("waiting for the TV's YouTube app; if it asks who's watching, pick an account")
		}
	}
	for time.Now().Before(deadline) {
		screen, err := youtubeScreen(host, ytDialWait())
		if err != nil {
			return err
		}
		if done, _ := playOn(screen, vid, start, deadline, slow); done {
			return nil
		}
		time.Sleep(2 * time.Second) // the link ended: link again
	}
	return youtubeError{"the TV's YouTube app didn't start the video; if it asks who's watching, " +
		"pick an account and try again"}
}

func playOn(screen, vid string, start int, deadline time.Time, slow func()) (bool, error) {
	q, events, err := loungeBind(screen, "que,dsdtr,atp", "")
	if err != nil {
		return false, err
	}
	sent, aid := 0, 0
	nowID, nowState := "", ""
	take := func(e loungeEvent) bool { // false (stop) once vid plays
		aid = e.n
		d := py.AsObject(e.data)
		if (e.name == "nowPlaying" || e.name == "onStateChange") && d != nil {
			if e.name == "nowPlaying" || py.Truthy(d.Get("videoId")) {
				nowID = strOr(d, "videoId", "")
			}
			nowState = strOr(d, "state", "")
			if nowID == vid && playingStates[nowState] {
				return false
			}
		}
		return true
	}
	playing := func() bool { return nowID == vid && playingStates[nowState] }
	for _, e := range events {
		if !take(e) {
			break
		}
	}
	tell := func() (time.Time, error) {
		err := loungeSend(q, sent, aid, "setPlaylist", []kv{{"videoId", vid}, {"currentTime", strconv.Itoa(start)},
			{"currentIndex", "0"}, {"videoIds", vid}, {"listId", ""}, {"audioOnly", "false"}})
		sent++
		return time.Now(), err
	}
	told, err := tell()
	if err != nil {
		return false, err
	}
	for time.Now().Before(deadline) {
		if time.Since(told) > resend {
			slow()
			if told, err = tell(); err != nil {
				return false, err
			}
		}
		began := time.Now()
		timedOut, err := streamEvents(q, aid, 3*time.Second, take)
		if playing() {
			return true, nil
		}
		if timedOut {
			continue // nothing new for a moment: see whether to say it again
		}
		if err != nil {
			return false, err
		}
		if time.Since(began) < time.Second {
			return false, nil // the link is gone
		}
	}
	return false, nil
}

// ---------- what the YouTube app is playing ----------

var ytStates = map[string]string{"1": "playing", "2": "paused", "3": "buffering", "1081": "ad"}

// youtubeTitle is a video's title and channel, from YouTube's oEmbed; empty when it won't say.
func youtubeTitle(vid string) (string, string) {
	text, err := fetchText("https://www.youtube.com/oembed?"+urlencode([]kv{{"format", "json"},
		{"url", "https://www.youtube.com/watch?v=" + vid}}), nil, nil, 8*time.Second)
	if err != nil {
		return "", ""
	}
	v, err := py.Load([]byte(text))
	d := py.AsObject(v)
	if err != nil || d == nil {
		return "", ""
	}
	str := func(k string) string {
		if py.Truthy(d.Get(k)) {
			return py.Strip(py.Str(d.Get(k)))
		}
		return ""
	}
	return str("title"), str("author_name")
}

// youtubeLink is a standing link to the TV's YouTube app that only watches and seeks. It
// claims no capabilities: a remote that handles autoplay would take it over from the TV.
type youtubeLink struct {
	host    string
	onEvent func(l *youtubeLink, name string, data any)
	device  string
	mu      sync.Mutex  // for q, aid and sent; send holds it through a POST of up to 10 s
	gone    atomic.Bool // without mu, so stop never waits for a send (Python sets link.gone)
	q       []kv        // the link's request parameters, while there is one
	aid     int         // the last event received
	sent    int         // commands sent on this link
}

func newYoutubeLink(host string, onEvent func(*youtubeLink, string, any)) *youtubeLink {
	hostname, _ := os.Hostname()
	// One id per machine, so linking again replaces the last link instead of adding a remote
	return &youtubeLink{host: host, onEvent: onEvent, device: uuid5DNS(hostname + ".lgtv")}
}

func (l *youtubeLink) isGone() bool { return l.gone.Load() }

func (l *youtubeLink) stop() { l.gone.Store(true) }

func (l *youtubeLink) run() {
	wait := 5 * time.Second
	for !l.isGone() {
		began := time.Now()
		l.follow()
		l.mu.Lock()
		l.q = nil
		l.mu.Unlock()
		// Each new link shows a notice on the TV, so one that keeps failing is retried
		// ever less often
		if time.Since(began) > time.Minute {
			wait = 5 * time.Second
		}
		time.Sleep(wait)
		wait = min(wait*2, 300*time.Second)
	}
}

func (l *youtubeLink) follow() {
	st, screen, err := dialYoutube(l.host)
	if err != nil || st != "running" || screen == "" {
		return
	}
	q, events, err := loungeBind(screen, "", l.device)
	if err != nil {
		return
	}
	l.mu.Lock()
	l.q, l.sent = q, 0
	l.mu.Unlock()
	take := func(e loungeEvent) bool {
		l.mu.Lock()
		l.aid = e.n
		l.mu.Unlock()
		if !l.isGone() {
			l.onEvent(l, e.name, e.data)
		}
		return true
	}
	for _, e := range events {
		take(e)
	}
	for !l.isGone() {
		began := time.Now()
		l.mu.Lock()
		aid := l.aid
		l.mu.Unlock()
		timedOut, err := streamEvents(q, aid, 120*time.Second, take)
		if timedOut {
			continue // nothing for two minutes (a paused video): listen again
		}
		if err != nil {
			return
		}
		// YouTube ends a stream every so often; one that ends at once means the link is gone
		if time.Since(began) < 2*time.Second {
			return
		}
	}
}

// send sends the app a command; false if there's no link or YouTube refused it.
func (l *youtubeLink) send(command string, args []kv) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.q == nil {
		return false
	}
	if err := loungeSend(l.q, l.sent, l.aid, command, args); err != nil {
		return false
	}
	l.sent++
	return true
}

// ---------- lgtv youtube, ytsearch ----------

// The rules for a pasted YouTube link are tvcommon's (YT_KEY, YT_ID_RE, YT_LINK_RE); the
// test in tests/test_links.py runs this copy and the others on the same links.
// The key is matched in any case, as the host is; the id keeps its case.
const ytKey = `(?:[?&][vV]=|[yY][oO][uU][tT][uU]\.[bB][eE]/|/[sS][hH][oO][rR][tT][sS]/|/[eE][mM][bB][eE][dD]/|/[lL][iI][vV][eE]/)`

var ytIDRe = regexp.MustCompile(ytKey + `([A-Za-z0-9_-]{11})`)
var ytBare = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
var ytCutRe = regexp.MustCompile(ytKey + `([A-Za-z0-9_-]+)`)

// youtubeVideoID is tvcommon.youtube_video_id: the video id in a link, or "".
func youtubeVideoID(s string) string {
	for _, m := range ytIDRe.FindAllStringSubmatchIndex(s, -1) {
		id := s[m[2]:m[3]]
		if m[3] < len(s) && isIDByte(s[m[3]]) { // longer than an id: not one (RE2 has no lookahead)
			continue
		}
		if id != "videoseries" { // /embed/videoseries?list=... is a playlist
			return id
		}
	}
	return ""
}

func isIDByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// parseYoutubeID is tvcommon.parse_youtube_id. The link isn't echoed: it may carry a token.
func parseYoutubeID(s string) (string, error) {
	if id := youtubeVideoID(s); id != "" {
		return id, nil
	}
	if ytBare.MatchString(s) {
		return s, nil
	}
	return "", errors.New(youtubeNoVideo(s))
}

var ytLinkRe = regexp.MustCompile(`(?i)^\s*https?://([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)(:[0-9]+)?([/?#]|\s*$)`)
var ytListRe = regexp.MustCompile(`[?&]list=`)
var ytChannelRe = regexp.MustCompile(`(?i)youtube\.com/(@|channel/|c/|user/)`)

var ytNoVideo = map[string]string{
	"playlist": "that YouTube link is a playlist with no video picked: open a video in it and copy that link",
	"channel":  "that YouTube link is a channel, not a video: open one of its videos and copy that link",
	"cut":      "that YouTube link's video id is cut short or garbled: copy the whole link again",
	"page":     "that YouTube link isn't a video: open the video and copy its link",
	"other":    "can't find a YouTube video id in the link",
}

// youtubeNoVideoReason is tvcommon.youtube_no_video_reason.
func youtubeNoVideoReason(s string) string {
	switch {
	case !ytLinkRe.MatchString(s):
		return "other"
	case ytListRe.MatchString(s):
		return "playlist"
	case ytChannelRe.MatchString(s):
		return "channel"
	}
	for _, m := range ytCutRe.FindAllStringSubmatch(s, -1) {
		if m[1] != "videoseries" { // a video link whose id is cut short or garbled
			return "cut"
		}
	}
	return "page"
}

// youtubeNoVideo is tvcommon.youtube_no_video: why a link gives no video, never quoting it.
func youtubeNoVideo(s string) string { return ytNoVideo[youtubeNoVideoReason(s)] }

var ytStartRe = regexp.MustCompile(`^(?:([0-9]+)h)?(?:([0-9]+)m)?(?:([0-9]+)s?)?$`)

// youtubeStart is tvcommon.youtube_start: where a link says to start, in seconds, or 0.
func youtubeStart(s string) int {
	s = strings.TrimSpace(s)
	if !ytLinkRe.MatchString(s) {
		return 0
	}
	u, err := url.Parse(s)
	if err != nil {
		return 0
	}
	q := u.Query()
	t := q.Get("t")
	if t == "" {
		t = q.Get("start")
	}
	t = strings.ToLower(strings.TrimSpace(t))
	m := ytStartRe.FindStringSubmatch(t)
	if t == "" || m == nil {
		return 0
	}
	// Past a day it's garbled (and a number that big could overflow): from the start
	total := 0
	for i, unit := range []int{3600, 60, 1} {
		if m[i+1] == "" {
			continue
		}
		v, err := strconv.Atoi(m[i+1])
		if err != nil || v > ytStartMax {
			return 0
		}
		total += v * unit
	}
	if total > ytStartMax {
		return 0
	}
	return total
}

const ytStartMax = 24 * 3600 // tvcommon.YT_START_MAX

// ---------- beam youtube: a video on the TV ----------

// PlayYouTube plays a YouTube video (a link, or its id) in the TV's YouTube app, as a
// phone's cast button does: DIAL starts the app and names its screen, and YouTube's
// lounge tells it what to play. A TV that's off is woken first. What was on screen is
// noted for beam close before the wait, so a caller that gives up on it can't lose it.
func (d *Driver) PlayYouTube(ctx context.Context, link string, say func(string)) error {
	vid, err := parseYoutubeID(link)
	if err != nil {
		return err
	}
	host, err := d.conf.findHost()
	if err != nil {
		return err
	}
	on, before := youtubeTVOn(d.conf, host)
	if !on {
		if err := wakeForYoutube(d.conf, host, say); err != nil {
			return err
		}
		before = ""
	}
	noteLaunch(d.conf, youtubeApp, before)
	return playVideo(host, vid, youtubeStart(link), say)
}

// ytDialWait is youtubeScreen's wait: LGTV_YT_DIAL seconds (the tests shorten it), else dialWait.
func ytDialWait() time.Duration {
	if f, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("LGTV_YT_DIAL")), 64); err == nil && f > 0 && f < 1e6 {
		return time.Duration(f * float64(time.Second))
	}
	return dialWait
}

// What youtubeTVOn asks the TV, and how often it asks DIAL again when the TV won't say
// its power state (tests change them).
var (
	dialRetries   = 2
	dialRetryWait = time.Second
	knockSSAP     = func(host string) bool { return discover.Knock(host, "3001", 700*time.Millisecond) }
	peekPower     = func(c tvConf, host string) (power, app string) { return peekTV(c, host, 3*time.Second, true) }
	peekApp       = func(c tvConf, host string) string { return peekForeground(c, host, 3*time.Second) }
)

// youtubeTVOn is whether the TV is on, for beam youtube (one that isn't is woken), and the
// app on screen. DIAL answering says it's on. When only SSAP answers, it may be a DIAL that
// stumbled on a TV that's on (#148), or a TV that's off with Quick Start+, which still
// answers SSAP (and may not DIAL): its power state says which. When it won't say, DIAL is
// asked again a couple of times first, and a TV whose DIAL still doesn't answer is woken.
func youtubeTVOn(c tvConf, host string) (bool, string) {
	if _, _, err := dialYoutube(host); err == nil {
		return true, peekApp(c, host)
	}
	if !knockSSAP(host) {
		return false, ""
	}
	power, app := peekPower(c, host)
	switch power {
	case "Active", "Screen Off":
		return true, app
	case "": // it won't say (no key used lately: DIAL needs none): ask DIAL again before waking
		for i := 0; i < dialRetries; i++ {
			time.Sleep(dialRetryWait)
			if _, _, err := dialYoutube(host); err == nil {
				return true, app
			}
		}
	}
	return false, ""
}

// wakeWait is how long a TV that's woken has to answer.
const wakeWait = 60 * time.Second

var errNoAnswerOff = errors.New("the TV doesn't answer; is it on?")
var errDidntWake = errors.New("the TV didn't turn on; is Turn on via Wi-Fi on in its settings " +
	"(General > Devices > TV Management)?")

const wakingUp = "the TV is off: turning it on"

// wakeForYoutube wakes a TV that doesn't answer and waits until its YouTube app can be asked.
func wakeForYoutube(c tvConf, host string, say func(string)) error {
	if c.mac == "" {
		return errNoAnswerOff
	}
	say(wakingUp)
	if err := sendWOL(c.mac, host); err != nil {
		return err
	}
	deadline := time.Now().Add(wakeWait)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		if _, _, err := dialYoutube(host); err == nil {
			return nil
		}
		if err := sendWOL(c.mac, host); err != nil {
			return err
		}
	}
	return errDidntWake
}

// keyFresh: the quiet lookup only runs with a key the TV took recently (each successful
// registration rewrites the key file), as webOS has no registration that can't prompt.
const keyFresh = 7 * 24 * time.Hour

func keyRecentlyTaken(c tvConf) bool {
	keyfile, err := c.keyFile()
	if err != nil {
		return false
	}
	st, err := os.Stat(keyfile)
	return err == nil && time.Since(st.ModTime()) < keyFresh
}

// peekForeground is the app on screen, asked quietly: "" when the TV isn't paired (or its
// key hasn't been used lately) or doesn't answer within wait.
func peekForeground(c tvConf, host string, wait time.Duration) string {
	_, app := peekTV(c, host, wait, false)
	return app
}

// peekTV is the TV's power state (with power) and the app on screen, asked quietly as
// peekForeground does: "" for each it doesn't say. A power state it said before the wait
// ran out is kept, as the Python lgtv did.
func peekTV(c tvConf, host string, wait time.Duration, power bool) (string, string) {
	if !keyRecentlyTaken(c) {
		return "", ""
	}
	return peekOn(&TV{conf: c, host: host, port: "3001", say: io.Discard}, wait, power)
}

func peekOn(tv *TV, wait time.Duration, power bool) (string, string) {
	type answer struct{ power, app string }
	result := make(chan answer, 1)
	var mu sync.Mutex
	saidPower := ""
	deadline := time.Now().Add(wait)
	// The goroutine owns the connection, and closes it itself: when it's done, or at its
	// next step after the deadline (Python's asyncio.timeout cancels the whole of it)
	go func() {
		if err := tv.connect(wait); err != nil {
			result <- answer{}
			return
		}
		// at the deadline the connection goes, wherever this is (register can wait 120 s)
		stop := time.AfterFunc(time.Until(deadline), tv.ws.Abort)
		defer stop.Stop()
		var a answer
		if !time.Now().After(deadline) && tv.register(true) == nil && !time.Now().After(deadline) {
			if power {
				if p, err := tv.call("ssap://com.webos.service.tvpower/power/getPowerState", nil); err == nil && py.Truthy(p.Get("state")) {
					a.power = py.Str(p.Get("state"))
					mu.Lock()
					saidPower = a.power
					mu.Unlock()
				}
			}
			if app, err := foregroundApp(tv); err == nil {
				a.app = app
			}
		}
		result <- a // the answer first, then the goodbye
		tv.ws.SendClose()
		select {
		case <-tv.done:
		case <-time.After(500 * time.Millisecond):
		}
		tv.ws.Abort()
	}()
	select {
	case a := <-result:
		return a.power, a.app
	case <-time.After(time.Until(deadline)):
		mu.Lock()
		defer mu.Unlock()
		return saidPower, ""
	}
}

// ---------- beam youtube search --on-tv: the results on the TV's own screen ----------
// The YouTube app draws its own letter grid, which typing can't reach. Launched with a
// leanback search link as its contentTarget it opens its results page for that search
// instead (seen on a real LG TV: the app already open took it at once). Whether an app
// that's only starting takes it too is untested, so then it's said again once the app is
// up: a relaunch, which it does take. The same search twice is harmless.

const ytSearch = "https://www.youtube.com/tv?launch=search&q="

// How long a launched YouTube app has to come on screen (LGTV_YT_START), and to settle
// before a just-started one follows a link (LGTV_YT_SETTLE), seen loaded by 12 s.
const ytStartWait, ytSettleWait = 20.0, 8.0

// What SearchYouTube ends with: the remotes tell them apart.
const (
	ytShown  = "the results are on the TV: pick one with the arrows"
	ytLeft   = "you left YouTube on the TV, so the search wasn't sent again"
	ytUnsure = "asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it"
)

var errYTNotUp = errors.New("the TV's YouTube app didn't come on screen; once it's up, search again")

// youtubeSearchTarget is the link the YouTube app opens a search's results with.
func youtubeSearchTarget(query string) string {
	return ytSearch + py.QuoteSafe(strings.Join(py.Fields(query), " "), "")
}

// ytSeconds is a wait from the environment (the tests shorten them), else def seconds.
func ytSeconds(name string, def float64) time.Duration {
	secs := def
	if v := os.Getenv(name); v != "" {
		if f, ok := py.ParseFloat(v); ok {
			secs = f
		}
	}
	switch {
	case secs <= 0:
		return 0
	case secs > 1e9:
		return 1e9 * time.Second
	}
	return time.Duration(secs * float64(time.Second))
}

// sleepCtx sleeps for d, or until ctx ends (its error then).
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// AwaitOn wakes a TV that doesn't answer (with the MAC saved for it) and waits until it
// does, for up to a minute: nil at once for a TV that answers.
func (d *Driver) AwaitOn(ctx context.Context, say func(string)) error {
	host, err := d.conf.findHost()
	if err != nil {
		return err
	}
	answers := func() bool { return discover.Knock(host, d.port, 700*time.Millisecond) }
	if answers() {
		return nil
	}
	if d.conf.mac == "" {
		return errNoAnswerOff
	}
	say(wakingUp)
	deadline := time.Now().Add(wakeWait)
	for !answers() {
		if time.Now().After(deadline) {
			return errDidntWake
		}
		if err := sendWOL(d.conf.mac, host); err != nil {
			return err
		}
		if err := sleepCtx(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return nil
}

// SearchYouTube launches the YouTube app with the search's link; once more after it has
// started, if it's still on screen. A TV that won't say what's on screen ("" from
// foregroundOrBlank) gets one launch, and nothing is noted for beam close.
func (s *session) SearchYouTube(ctx context.Context, query string) (string, error) {
	before, err := foregroundOrBlank(s.tv, 2*time.Second)
	if err != nil {
		return "", typed(err)
	}
	if before != "" && before != youtubeApp {
		// It will start (or come back from the background): note what was on, for beam
		// close, before the launch, so a reply that's lost (or not waited for: Ctrl-C) or a
		// slow start still goes back to it. A launch refused leaves it noted, which is
		// harmless: it's still what was on, should YouTube come over it later.
		noteLaunch(s.tv.conf, youtubeApp, before)
	}
	launch := map[string]any{"id": youtubeApp, "params": map[string]any{"contentTarget": youtubeSearchTarget(query)}}
	if _, err := s.call("ssap://system.launcher/launch", launch); err != nil {
		return "", err
	}
	if before == youtubeApp {
		return ytShown, nil
	}
	if before == "" {
		return ytUnsure, nil
	}
	up, answered, err := s.youtubeComesUp(ctx, ytSeconds("LGTV_YT_START", ytStartWait))
	if err != nil {
		return "", err
	}
	if !up && answered {
		return "", errYTNotUp
	}
	if !up {
		return ytUnsure, nil
	}
	if err := sleepCtx(ctx, ytSeconds("LGTV_YT_SETTLE", ytSettleWait)); err != nil {
		return "", err
	}
	now, err := foregroundOrBlank(s.tv, 2*time.Second)
	if err != nil {
		return "", typed(err)
	}
	switch now {
	case youtubeApp: // said again only to YouTube on screen, not over what the viewer opened since
		if _, err := s.call("ssap://system.launcher/launch", launch); err != nil {
			return "", err
		}
		return ytShown, nil
	case "":
		return ytUnsure, nil
	}
	return ytLeft, nil
}

// youtubeComesUp waits for the YouTube app on screen: up once it is; otherwise answered
// says whether the TV said something else was on (not up), or never said (unknown).
func (s *session) youtubeComesUp(ctx context.Context, wait time.Duration) (up, answered bool, err error) {
	deadline := time.Now().Add(wait)
	for {
		app, err := foregroundOrBlank(s.tv, 2*time.Second)
		if err != nil {
			return false, answered, typed(err)
		}
		if app == youtubeApp {
			return true, true, nil
		}
		answered = answered || app != ""
		if !time.Now().Before(deadline) {
			return false, answered, nil
		}
		if err := sleepCtx(ctx, 500*time.Millisecond); err != nil {
			return false, answered, err
		}
	}
}
