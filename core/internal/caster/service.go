package caster

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/signal"
	goruntime "runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// The background service. It has the TV, and does one thing at a time: what clients ask for on
// its socket, what the player asks of itself (Service.Post), and once a second, when there's
// neither, a look at the TV (player.Poll).
//
// The socket speaks JSON, a line each way, the same as the Python cast's, so that a client and
// a service of either kind understand each other while both are about:
//
//	{"cmd": "hello"}   who it is, and what it's doing ("ok", "script", "build", "pid", "instance", "state", "host", "tv", "via")
//	{"cmd": "status"}  "ok" and "state"
//	{"cmd": "watch"}   the state, then each change of it, until one side hangs up. The service stays while
//	                   somebody watches, but not for one with "opts": {"listens": true} (rimokon mpris)
//	{"cmd": <any other>, "args": [...], "opts": {...}}   "ok" or "error", and "state"
//
// A field either side doesn't know is left alone, and a command it doesn't know is an error.

// player is what plays: the service runs its methods one at a time, all from one goroutine.
type player interface {
	// Do is a client's command. A refusal's text goes to the client and no further; any other
	// error is logged too.
	Do(cmd string, args []any, opts *py.Object) error
	Poll()
	Status() status
	// End is the service's end: it notes where the video is, stops it, and tidies up.
	End()
}

// status is what the service says of the player.
type status struct {
	attempt *attempt // local observation only, never encoded
	handle  string
	State   *py.Object // what clients show, the queue in it, and whether that only waits ("waiting": a jump is refused)
	Host    string     // the TV's address, "" before there is one
	TV      string     // its name
	Via     string     // dlna or chromecast

	// While it plays, its clock seen running: the video was at at, then, of length (0:
	// unknown); for a look that takes the TV seconds to answer. Up to upTo later (0: runOn)
	at, length float64
	runs       time.Time
	upTo       time.Duration
	pace       float64 // seconds of it in one (seekPace)

	// In a broadcast: where its leader is now, and each TV of its group in turn, as clients are shown
	places func() (leader int, tvs []int)

	waits bool // paused, but no TV has anything of it: the queue only waits to go on, and its file has all of it
}

// runOn is the furthest a status goes on from where the TV was last seen, while the next look
// waits for the TV: as long as two slow replies, and the second between looks.
const runOn = 5 * time.Second

// as is State as of now: while it plays, where it is since the TV last said (#629). A broadcast's TVs
// are looked at each by itself, between the service's own looks, so where they are is asked (#753).
func (s *status) as(now time.Time) *py.Object {
	if s.places != nil {
		at, tvs := s.places()
		group := slices.Clone(listed(s.State.Get("group")))
		for i, at := range tvs {
			group[i] = copied(py.AsObject(group[i])).Set("position", at)
		}
		return copied(s.State).Set("position", at).Set("group", group)
	}
	if s.runs.IsZero() {
		return s.State
	}
	return copied(s.State).Set("position", int(runsOn(s.at, s.runs, s.length, now, s.upTo, s.pace)))
}

func copied(o *py.Object) *py.Object {
	return &py.Object{Keys: slices.Clone(o.Keys), Vals: maps.Clone(o.Vals)}
}

// runsOn is where a video is at now that was at at when runs, its clock running on: up to upTo
// later (0: runOn), at pace, and no further than length (0: not known).
func runsOn(at float64, runs time.Time, length float64, now time.Time, upTo time.Duration, pace float64) float64 {
	if upTo <= 0 {
		upTo = runOn
	}
	at += min(max(0, now.Sub(runs)), upTo).Seconds() * pace
	if length > 0 {
		at = min(at, length)
	}
	return at
}

func (s *status) doing() string { return text(s.State.Get("state")) }

// active are the states in which a service isn't replaced for anything less than a new video.
func active(state string) bool {
	return slices.Contains([]string{"preparing", "starting", "playing", "paused"}, state)
}

// refusal is a command that can't be done, and needs no line in the log.
type refusal string

func (r refusal) Error() string { return string(r) }

