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
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
)

// Driving the YouTube app the way a phone's cast button does (ytlounge.py): DIAL (the TV's
// port 36866) starts the app and names its screen, and YouTube's lounge service tells that
// screen what to play.

const (
	dialPort   = 36866
	lounge     = "https://www.youtube.com/api/lounge"
	youtubeApp = "youtube.leanback.v4"
)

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

// pyURLError turns a request's failure into what urllib raises.
func pyURLError(err error) error {
	var he httpStatusError
	if errors.As(err, &he) {
		return he
	}
	if s, ok := py.OSError(err); ok {
		return urlError{reason: s}
	}
	return urlError{reason: err.Error()}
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
		return nil, urlError{reason: err.Error()}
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
		return nil, pyURLError(err)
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
		if s, ok := py.OSError(err); ok {
			return "", errors.New(s)
		}
		return "", err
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

// dialYoutube is the YouTube app's DIAL state ("running", "stopped", ...) and its lounge
// screen id.
func dialYoutube(host string) (state, screen string, err error) {
	xml, err := fetchText(fmt.Sprintf("http://%s/apps/YouTube", net.JoinHostPort(host, fmt.Sprint(dialPort))), nil, ytOrigin, 5*time.Second)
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

// youtubeScreen starts the YouTube app if needed and returns its lounge screen id.
func youtubeScreen(host string) (string, error) {
	st, screen, err := dialYoutube(host)
	if err == nil && st != "running" {
		_, err = fetchText(fmt.Sprintf("http://%s/apps/YouTube", net.JoinHostPort(host, fmt.Sprint(dialPort))), []byte{}, ytOrigin, 5*time.Second)
		for i := 0; err == nil && i < 30; i++ {
			time.Sleep(time.Second)
			st, screen, err = dialYoutube(host)
			if err == nil && st == "running" && screen != "" {
				break
			}
		}
		if err == nil {
			time.Sleep(5 * time.Second) // let the app reach YouTube before it's told what to play
		}
	}
	if err != nil {
		return "", youtubeError{fmt.Sprintf("can't reach the TV's YouTube app over DIAL (%v); is the TV on?", err)}
	}
	if screen == "" {
		return "", youtubeError{"the TV's YouTube app didn't give a screen id"}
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

const resend = 10 * time.Second

var playingStates = map[string]bool{"1": true, "1081": true} // playing, or an ad before it

func playVideo(host, vid string, start int, say func(string)) error {
	deadline := time.Now().Add(90 * time.Second)
	asked := false
	slow := func() {
		if !asked {
			asked = true
			say("waiting for the TV's YouTube app; if it asks who's watching, pick an account")
		}
	}
	for time.Now().Before(deadline) {
		screen, err := youtubeScreen(host)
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

func cmdYoutube(args []string) {
	link := valueArg(args, "usage: lgtv youtube <url|id> | --stdin", false)
	vid, err := parseYoutubeID(link)
	if err != nil {
		die(err.Error())
	}
	host := tvHost()
	before := ""
	if _, _, err := dialYoutube(host); err != nil {
		wakeForYoutube(host)
	} else { // it's on: note what's on screen, for lgtv close youtube
		before = peekForeground(host, 3*time.Second)
	}
	// The app is open now: noted before the wait, so a caller that gives up on it can't lose it
	noteLaunch(loadConf(), youtubeApp, before)
	if err := playVideo(host, vid, youtubeStart(link), func(msg string) { fmt.Println(msg) }); err != nil {
		die(err.Error())
	}
}

// wakeForYoutube wakes a TV that doesn't answer and waits until its YouTube app can be asked.
func wakeForYoutube(host string) {
	mac := loadConf().mac
	if mac == "" {
		die("the TV doesn't answer; is it on?")
	}
	fmt.Println("the TV is off: turning it on")
	sendWOL(mac, host)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		if _, _, err := dialYoutube(host); err == nil {
			return
		}
		sendWOL(mac, host)
	}
	die("the TV didn't turn on; is Turn on via Wi-Fi on in its settings " +
		"(General > Devices > TV Management)?")
}

// keyFresh: the quiet lookup only runs with a key the TV took recently (each successful
// registration rewrites the key file), as webOS has no registration that can't prompt.
const keyFresh = 7 * 24 * time.Hour

func keyRecentlyTaken() bool {
	keyfile, err := loadConf().keyFile()
	if err != nil {
		die(err.Error())
	}
	st, err := os.Stat(keyfile)
	return err == nil && time.Since(st.ModTime()) < keyFresh
}

// peekForeground is the app on screen, asked quietly: "" when the TV isn't paired (or its
// key hasn't been used lately) or doesn't answer within wait.
func peekForeground(host string, wait time.Duration) string {
	if !keyRecentlyTaken() {
		return ""
	}
	tv := newTV(host, false)
	result := make(chan string, 1)
	deadline := time.Now().Add(wait)
	// The goroutine owns the connection, and closes it itself: when it's done, or at its
	// next step after the deadline (Python's asyncio.timeout cancels the whole of it)
	go func() {
		if err := tv.connect(wait); err != nil {
			result <- ""
			return
		}
		// at the deadline the connection goes, wherever this is (register can wait 120 s)
		stop := time.AfterFunc(time.Until(deadline), tv.ws.Abort)
		defer stop.Stop()
		fg := ""
		if !time.Now().After(deadline) && tv.register(true) == nil && !time.Now().After(deadline) {
			if app, err := foregroundApp(tv); err == nil {
				fg = app
			}
		}
		result <- fg // the answer first, then the goodbye
		tv.ws.SendClose()
		select {
		case <-tv.done:
		case <-time.After(500 * time.Millisecond):
		}
		tv.ws.Abort()
	}()
	select {
	case fg := <-result:
		return fg
	case <-time.After(time.Until(deadline)):
		return ""
	}
}

var searchLinkRe = regexp.MustCompile(`(?i)^https?://\S+$`) // tvcommon.LINK_RE, whole

// linkRe is a web address in yt-dlp's errors, which may quote the link it was given.
var linkRe = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)

func cmdYtsearch(args []string) {
	query := valueArg(args, "usage: lgtv ytsearch <query> | --stdin", true)
	if err := printYoutubeSearch(query, 15); err != nil {
		die(err.Error())
	}
}

// printYoutubeSearch searches YouTube with yt-dlp: one JSON line per video. The search
// goes to yt-dlp on stdin as a quoted word of an options file, never on its command line.
func printYoutubeSearch(query string, n int) error {
	query = strings.Join(py.Fields(query), " ")
	if searchLinkRe.MatchString(query) {
		// yt-dlp would search for the words of the link and find junk
		return errors.New("that's a link, not a search: play it with beam tv youtube (a YouTube " +
			"video) or beam cast (any other link)")
	}
	path, err := exec.LookPath("yt-dlp")
	if err != nil {
		return errors.New("YouTube search needs yt-dlp")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--flat-playlist", "-J", "--no-warnings", "--config-locations", "-")
	cmd.Args[0] = "yt-dlp"
	cmd.Stdin = strings.NewReader(py.ShellQuote(fmt.Sprintf("ytsearch%d:%s", n, query)) + "\n")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return fmt.Errorf("Command '%s' timed out after 60 seconds", "yt-dlp")
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return errors.New("YouTube search needs yt-dlp")
	}
	if err != nil {
		lines := py.SplitLines(py.Strip(py.DecodeIgnore([]byte(stderr.String()))))
		why := "yt-dlp failed"
		if len(lines) > 0 {
			why = lines[len(lines)-1]
		}
		return errors.New(searchError(why, query))
	}
	v, err := py.Load([]byte(stdout.String()))
	if err != nil {
		return fmt.Errorf("yt-dlp's answer isn't JSON: %v", err)
	}
	entries, _ := py.AsObject(v).Get("entries").([]any)
	var out strings.Builder
	for _, e := range entries {
		d := py.AsObject(e)
		if d == nil || !py.Truthy(d.Get("id")) {
			continue
		}
		orEmpty := func(k string) any {
			if py.Truthy(d.Get(k)) {
				return d.Get(k)
			}
			return ""
		}
		row := py.NewObject().Set("id", d.Get("id")).Set("title", orEmpty("title")).Set("channel", orEmpty("channel")).
			Set("duration", d.Get("duration")).Set("live", d.Get("live_status") == "is_live").Set("views", d.Get("view_count"))
		out.WriteString(py.Dumps(row, false) + "\n")
	}
	fmt.Print(out.String())
	return nil
}

// searchMark stands in for the search while links are rewritten: a word, so a link it stands
// in stays one (a search of "https" makes the scheme the mark: still a link). Any copy of it
// already in the text goes first.
const searchMark = "beamsearchmark0"

var searchMarkRe = regexp.MustCompile("(?i)" + searchMark)

// searchError is yt-dlp's error, to show, with the search and the links in it gone
// (tvcommon.search_error). The search first (one with a link in it no longer matches once the
// link is rewritten), as a mark with no space, so a link with the search in it
// (?search_query=cats&sp=...) is still rewritten whole.
func searchError(text, query string) string {
	marked := nameNoSearchAs(searchMarkRe.ReplaceAllLiteralString(text, ""), query, searchMark)
	return strings.ReplaceAll(linkRe.ReplaceAllLiteralString(marked, "the link"), searchMark, "the search")
}

// nameNoSearch is yt-dlp's error, to show, with every form of the search in it, as given (its
// words with any spacing, any case) or URL-encoded, written "the search" (tvcommon.name_no_search).
func nameNoSearch(text, query string) string {
	return nameNoSearchAs(text, query, "the search")
}

// searchEncodings is the search as a link would carry it: a space as + or %20, and / as %2F
// or kept (tvcommon.search_encodings).
func searchEncodings(q string) []string {
	plus := url.QueryEscape(q)
	forms := []string{plus, strings.ReplaceAll(plus, "+", "%20")}
	for _, f := range forms[:2] {
		forms = append(forms, strings.ReplaceAll(f, "%2F", "/"))
	}
	return forms
}

// spaceRe is Python's \s between the words: any space, NBSP and the like too
const spaceRe = `[\s\p{Z}\x{85}]+`

// nameNoSearchAs writes every form of the search as name, as a whole word (not next to a
// letter or digit), so a search of one letter doesn't take it out of every word.
func nameNoSearchAs(text, query, name string) string {
	words := strings.Fields(query)
	if len(words) == 0 {
		return text
	}
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	q := strings.Join(strings.Fields(query), " ")
	forms := []string{strings.Join(words, spaceRe)}
	for _, f := range searchEncodings(q) {
		if f != q {
			forms = append(forms, regexp.QuoteMeta(f))
		}
	}
	// Go's regexp has no lookaround: each form is tried in turn, as Python's alternation does,
	// where the byte before isn't a letter or digit, and kept where the byte after isn't either
	res := make([]*regexp.Regexp, len(forms))
	for i, f := range forms {
		res[i] = regexp.MustCompile("(?i)^(?:" + f + ")")
	}
	var out strings.Builder
	last := 0
	for i := 0; i < len(text); {
		end := -1
		if i == 0 || !isAlnum(text[i-1]) {
			for _, re := range res {
				if m := re.FindStringIndex(text[i:]); m != nil && (i+m[1] == len(text) || !isAlnum(text[i+m[1]])) {
					end = i + m[1]
					break
				}
			}
		}
		if end <= i {
			i++
			continue
		}
		out.WriteString(text[last:i])
		out.WriteString(name)
		last, i = end, end
	}
	out.WriteString(text[last:])
	return out.String()
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
