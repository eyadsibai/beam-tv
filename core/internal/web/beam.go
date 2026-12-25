package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
	"github.com/eyadsibai/rimokon/core/internal/shared/command"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

const (
	usual       = 30 * time.Second // for a command to end
	statusFresh = 2 * time.Second  // a status is shown again for this long
	appsEvery   = time.Minute      // the app buttons are asked for again this often, and when the TV changes
	pipeIdle    = time.Minute      // an unused pipe is closed
)

// Beam runs beam and cast for the page. With a TV or a speaker it's pinned to them (beam -t, -s);
// otherwise its commands follow the current TV, so switching TVs from the page works.
type Beam struct {
	About       func(kind string) Kind // what the page needs of the TV's kind
	Path        func() string          // the program, as it is now: an update may move it
	TV, Speaker string                 // what it's pinned to
	Env         []string               // its environment
	Scenes      string                 // the folder of the scenes
	IsCommand   func(string) bool      // whether beam has a command of this name, which it runs over a scene called so

	run1    func(argv []string, timeout time.Duration, input string) (bool, string) // for the tests (run)
	demoRun DemoExecutor
	now     func() time.Time // theirs too

	ctx     context.Context // the server's: once it's done, what runs is ended (Serve sets it)
	running atomic.Int32    // the commands that run

	mu                    sync.Mutex
	strip                 remotecontrol.Strip
	source                [5]string
	instance, sourceStamp string
	request               uint64
	changing              int
	last                  object // the last status, and when
	lastAt                time.Time
	kind, id              string // the TV it was about

	apps          []button  // the app buttons, and the TV they're for
	appsFor       [2]string // (kind, id)
	shows         []any     // the displayed TV’s buttons, last read by status
	appsAt        time.Time // zero: never
	appsLoading   bool
	appsGen       int  // one up when the TV changes: only that lookup's answer is kept
	appsChecked   bool // the list is from the TV's own (beam apps' "checked")
	appsReachable bool // the TV answered the status that the list was asked for

	pipe     *pipe
	pipeUsed time.Time

	keys, levels *queue // what's pressed and typed, and the volume, for the TV there is (inTurn)
	closed       bool   // Close was called: no more pipes
}

type button struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (b *Beam) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

// argv is beam's command line, for a TV (none: the current one, or the one it's pinned to).
func (b *Beam) argv(tv string, args ...string) []string {
	argv := []string{b.Path()}
	if tv != "" {
		argv = append(argv, "-t", tv)
	}
	if b.Speaker != "" {
		argv = append(argv, "-s", b.Speaker)
	}
	return append(argv, args...)
}

// beam runs a beam command, with input (a link, a search) as the line on its stdin.
func (b *Beam) beam(timeout time.Duration, input string, args ...string) (ok bool, out string) {
	return b.run(b.argv(b.TV, args...), timeout, input)
}

// run is what argv printed, or the last line of why it failed. A command that takes too long is
// ended, with the tool it runs.
func (b *Beam) run(argv []string, timeout time.Duration, input string) (ok bool, out string) {
	return b.runWith(nil, argv, timeout, input)
}

// runWith is run with these in the command's environment too.
func (b *Beam) runWith(env, argv []string, timeout time.Duration, input string) (ok bool, out string) {
	b.running.Add(1)
	defer b.running.Add(-1)
	if b.demoRun != nil {
		ctx := b.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return b.demoRun(ctx, argv, input)
	}
	if b.run1 != nil {
		return b.run1(argv, timeout, input)
	}
	if argv[0] == "cast" {
		if _, err := exec.LookPath("cast"); err != nil { // then the one beside beam
			argv = slices.Concat([]string{filepath.Join(filepath.Dir(b.Path()), "cast")}, argv[1:])
		}
	}
	if input != "" {
		input += "\n"
	}
	ctx := b.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r, err := command.Run(ctx, argv, slices.Concat(b.Env, env), input)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return false, "the TV took too long to answer"
	case errors.Is(err, context.Canceled):
		return false, "rimokon web is stopping"
	case err != nil:
		return false, "can't run " + filepath.Base(argv[0]) + " (" + command.Why(err) + ")"
	case r.Code == 0:
		return true, py.Strip(r.Out)
	}
	if lines := py.SplitLines(py.Strip(r.Err)); len(lines) > 0 {
		if last := lines[len(lines)-1]; !strings.HasSuffix(last, pair.ErrDidntAsk.Error()) {
			return false, last
		}
		return false, pair.ErrDidntAsk.Error()
	}
	return false, "exit " + strconv.Itoa(r.Code)
}