// Service is the background service.
type Service struct {
	dir      string // of the socket
	port     int
	self     install
	instance string // unique even when a process number is reused
	log      *serviceLog
	// its socket, and the file that is
	listener         net.Listener
	mine             os.FileInfo
	lock             os.FileInfo // the file of the lock it holds
	unlock           func()
	player           player
	freshForRecovery bool        // unused since startup, owned by the action goroutine
	checked          checkedFilm // playback seen before rendering a message
	film             *heldFilm   // held only by the action goroutine
	recovery         addRecovery // owned by the action goroutine
	moves            sync.Mutex
	abortMove        context.CancelFunc
	actions          chan action
	quit             chan struct{} // told to end: one is enough
	ending           atomic.Bool   // nothing more is done for clients
	posts            posts
	last             atomic.Pointer[status] // what clients are told while the player is busy

	watching sync.Mutex // held while the watchers are sent a line
	watchers []watcher
	lastLine string
	asked    atomic.Bool // whether a client has ever connected

	// How long things take; the tests are in more of a hurry
	tick, idleEnd, aloneEnd, lookEvery, replyWait, watchWait time.Duration
}

// action is something for the player's goroutine to do.
type action struct {
	do    func() error
	what  string            // for the log, when it fails
	reply chan<- *py.Object // a client's
}

// posts are what the player has itself asked for. There's no limit to them, so that nothing that
// posts ever waits, the player's own goroutine least of all: it's the one that does them.
type posts struct {
	mu   sync.Mutex
	list []action
	wake chan struct{} // has one while there may be some
}

func (p *posts) add(a action) {
	p.mu.Lock()
	p.list = append(p.list, a)
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// take gives those there are, in order.
func (p *posts) take() []action {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.list
	p.list = nil
	return list
}

func newService(dir string, port int, log *serviceLog) *Service {
	return &Service{dir: dir, port: port, self: thisInstall(), instance: rand.Text(), log: log, actions: make(chan action, 64),
		freshForRecovery: true, quit: make(chan struct{}, 1), posts: posts{wake: make(chan struct{}, 1)},
		tick: time.Second, idleEnd: time.Hour, aloneEnd: 15 * time.Second, lookEvery: 5 * time.Second, replyWait: 20 * time.Second, watchWait: 2 * time.Second}
}

// Post has the player's goroutine do something, after what it's doing now. It never waits, so
// the player may post too.
func (s *Service) Post(what string, do func()) {
	s.posts.add(action{what: what, do: func() error { do(); return nil }})
}

// stop has the service end, after what it's doing now.
func (s *Service) stop() {
	select {
	case s.quit <- struct{}{}:
	default: // it's been told
	}
}

var (
	errAnother = errors.New("another service is running")
	errSilent  = errors.New("another service is running, but can't be reached at its socket")
)

func (s *Service) socket() string { return socketIn(s.dir) }

// claim makes this the one service there is, for as long as it runs: the kernel lets go of the
// lock when it ends, however it ends. It waits for one that's ending. One that answers on the
// socket is there to stay (a Python service has no such lock), and so is one that's too busy to:
// its socket is only for taking when it refuses us. (On macOS for a while: it refuses for a busy
// one too.)
func (s *Service) claim(wait time.Duration) (unlock func(), err error) {
	refused, enough := 0, 1
	if goruntime.GOOS == "darwin" {
		enough = 5
	}
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		unlock, err := runtime.Lock(lockIn(s.dir), 0)
		if err != nil && !errors.Is(err, runtime.ErrBusy) {
			return nil, err
		}
		c, there := connect(s.dir, time.Second)
		if c != nil || there != nil {
			if c != nil {
				c.Close()
			}
			if unlock != nil {
				unlock()
			}
			return nil, errAnother
		}
		if err == nil {
			_, gone := os.Stat(s.socket())
			if refused++; gone != nil || refused >= enough {
				os.Truncate(lockIn(s.dir), 0) // noteForeground's, from one that was killed
				return unlock, nil
			}
			unlock()
			continue
		}
		if time.Now().After(end) {
			return nil, errSilent
		}
	}
}

// Run is the service, from its start to its end. play makes the player once this is the only
// service, so that nothing else has its files.
func (s *Service) Run(play func(*Service) player) error {
	return s.RunContext(context.Background(), play)
}

func (s *Service) RunContext(ctx context.Context, play func(*Service) player) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	unlock, err := s.claim(10 * time.Second)
	if err != nil {
		return err
	}
	s.unlock = unlock
	defer func() { s.unlock() }()
	if s.lock, err = os.Stat(lockIn(s.dir)); err != nil {
		return err
	}
	if err := os.Remove(s.socket()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // a service that died left it
	}
	if err := s.listen(); err != nil {
		return err
	}
	defer func() { s.listener.Close() }()
	s.player = play(s)
	s.publish()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-signals:
			s.stop()
		case <-ctx.Done():
			s.stop()
		case <-ended:
		}
	}()
	go s.accept(s.listener)
	s.log.line("INFO", fmt.Sprintf("cast daemon on :%d, control %s", s.port, s.socket()))
	s.loop()
	return nil
}

