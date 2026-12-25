package lg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// Driving the YouTube app the way a phone's cast button does (ytlounge.py): DIAL (the TV's
// port 36866) starts the app and names its screen, and YouTube's lounge service tells that
// screen what to play.

// youtubeApp is webOS's YouTube app.
const youtubeApp = "youtube.leanback.v4"

// dialPort is the TV's DIAL port (tests change it).
var dialPort = 36866

var ytOrigin = map[string]string{"Origin": "https://www.youtube.com"}

// youtubeError is the TV's YouTube app that can't be reached or started.
type youtubeError struct{ msg string }

func (e youtubeError) Error() string { return e.msg }

var (
	screenIDRe = regexp.MustCompile(`<screenId>([^<]+)</screenId>`)
	dialState  = regexp.MustCompile(`<state>([^<]*)</state>`)
)

// dialApps are the webOS apps DIAL knows, by their DIAL name: what it launched, SSAP
// can't close (#147).
var dialApps = map[string]string{youtubeApp: "YouTube"}

// dialWait is how long youtubeScreen takes at most; reattach how many polls a running
// app launched over DIAL again has to name its screen; ytSettle how long a just-started one
// gets to reach YouTube before it's told what to play (tests shorten them).
var (
	dialWait = 45 * time.Second
	reattach = 10
	dialTick = time.Second // one poll per second, faster in tests
	ytSettle = 5 * time.Second
)

func dialURL(host, name string) string {
	if demo := demomode.Active(); demo != nil {
		endpoint := demo.Endpoints().LGDIAL
		if host != endpoint.Addr().String() {
			return ""
		}
		return fmt.Sprintf("http://%s/apps/%s", endpoint, name)
	}
	return fmt.Sprintf("http://%s/apps/%s", net.JoinHostPort(host, fmt.Sprint(dialPort)), name)
}

// dialYoutube is the YouTube app's DIAL state ("running", "stopped", ...) and its lounge
// screen id.
func dialYoutube(host string) (state, screen string, err error) {
	return dialYoutubeIn(host, 5*time.Second)
}

func dialYoutubeIn(host string, timeout time.Duration) (state, screen string, err error) {
	return dialYoutubeContext(context.Background(), host, timeout)
}

func dialYoutubeContext(ctx context.Context, host string, timeout time.Duration) (state, screen string, err error) {
	xml, err := urlopen.TextContext(ctx, dialURL(host, "YouTube"), nil, ytOrigin, timeout)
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
	resp, err := urlopen.Client(timeout).Do(req)
	if err != nil {
		return urlopen.Error(err, link)
	}
	defer resp.Body.Close()
	if err := urlopen.StatusError(resp); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return urlopen.Error(err, link)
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
func youtubeScreen(host string, wait time.Duration) (string, error) {
	s := &youtubeStart{host: host, deadline: time.Now().Add(wait)}
	screen, err := s.screen()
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
	if s.launched {
		time.Sleep(ytSettle) // let the app reach YouTube before it's told what to play
	}
	return screen, nil
}

// youtubeStart is one go at having the YouTube app on host name its screen, by deadline.
type youtubeStart struct {
	host     string
	deadline time.Time
	launched bool // it launched the app, or tried to
}

func (s *youtubeStart) left() time.Duration { return time.Until(s.deadline) }

// timeout is how long one request may take.
func (s *youtubeStart) timeout() time.Duration {
	return max(500*time.Millisecond, min(5*time.Second, s.left()))
}

// screen is the app's screen id, "" when it named none in time.
//
// A YouTube started on the TV (its launcher, lgtv app) and then left in the background
// says "running" over DIAL without a screen id. Launched over DIAL again it re-attaches
// and names one; if it still doesn't within the reattach window, it's stopped over DIAL and
// started afresh (#148). Only one that was running before: never one this process
// launched over DIAL moments ago, which may only be starting.
func (s *youtubeStart) screen() (string, error) {
	st, screen, err := dialYoutubeIn(s.host, s.timeout())
	if err != nil || st == "running" && screen != "" {
		return screen, err
	}
	launchedMu.Lock()
	last, ok := launched[s.host]
	launchedMu.Unlock()
	stoppable := st == "running" && (!ok || time.Since(last) > dialWait)
	if err := s.launch(); err != nil {
		return "", err
	}
	until := s.deadline
	if stoppable {
		until = time.Now().Add(time.Duration(reattach) * dialTick)
		if until.After(s.deadline) {
			until = s.deadline
		}
	}
	if screen, err = s.poll(until); err != nil || screen != "" || !stoppable || s.left() <= 0 {
		return screen, err
	}
	if err := s.stop(); err != nil {
		return "", err
	}
	if s.left() <= 0 {
		return "", nil
	}
	if err := s.launch(); err != nil {
		return "", err
	}
	return s.poll(s.deadline)
}

// launch starts the app over DIAL, or has one that runs re-attach.
func (s *youtubeStart) launch() error {
	s.launched = true
	if _, err := urlopen.Text(dialURL(s.host, "YouTube"), []byte{}, ytOrigin, s.timeout()); err != nil {
		return err
	}
	launchedMu.Lock()
	launched[s.host] = time.Now()
	launchedMu.Unlock()
	return nil
}

// poll is the screen id once the app runs with one; "" at until.
func (s *youtubeStart) poll(until time.Time) (string, error) {
	for time.Now().Before(until) {
		time.Sleep(max(0, min(dialTick, time.Until(until))))
		st, screen, err := dialYoutubeIn(s.host, s.timeout())
		if err != nil {
			return "", err
		}
		if st == "running" && screen != "" {
			return screen, nil
		}
	}
	return "", nil
}

// stop stops the app over DIAL, and waits until it no longer runs, or the deadline.
func (s *youtubeStart) stop() error {
	if err := dialStop(s.host, "YouTube", s.timeout()); err != nil {
		// The app may have exited since the last poll. Only a missing
		// run on DELETE means it has already stopped.
		var response urlopen.HTTPError
		if errors.As(err, &response) && response.Code == http.StatusNotFound {
			return nil
		}
		return youtubeError{fmt.Sprintf("couldn't stop the TV's YouTube app over DIAL to start it again (%v)", err)}
	}
	for s.left() > 0 {
		now, _, err := dialYoutubeIn(s.host, s.timeout())
		if err != nil {
			return err
		}
		if now != "running" {
			break
		}
		time.Sleep(max(0, min(dialTick, s.left())))
	}
	return nil
}

// ---------- playing a video, and seeing that it plays ----------

// playWait is how long playVideo tries in all (tests shorten it).
var playWait = 90 * time.Second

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
		if done, _ := youtube.PlayOn(screen, "lgtv", vid, start, deadline, slow); done {
			return nil
		}
		time.Sleep(2 * time.Second) // the link ended: link again
	}
	return youtubeError{"the TV's YouTube app didn't start the video; if it asks who's watching, " +
		"pick an account and try again"}
}