// status is beam status and cast's, with what the page shows besides.
func (b *Beam) status() object {
	b.mu.Lock()
	if b.last != nil && b.clock().Sub(b.lastAt) < statusFresh {
		defer b.mu.Unlock()
		return b.last
	}
	b.request++
	seq, changing := b.request, b.changing != 0
	b.mu.Unlock()

	ok, out := b.beam(20*time.Second, "", "status", "--json", "--remote-controls")
	state := object{"error": out}
	if ok {
		v, _ := parse([]byte(out))
		if state, ok = v.(object); !ok {
			state = object{"error": "rimokon status didn't return its usual JSON"}
		}
	}
	state["cast"] = object{}
	// While a presentation has the TV there is no cast
	if shown := b.presentation(state); len(shown) > 0 {
		state["present"] = shown
	} else if ok, out := b.run([]string{"cast", "status", "--json"}, 10*time.Second, ""); ok {
		if v, ok := parse([]byte(out)); ok {
			state["cast"] = v
		}
	}
	state["pinned"] = b.TV != ""
	tv, _ := state["tv"].(object)
	kind, id := word(tv, "backend"), word(tv, "id")
	// A scene called like one of beam's commands can't run (the command wins): no button for it
	if scenes, ok := state["scenes"].([]any); ok {
		state["scenes"] = slices.DeleteFunc(scenes, func(s any) bool {
			scene, _ := s.(object)
			name, ok := scene["name"].(string)
			return ok && b.IsCommand(name)
		})
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// A slow command or another phone's poll can overtake this read.
	// Return its levels and cast just the same, without publishing a new
	// destination, changing rooms or caching the possibly stale report.
	if changing || seq != b.request {
		delete(state, "contextual")
		delete(state, "shows")
		state["apps"] = []button{}
		if b.appsFor == [2]string{kind, id} {
			state["apps"] = b.apps
		}
		// A level press can overlap several polls. Keep existing controls
		// only for a phone already bound to this exact room and app.
		sp, _ := state["speaker"].(object)
		same := kind == b.kind && id == b.id && b.source[2] == word(tv, "app") &&
			(b.strip.Route != "speaker" || b.strip.Target == word(sp, "id"))
		if same && b.strip.Source != "" {
			state["keep_source"] = b.strip.Source
		} else if !same && b.last != nil {
			state["superseded"] = true
		}
		return state
	}
	b.bindStrip(state, tv, seq)
	b.shows, _ = state["shows"].([]any)
	if kind == "" || b.strip.Mode == remotecontrol.SpeakerOnly {
		state["apps"] = []button{}
	} else {
		state["apps"] = b.appButtons([2]string{kind, id}, tv["reachable"] != false)
	}
	// Another TV (picked here, on the bar or with beam use): the pipe still talks to the old one,
	// even when both are LGs, so the next key opens a new one
	if kind != b.kind || id != b.id {
		if b.kind != "" {
			b.endQueues()
		}
		b.closePipe()
		b.kind, b.id = kind, id
	}
	b.last, b.lastAt = state, b.clock()
	return state
}

// Kind is what the page needs to know of a kind of TV.
type Kind struct {
	Pipe    bool // beam tv pipe: one connection that stays open, so keys are quick
	Apps    bool // it opens apps
	YouTube bool // it plays YouTube links itself, and isn't cast them
	Cast    bool // it can be sent a video
}

// kindNow is the kind of the TV that commands go to.
func (b *Beam) kindNow() string {
	b.mu.Lock()
	kind, changing := b.kind, b.changing != 0
	b.mu.Unlock()
	if kind == "" || changing {
		// An overlapping read still identifies the TV, even when we
		// can't install its controls or remember it for the next key.
		tv, _ := b.status()["tv"].(object)
		return word(tv, "backend")
	}
	return kind
}

// appButtons are your favourites that the TV (kind, id) can open, as on the bar and the Mac. beam
// apps is asked in the background (a TV can take a while to list its apps) while the last answer
// is shown: at once for another TV, once a minute after that, and when a TV that wasn't answering
// when its list was made answers again. One that can't open apps has none.
func (b *Beam) appButtons(tv [2]string, reachable bool) []button { // caller holds b.mu
	if b.appsFor != tv || b.apps == nil {
		// A lookup that's still running for the TV before mustn't land here
		b.appsGen++
		b.apps, b.appsFor, b.appsAt, b.appsLoading = []button{}, tv, time.Time{}, false
		b.appsChecked, b.appsReachable = false, false
	}
	due := b.appsAt.IsZero() || b.clock().Sub(b.appsAt) >= appsEvery || reachable && !b.appsChecked && !b.appsReachable
	if b.About(tv[0]).Apps && !b.appsLoading && due {
		b.appsLoading = true
		go b.loadApps(tv[1], b.appsGen, reachable)
	}
	return b.apps
}

// loadApps asks beam apps about the TV that the status named, so that a switch in the meantime
// can't give another TV's apps, and keeps the answer if it's still wanted.
func (b *Beam) loadApps(tv string, gen int, reachable bool) {
	ok, out := b.run(b.argv(tv, "apps", "--json"), 40*time.Second, "")
	var list []any
	var checked bool
	if ok {
		v, _ := parse([]byte(out))
		answer, _ := v.(object)
		if about, given := answer["tv"]; !given || about == tv {
			list, _ = answer["apps"].([]any)
			checked = answer["checked"] == true
		}
	}
	apps := []button{}
	for _, v := range list {
		row, _ := v.(object)
		if id := text(row["id"]); id != "" && row["available"] == true {
			label := text(row["label"])
			if label == "" {
				label = text(row["name"])
			}
			if label == "" {
				label = id
			}
			apps = append(apps, button{id, label})
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if gen != b.appsGen { // the TV changed while this ran
		return
	}
	if list != nil || b.appsAt.IsZero() { // a lookup that failed keeps the last list
		b.apps, b.appsChecked = apps, checked && list != nil
	}
	b.appsReachable, b.appsAt, b.appsLoading = reachable, b.clock(), false
}

// text is a text or a number in some JSON, as text.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func (b *Beam) forgetStatus() {
	b.mu.Lock()
	defer b.mu.Unlock()
	// A level or a sleep timer can change without invalidating the
	// destination of the next step already waiting in its queue.
	b.last = nil
	b.request++
}

// forgetTV is for when another TV was picked: the pipe to the old one closes, and plain commands
// are used until the next status says which TV it is now.
func (b *Beam) forgetTV() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.invalidate()
	b.endQueues()
	b.closePipe()
	b.kind, b.id = "", ""
	b.shows = nil
}

// tvs is beam tvs --json: a row for each TV set up; nil when it's something else.
func (b *Beam) tvs() (ok bool, msg string, rows []object) {
	ok, out := b.beam(10*time.Second, "", "tvs", "--json")
	if !ok {
		return false, out, nil
	}
	v, _ := parse([]byte(out))
	list, isList := v.([]any)
	if !isList {
		return false, "rimokon tvs didn't return its usual JSON", nil
	}
	for _, v := range list {
		if row, _ := v.(object); row != nil {
			if _, named := row["name"].(string); named {
				rows = append(rows, row)
			}
		}
	}
	return true, "", rows
}

func (b *Beam) isTV(name string) bool {
	if !nameRe.MatchString(name) {
		return false
	}
	_, _, rows := b.tvs()
	return slices.ContainsFunc(rows, func(row object) bool { return row["name"] == name })
}

// tvList is GET /tvs, for the extension's list of TVs: a name, a kind, and which is current.
func (b *Beam) tvList() answer {
	ok, msg, rows := b.tvs()
	if !ok {
		return answer{msg: msg}
	}
	tvs := []object{}
	for _, row := range rows {
		tvs = append(tvs, object{"name": row["name"], "kind": word(row, "kind"), "current": row["current"] == true,
			"can_cast": b.About(word(row, "kind")).Cast})
	}
	return answer{ok: true, data: object{"tvs": tvs, "pinned": b.TV}}
}

// pipe is a beam tv pipe that runs.
type pipe struct {
	cmd   *exec.Cmd
	in    *os.File
	ended chan struct{} // closed once it has
	said  *firstOf      // its stderr, for why it ended: read it then

	asked   int                     // the number of the last line it was given
	waiting map[int]chan pipeAnswer // the lines it hasn't answered yet, under Beam.mu
}

// firstOf keeps the first 2 KB written to it.
type firstOf struct{ kept bytes.Buffer } // (not embedded: its ReadFrom would keep it all)

func (f *firstOf) Write(b []byte) (int, error) {
	f.kept.Write(b[:min(len(b), 2048-f.kept.Len())])
	return len(b), nil
}

// pipeWait is how long a line may take to go into the pipe. One that stops reading fills up
// (64 KiB), and is then taken as broken.
const pipeWait = 2 * time.Second

// openPipe starts one. Of what it says, only the answers to the lines it's given are read: the page asks
// for the status.
func (b *Beam) openPipe() bool {
	if b.demoRun != nil {
		return false
	}
	if b.closed {
		return false
	}
	argv := b.argv(b.TV, "tv", "pipe")
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = b.Env
	why := &firstOf{}
	c.Stderr, c.WaitDelay = why, time.Second // (something it started may still have it)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	r, w, err := os.Pipe() // (StdinPipe's has no deadline)
	if err != nil {
		return false
	}
	said, says, err := os.Pipe()
	if err != nil {
		r.Close()
		w.Close()
		return false
	}
	c.Stdin, c.Stdout = r, says
	err = c.Start()
	r.Close()
	says.Close()
	if err != nil {
		w.Close()
		said.Close()
		return false
	}
	p := &pipe{cmd: c, in: w, ended: make(chan struct{}), said: why, waiting: map[int]chan pipeAnswer{}}
	read := make(chan struct{})
	go func() {
		defer close(read)
		b.answers(p, said)
	}()
	go func() {
		c.Wait()
		said.SetReadDeadline(time.Now().Add(time.Second)) // something it started may still have the other end
		<-read
		said.Close()
		close(p.ended)
	}()
	b.pipe = p
	return true
}

// answers hands out what the pipe says of the lines it was given, until it ends.
func (b *Beam) answers(p *pipe, said io.Reader) {
	for r := bufio.NewReader(said); ; {
		text, err := r.ReadBytes('\n')
		var a pipeAnswer
		if json.Unmarshal(text, &a) == nil && a.ID != 0 {
			b.mu.Lock()
			if asked := p.waiting[a.ID]; asked != nil {
				asked <- a
				delete(p.waiting, a.ID)
			}
			b.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// endPipe is closePipe for p, unless there's another by now.
func (b *Beam) endPipe(p *pipe) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pipe == p {
		b.closePipe()
	}
}

// closePipe ends the pipe, if there's one; the caller has b.mu. A line that's being written to it
// fails at once.
func (b *Beam) closePipe() {
	if b.pipe == nil {
		return
	}
	b.pipe.in.Close()
	select {
	case <-b.pipe.ended: // its process id may be another program's by now
	default:
		syscall.Kill(-b.pipe.cmd.Process.Pid, syscall.SIGTERM)
	}
	b.pipe = nil
}

func (b *Beam) closeIdlePipe() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pipe != nil && len(b.pipe.waiting) == 0 && b.clock().Sub(b.pipeUsed) > pipeIdle {
		b.closePipe()
	}
}

// Close ends what it keeps open, and waits for the commands that run, once b.ctx is done, to end
// (command.Stopping).
func (b *Beam) Close() {
	b.mu.Lock()
	b.closed = true
	b.endQueues()
	b.closePipe()
	b.mu.Unlock()
	for end := time.Now().Add(command.Stopping + time.Second); b.running.Load() > 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
}

// presentation is what's presented from this computer (rimokon present), if anything is. A page that's
// pinned to a TV shows only one that's on that TV.
func (b *Beam) presentation(state object) object {
	ok, out := b.run([]string{b.Path(), "present", "status", "--json"}, 5*time.Second, "")
	if !ok {
		return nil
	}
	v, _ := parse([]byte(out))
	shown, _ := v.(object)
	if shown["pages"] == nil { // {}: nothing is
		return nil
	}
	if b.TV != "" {
		tv, _ := state["tv"].(object)
		on, _ := shown["tvs"].([]any)
		if !slices.ContainsFunc(on, func(name any) bool { return name == word(tv, "id") }) {
			return nil
		}
	}
	return shown
}