// listen makes the socket.
func (s *Service) listen() error {
	l, err := net.Listen("unix", s.socket())
	if err != nil {
		return err
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false) // a newer one's may have its place by then
	if err = os.Chmod(s.socket(), 0o600); err == nil {
		s.mine, err = os.Stat(s.socket())
	}
	if err != nil {
		l.Close()
		return err
	}
	if s.listener != nil {
		s.listener.Close()
	}
	s.listener = l
	return nil
}

// reachable says whether clients can get to this service, once it has made its socket again if
// that was cleaned away and again is set, and has the lock again if that was. taken: another service
// has its place. When it's neither, as with a runtime folder that went at a logout and that only
// the system can make again, it may be better later.
func (s *Service) reachable(again bool) (ok, taken bool) {
	demo := demomode.Active()
	if demo != nil {
		dir, err := demo.CasterDir(false)
		if err != nil || dir != s.dir {
			return false, true
		}
	}
	if now, err := os.Stat(lockIn(s.dir)); err != nil || !os.SameFile(now, s.lock) {
		if demo != nil {
			return false, true
		}
		if dir, err := runtime.Dir("cast"); err != nil || dir != s.dir { // it makes the folder, if it may
			return false, false
		}
		unlock, err := runtime.Lock(lockIn(s.dir), 0)
		if err != nil {
			return false, errors.Is(err, runtime.ErrBusy)
		}
		s.unlock()
		s.unlock = unlock
		if s.lock, err = os.Stat(lockIn(s.dir)); err != nil {
			return false, false
		}
	}
	now, err := os.Stat(s.socket())
	if err == nil {
		same := os.SameFile(now, s.mine)
		return same, !same
	}
	if !again || !errors.Is(err, os.ErrNotExist) || s.listen() != nil {
		return false, false
	}
	s.log.line("INFO", "its socket was gone; it made another")
	go s.accept(s.listener)
	return true, false
}

func (s *Service) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		switch {
		case errors.Is(err, net.ErrClosed):
			return
		case err != nil: // too many open files, say
			s.log.line("WARN", "its socket: "+err.Error())
			time.Sleep(time.Second)
		default:
			s.asked.Store(true)
			go s.serve(c)
		}
	}
}

func (s *Service) loop() {
	idleSince, looked, taken := time.Now(), time.Now(), 0
	started := idleSince
	for {
		select {
		case <-s.quit:
			s.end()
			return
		case <-s.posts.wake:
			for _, a := range s.posts.take() {
				s.safely(a.what, a.do)
				s.publish()
			}
			idleSince = time.Now()
			continue
		case a := <-s.actions:
			err := s.safely(a.what, a.do)
			if s.ending.Load() {
				return // it was endUnlessOn: what came after it isn't begun
			}
			s.publish()
			if a.reply != nil {
				r := py.NewObject()
				if err != nil {
					message := err.Error()
					if a.what == resumeForAdd || a.what == addAfterResume {
						// The daemon may have noted secrets this client hasn't seen.
						message = rimokonlog.HideSecrets(message)
					}
					r.Set("error", message)
				} else {
					r.Set("ok", true)
				}
				if p, ok := s.player.(interface{ Note() string }); ok {
					if note := p.Note(); note != "" {
						r.Set("note", note)
					}
				}
				a.reply <- r
			}
			idleSince = time.Now()
			continue
		case <-time.After(s.tick):
		}
		s.safely("poll", func() error { s.player.Poll(); return nil })
		s.publish()
		st := s.last.Load()
		on := active(st.doing()) && !st.waits // a queue that only waits is kept in its file: a new service goes on with it (#788)
		if on {
			idleSince = time.Now()
		} else if time.Since(idleSince) > s.idleEnd && !s.watched() {
			s.log.line("INFO", "idle for an hour; exiting")
			s.end()
			return
		}
		if on {
			// A client that asks whether there's a service has the lock for a moment: look again.
			// The video goes on while nobody else is here
			if _, is := s.reachable(true); !is {
				taken = 0
			} else {
				taken++
			}
			if taken < 3 {
				continue
			}
			s.log.line("INFO", "another service has taken its place; exiting")
			s.end()
			return
		}
		if time.Since(started) > s.aloneEnd && !s.asked.Load() {
			// Slow to start, it lost to another service, which has been told to quit since; the
			// client that started it connects at once, or has given up
			s.log.line("INFO", "no client came; exiting")
			s.end()
			return
		}
		if time.Since(looked) < s.lookEvery {
			continue
		}
		looked = time.Now()
		if s.self.outdated() {
			// The next client starts the new build; a watcher, like the bar's, connects again
			// and does that
			s.log.line("INFO", "this install of cast is gone or was upgraded; exiting")
			s.end()
			return
		}
		if _, err := os.Stat(s.socket()); err == nil {
			if ok, _ := s.reachable(false); ok { // it may have gone since that look
				continue
			}
		}
		s.log.line("INFO", "its socket is gone, so no client can reach it; exiting")
		s.end()
		return
	}
}