// ---------- what the YouTube app is playing ----------

var ytStates = map[string]string{"1": "playing", "2": "paused", "3": "buffering", "1081": "ad"}

// youtubeTitle is a video's title and channel, from YouTube's oEmbed; empty when it won't say.
func youtubeTitle(vid string) (string, string) {
	text, err := urlopen.Text("https://www.youtube.com/oembed?"+urlopen.Form{"format", "json",
		"url", "https://www.youtube.com/watch?v=" + vid}.Encode(), nil, nil, 8*time.Second)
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
	ctx     context.Context // its end ends a listen that's going on
	host    string
	onEvent func(l *youtubeLink, name string, data any)
	device  string
	mu      sync.Mutex   // for q, aid and sent; send holds it through a POST of up to 10 s
	gone    atomic.Bool  // without mu, so stop never waits for a send (Python sets link.gone)
	q       urlopen.Form // the link's request parameters, while there is one
	aid     int          // the last event received
	sent    int          // commands sent on this link
}

func newYoutubeLink(host string, onEvent func(*youtubeLink, string, any)) *youtubeLink {
	hostname, _ := os.Hostname()
	// One id per machine, so linking again replaces the last link instead of adding a remote
	return &youtubeLink{ctx: context.Background(), host: host, onEvent: onEvent, device: youtube.UUID5DNS(hostname + ".lgtv")}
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
	q, events, err := youtube.Bind(screen, "lgtv", "", l.device)
	if err != nil {
		return
	}
	l.mu.Lock()
	l.q, l.sent = q, 0
	l.mu.Unlock()
	take := func(e youtube.Event) bool {
		l.mu.Lock()
		l.aid = e.N
		l.mu.Unlock()
		if !l.isGone() {
			l.onEvent(l, e.Name, e.Data)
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
		timedOut, err := youtube.Stream(l.ctx, q, aid, 120*time.Second, take)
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
func (l *youtubeLink) send(command string, args urlopen.Form) bool {
	return l.sendIf(command, args, nil)
}

// sendIf checks an optional command guard under the Lounge lock, immediately
// before the request starts. The guard may briefly lock its owner's state;
// callers must not hold that state lock across sendIf.
func (l *youtubeLink) sendIf(command string, args urlopen.Form, guard func() bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.q == nil || l.isGone() || guard != nil && !guard() {
		return false
	}
	if err := youtube.Send(l.q, l.sent, l.aid, command, args); err != nil {
		return false
	}
	l.sent++
	return true
}

// ---------- lgtv youtube, ytsearch ----------

// ---------- beam youtube: a video on the TV ----------

// PlayYouTube plays a YouTube video (a link, or its id) in the TV's YouTube app, as a
// phone's cast button does: DIAL starts the app and names its screen, and YouTube's
// lounge tells it what to play. A TV that's off is woken first. What was on screen is
// noted for beam close before the wait, so a caller that gives up on it can't lose it.
func (d *Driver) PlayYouTube(ctx context.Context, link string, say func(string)) error {
	vid, err := youtube.ParseID(link)
	if err != nil {
		return err
	}
	host, err := d.conf.findHost()
	if err != nil {
		return err
	}
	before, err := d.awaitYoutubeTV(ctx, host, true, say)
	if err != nil {
		return err
	}
	noteLaunch(d.conf, youtubeApp, before)
	return playVideo(host, vid, youtube.Start(link), say)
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
	peekPower     = func(ctx context.Context, c tvConf, host, port string, app bool) (string, string) {
		return peekTV(ctx, c, host, port, 3*time.Second, true, app)
	}
	peekApp = func(ctx context.Context, c tvConf, host string) string {
		return peekForeground(ctx, c, host, 3*time.Second)
	}
)

// youtubeTVOn is whether the TV is on, for beam youtube (one that isn't is woken), and the
// app on screen. DIAL answering says it's on. When only SSAP answers, it may be a DIAL that
// stumbled on a TV that's on (#148), or a TV that's off with Quick Start+, which still
// answers SSAP (and may not DIAL): its power state says which. When it won't say, DIAL is
// asked again a couple of times first, and a TV whose DIAL still doesn't answer is woken.
func (d *Driver) youtubeTVOn(ctx context.Context, host string, foreground bool) (bool, string) {
	if _, _, err := dialYoutubeContext(ctx, host, 5*time.Second); err == nil {
		if foreground {
			return true, peekApp(ctx, d.conf, host)
		}
		return true, ""
	}
	if ctx.Err() != nil || !discover.Knock(host, d.port, 700*time.Millisecond) {
		return false, ""
	}
	power, app := peekPower(ctx, d.conf, host, d.port, foreground)
	switch {
	case powerOn(power):
		return true, app
	case power == "": // it won't say (no key used lately: DIAL needs none): ask DIAL again before waking
		for i := 0; i < dialRetries; i++ {
			if sleepCtx(ctx, dialRetryWait) != nil {
				break
			}
			if _, _, err := dialYoutubeContext(ctx, host, 5*time.Second); err == nil {
				return true, app
			}
		}
	}
	return false, ""
}

func (d *Driver) awaitYoutubeTV(ctx context.Context, host string, foreground bool, say func(string)) (string, error) {
	on, app := d.youtubeTVOn(ctx, host, foreground)
	if ctx.Err() != nil || on {
		return app, ctx.Err()
	}
	return "", wakeForYoutube(ctx, d.conf, host, say, func(ctx context.Context) (bool, error) {
		return d.wokenUp(ctx, host, foreground), nil
	})
}

// wokenUp says whether a TV that was woken is on: DIAL answering, which playing a video needs.
// A search (not foreground) needs only SSAP, and a TV that may not DIAL once it's on (the
// Quick Start+ kind youtubeTVOn tells of) is on once its power state says so, Active
// Standby not.
func (d *Driver) wokenUp(ctx context.Context, host string, foreground bool) bool {
	if _, _, err := dialYoutubeContext(ctx, host, 5*time.Second); err == nil {
		return true
	}
	if foreground || ctx.Err() != nil || !discover.Knock(host, d.port, 700*time.Millisecond) {
		return false
	}
	power, _ := peekPower(ctx, d.conf, host, d.port, false)
	return powerOn(power)
}

// powerOn is whether an LG is on in this power state: with its panel dark (#131) or its screen saver up too.
func powerOn(power string) bool {
	return power == "Active" || power == "Screen Off" || power == "Screen Saver"
}

// wakeWait is how long a TV that's woken has to answer, asked wakeEvery (tests change them).
var wakeWait, wakeEvery = 60 * time.Second, 2 * time.Second

var errNoAnswerOff = errors.New("the TV doesn't answer; is it on?")
var errDidntWake = errors.New("the TV didn't turn on; " + wifiHint)

const wifiHint = "is Turn on via Wi-Fi on in its settings (General > Devices > TV Management)?"

const wakingUp = "the TV is off: turning it on"

// wakeForYoutube wakes a TV that is off and waits until up says it is on (an error from up
// ends the wait with it).
func wakeForYoutube(ctx context.Context, c tvConf, host string, say func(string), up func(context.Context) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.elsewhere() {
		return wakeOverrideError(host)
	}
	if c.mac == "" {
		return errNoAnswerOff
	}
	wait, cancel := context.WithTimeout(ctx, wakeWait)
	defer cancel()
	say(wakingUp)
	for wait.Err() == nil {
		if err := sendWOL(c.mac, host); err != nil {
			return err
		}
		if sleepCtx(wait, wakeEvery) != nil {
			break
		}
		on, err := up(wait)
		if err != nil {
			return err
		}
		if on {
			c.noteWake()
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errDidntWake
}

// keyFresh: the quiet lookup only runs with a key the TV took recently (each successful
// registration rewrites the key file), as webOS has no registration that can't prompt.
const keyFresh = 7 * 24 * time.Hour

func keyRecentlyTaken(keyfile, host string) bool {
	st, err := os.Stat(keyfile)
	key, _ := pair.Load(keyfile)
	return err == nil && time.Since(st.ModTime()) < keyFresh && !pair.NotPaired(keyfile, key, host)
}

// peekForeground is the app on screen, asked quietly: "" when the TV isn't paired (or its
// key hasn't been used lately) or doesn't answer within wait.
func peekForeground(ctx context.Context, c tvConf, host string, wait time.Duration) string {
	_, app := peekTV(ctx, c, host, "3001", wait, false, true)
	return app
}

// peekTV is the TV's power state (with power) and the app on screen, asked quietly as
// peekForeground does: "" for each it doesn't say. A power state it said before the wait
// ran out is kept, as the Python lgtv did.
func peekTV(ctx context.Context, c tvConf, host, port string, wait time.Duration, power, app bool) (string, string) {
	if ctx.Err() != nil {
		return "", ""
	}
	keyfile, err := c.keyFile()
	if err != nil || !keyRecentlyTaken(keyfile, host) {
		return "", ""
	}
	return peekOn(ctx, &TV{conf: c, host: host, port: port, say: io.Discard}, wait, power, app)
}

func peekOn(ctx context.Context, tv *TV, wait time.Duration, power, app bool) (string, string) {
	return peekWithRegistration(ctx, tv, wait, power, app, func() error { return tv.register(ctx, true) })
}

func peekWithRegistration(ctx context.Context, tv *TV, wait time.Duration, power, app bool, register func() error) (string, string) {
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
		stopOnCancel := context.AfterFunc(ctx, tv.ws.Abort)
		defer stopOnCancel()
		var a answer
		if ctx.Err() == nil && !time.Now().After(deadline) && register() == nil && !time.Now().After(deadline) {
			if power {
				if p, err := tv.call("ssap://com.webos.service.tvpower/power/getPowerState", nil); err == nil && py.Truthy(p.Get("state")) {
					a.power = py.Str(p.Get("state"))
					mu.Lock()
					saidPower = a.power
					mu.Unlock()
				}
			}
			if app {
				a.app, _ = foregroundApp(tv)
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
	case <-ctx.Done():
		return "", ""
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

// AwaitOn wakes a TV that is off, including Quick Start+ standby, and waits for it to be on.
func (d *Driver) AwaitOn(ctx context.Context, say func(string)) error {
	host, err := d.conf.findHost()
	if err != nil {
		return err
	}
	_, err = d.awaitYoutubeTV(ctx, host, false, say)
	return err
}

// SearchYouTube launches the YouTube app with the search's link; once more after it has
// started, if it's still on screen. A TV that won't say what's on screen ("" from
// foregroundOrBlank) gets one launch, and nothing is noted for beam close.
func (s *session) SearchYouTube(ctx context.Context, query string, say func(string)) (string, error) {
	if err := s.wakeFromStandby(ctx, say); err != nil {
		return "", err
	}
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

// wakeFromStandby wakes a TV in Quick Start+ standby, which answers SSAP while it's off, and
// on many TVs DIAL too, so AwaitOn took it for on: its power state, asked on the search's
// own connection (no second registration), says it's off. A TV that won't say is left as
// it is, as before.
func (s *session) wakeFromStandby(ctx context.Context, say func(string)) error {
	if power, err := s.power(); err != nil || power != activeStandby {
		return nil
	}
	return wakeForYoutube(ctx, s.tv.conf, s.tv.host, say, func(context.Context) (bool, error) {
		power, err := s.power()
		var lost errLost
		if errors.As(err, &lost) { // the search can't go on without its connection
			return false, typed(err)
		}
		return power != "" && power != activeStandby, nil
	})
}

const activeStandby = "Active Standby"

// power is the TV's power state, asked on the session: "" when it doesn't say within 2 s.
func (s *session) power() (string, error) {
	p, err := s.tv.callWait("ssap://com.webos.service.tvpower/power/getPowerState", nil, 2*time.Second)
	if err != nil {
		return "", err
	}
	return py.Str(p.Get("state")), nil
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