func (s *Service) end() {
	// It goes on taking clients, so that they see there's a service and wait for it to go, but
	// hangs up on them: one that was told something now would wait for nothing
	s.ending.Store(true)
	s.safely("quit", func() error { s.player.End(); return nil })
}

// endUnlessOn ends the service if nothing is playing or paused, and it isn't past by yet (in Unix
// milliseconds; 0 for any time). It's one of the player's commands, so nothing starts between the
// look and the end.
func (s *Service) endUnlessOn(by float64) error {
	if by > 0 && float64(time.Now().UnixMilli()) > by { // it came late to this, and its client has given up
		return refusal("it's too late to end the background service")
	}
	if st := s.player.Status(); active(st.doing()) {
		return refusal("something is playing or paused")
	}
	s.end()
	return nil
}

// safely does one thing of the player's. What goes wrong in it is logged, and the service goes
// on, the video with it.
func (s *Service) safely(what string, do func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			s.log.crash(what, r, debug.Stack())
			err = errors.New("something went wrong in Rimokon; see: rimokon logs")
		}
	}()
	err = do()
	var no refusal
	if err != nil && !errors.As(err, &no) {
		s.log.failed(what, err)
	}
	return err
}

// publish says what the player is at now: to clients that ask, and to the watchers when it's
// not what they were told last.
func (s *Service) publish() {
	s.checkFilm()
	st := s.player.Status()
	s.markPlayback(&st)
	s.last.Store(&st)
	line := py.Dumps(st.State, true) + "\n"
	s.watching.Lock()
	defer s.watching.Unlock()
	if line == s.lastLine {
		return
	}
	s.lastLine = line
	s.watchers = slices.DeleteFunc(s.watchers, func(w watcher) bool { return !s.tell(w.conn, line) })
}

// tell sends a watcher a line. One that doesn't read them is hung up on, so that it can't hold
// up the video.
func (s *Service) tell(c net.Conn, line string) bool {
	c.SetWriteDeadline(time.Now().Add(s.watchWait))
	if _, err := io.WriteString(c, line); err != nil {
		c.Close()
		return false
	}
	return true
}

// watcher is a client that's told each change of the state.
type watcher struct {
	conn    net.Conn
	listens bool // no more than that: it's there whether or not anybody is about to cast
}

// watched is whether the service stays, idle, for somebody who watches.
func (s *Service) watched() bool {
	s.watching.Lock()
	defer s.watching.Unlock()
	return slices.ContainsFunc(s.watchers, func(w watcher) bool { return !w.listens })
}

// watch sends a client the state from now on, until it hangs up.
func (s *Service) watch(c net.Conn, listens bool) {
	s.watching.Lock()
	ok := s.tell(c, s.lastLine)
	if ok {
		s.watchers = append(s.watchers, watcher{c, listens})
	}
	s.watching.Unlock()
	if !ok {
		return
	}
	io.Copy(io.Discard, c) // until either side hangs up
	s.watching.Lock()
	defer s.watching.Unlock()
	s.watchers = slices.DeleteFunc(s.watchers, func(w watcher) bool { return w.conn == c })
}

func (s *Service) serve(c net.Conn) {
	defer c.Close()
	say := func(o *py.Object) { io.WriteString(c, py.Dumps(o, true)+"\n") }
	line, _ := bufio.NewReader(c).ReadBytes('\n') // as far as it came, if it ended without one
	v, _ := py.LoadText(line)
	req := py.AsObject(v)
	args, isList := req.Get("args").([]any)
	if req == nil || !req.Has("cmd") || req.Has("args") && !isList {
		say(py.NewObject().Set("error", "bad request"))
		return
	}
	cmd, isText := req.Get("cmd").(string)
	if s.ending.Load() && cmd != "quit" {
		return
	}
	st := s.last.Load()
	switch {
	case !isText:
		say(py.NewObject().Set("error", "unknown command "+py.ValueRepr(req.Get("cmd"))).Set("state", st.State))
	case cmd == "hello": // answered here, so a busy player can't hold it up
		say(py.NewObject().Set("ok", true).Set("script", s.self.Script).Set("build", s.self.Build).Set("pid", os.Getpid()).Set("instance", s.instance).
			Set("state", st.doing()).Set("host", orNull(st.Host)).Set("tv", orNull(st.TV)).Set("via", st.Via))
	case cmd == watchCast:
		say(playbackSummary(st, py.AsObject(req.Get("opts"))))
	case cmd == "status":
		say(py.NewObject().Set("ok", true).Set("state", st.as(time.Now())))
	case cmd == "handoff":
		say(s.handoff(c, py.AsObject(req.Get("opts"))))
	case cmd == "watch":
		s.watch(c, py.AsObject(req.Get("opts")).Get("listens") == true)
	case cmd == "quit" && py.AsObject(req.Get("opts")).Get("unless_on") != true:
		s.cancelMove()
		s.stop()
		io.Copy(io.Discard, c) // it answers by ending
	default:
		s.cancelMove()
		opts := py.AsObject(req.Get("opts"))
		if opts == nil {
			opts = py.NewObject()
		}
		do := func() error { return s.do(cmd, args, opts) }
		if cmd == controlCast {
			do = func() error { return s.controlObserved(opts) }
		}
		if cmd == "quit" {
			do = func() error { return s.endUnlessOn(number(opts.Get("by"))) }
		}
		reply := make(chan *py.Object, 1)
		late := time.After(s.replyWait)
		r := py.NewObject()
		select {
		case s.actions <- action{what: cmd, reply: reply, do: do}:
		case <-late: // nor is it done later, when its client has given up
			if !s.ending.Load() {
				say(r.Set("error", "the background service is busy; try again").Set("state", s.last.Load().State))
			}
			return
		}
		select {
		case r = <-reply:
		case <-late: // it's still at it: the client gets the state as it is
			if s.ending.Load() {
				return // it never will be
			}
		}
		say(r.Set("state", s.last.Load().State))
	}
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// serviceLog is the service's log: lines in its own file (its stderr, which the client pointed
// there: ffmpeg's and the TVs' lines too), some of them in beam's log as well, redacted there.
type serviceLog struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *serviceLog) own(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintln(l.w, time.Now().Format("15:04:05"), text)
}

func (l *serviceLog) line(level, text string) {
	l.own(text)
	if level != "" {
		rimokonlog.Log("cast", level, text)
	}
}

// failed is a command that went wrong. An *Error's message may name a video: beam's log gets
// its other one.
func (l *serviceLog) failed(what string, err error) {
	l.own(what + ": " + err.Error())
	var named *Error
	if errors.As(err, &named) && named.LogMessage != "" {
		rimokonlog.LogSafe("cast", "WARN", word(what)+": "+named.LogMessage, "")
		return
	}
	rimokonlog.LogSafe("cast", "WARN", word(what), err.Error())
}

func (l *serviceLog) crash(what string, why any, stack []byte) {
	l.own(what + ": crashed: " + fmt.Sprint(why) + "\n" + string(stack))
	rimokonlog.LogSafe("cast", "ERROR", word(what)+" crashed", fmt.Sprint(why))
}

// logWords are cast's commands, which a line in beam's log may name.
var logWords = []string{"daemon", "play", "add", "resume", "toggle", "next", "prev", "jump", "restart", "seek", "remove",
	"move", "status", "thumbs", "videos", "watch", "pause", "stop", "clear", "quit", "resync"}

// word is a command as beam's log has it: Beam's own words only, as anything may come in from
// a command line or the socket.
func word(cmd string) string {
	switch cmd {
	case resumeForAdd:
		return "resume"
	case addAfterResume:
		return "add"
	}
	if slices.Contains(logWords, cmd) || cmd == "poll" || cmd == "prepare" {
		return cmd
	}
	return "…"
}
