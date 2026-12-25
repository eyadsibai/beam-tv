package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// What the server does for a phone is in core/internal/contract/web. Here is what takes a
// minute, or a moment that's hard to hit.

// fake answers for beam and cast, and has the clock.
type fake struct {
	mu     sync.Mutex
	asked  int // how often for the apps
	ran    []string
	status string // what beam status --json prints
	apps   string
	hold   chan struct{} // the next answer about the apps waits for this
	at     time.Time
}

func (f *fake) run(argv []string, _ time.Duration, _ string) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, strings.Join(argv, " "))
	switch strings.Join(argv[len(argv)-2:], " ") {
	case "--json --remote-controls":
		return true, f.status
	case "apps --json":
		f.asked++
		out, hold := f.apps, f.hold
		f.hold = nil
		if hold != nil {
			f.mu.Unlock()
			<-hold
			f.mu.Lock()
		}
		return out != "", out
	}
	return true, ""
}

func (f *fake) set(tv, more, apps string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = fmt.Sprintf(`{"tv": {"id": %q, "backend": "lg"%s}}`, tv, more)
	f.apps = apps
}

func newFake(t *testing.T) (*fake, *Beam) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // no TVs, whatever yours are called
	f := &fake{at: time.Unix(1000, 0)}
	return f, &Beam{Path: func() string { return "beam" }, run1: f.run, now: func() time.Time { return f.at }, IsCommand: func(string) bool { return false },
		About: func(kind string) Kind { // as cli tells it
			can := kind != "dlna"
			return Kind{Pipe: can, Apps: can, YouTube: can}
		}}
}

// shown is what the page shows for the apps, once nothing is being asked.
func shown(t *testing.T, b *Beam) string {
	t.Helper()
	b.forgetStatus()
	b.status()
	for range 500 {
		b.mu.Lock()
		loading, apps := b.appsLoading, b.apps
		b.mu.Unlock()
		if !loading {
			var ids []string
			for _, a := range apps {
				ids = append(ids, a.ID+"="+a.Label)
			}
			return strings.Join(ids, " ")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the apps are still being asked for")
	return ""
}

func listOf(tv, id string, checked bool) string {
	return fmt.Sprintf(`{"tv": %q, "checked": %v, "apps": [{"id": %q, "name": "The %s", "available": true}]}`, tv, checked, id, id)
}

func TestAppsAreAskedForAgain(t *testing.T) {
	f, b := newFake(t)
	step := func(what, want string, asked int) {
		t.Helper()
		if got := shown(t, b); got != want || f.asked != asked {
			t.Errorf("%s: %q after %d questions, want %q after %d", what, got, f.asked, want, asked)
		}
	}
	f.set("living", "", listOf("living", "netflix", true))
	step("at first", "netflix=The netflix", 1)
	step("the same TV", "netflix=The netflix", 1)
	f.set("bedroom", "", listOf("living", "netflix", true)) // beam answers for the TV before
	step("another TV", "", 2)
	f.set("bedroom", "", listOf("bedroom", "plex", true))
	f.at = f.at.Add(appsEvery - time.Second)
	step("within the minute", "", 2)
	f.at = f.at.Add(2 * time.Second)
	step("after a minute", "plex=The plex", 3)
	f.set("bedroom", "", "")
	f.at = f.at.Add(appsEvery)
	step("a failed question keeps the last list", "plex=The plex", 4)
}

func TestUncheckedAppsAreAskedForOnceTheTVAnswers(t *testing.T) {
	f, b := newFake(t)
	for i, c := range []struct {
		reachable string
		asked     int
	}{{"false", 1}, {"false", 1}, {"true", 2}, {"true", 2}} { // it answers but can't list them: not again
		f.set("living", `, "reachable": `+c.reachable, `{"tv": "living", "checked": false, "apps": []}`)
		if shown(t, b); f.asked != c.asked {
			t.Errorf("status %d (reachable: %s): asked %d times, want %d", i, c.reachable, f.asked, c.asked)
		}
	}
}

func TestTheAppsDontHoldUpTheStatusNorLandOnAnotherTV(t *testing.T) {
	f, b := newFake(t)
	f.set("living", "", listOf("living", "netflix", true))
	hold := make(chan struct{})
	f.hold = hold
	if apps := b.status()["apps"].([]button); len(apps) != 0 { // at once
		t.Errorf("apps %v", apps)
	}
	for range 500 { // until it's being asked
		f.mu.Lock()
		asked := f.asked
		f.mu.Unlock()
		if asked == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.set("bedroom", "", listOf("bedroom", "plex", true))
	if got := shown(t, b); got != "plex=The plex" {
		t.Errorf("the new TV's: %q", got)
	}
	close(hold)
	time.Sleep(50 * time.Millisecond)
	if got := shown(t, b); got != "plex=The plex" {
		t.Errorf("after the old TV's late answer: %q", got)
	}
}

// pipes says whether the pipe sent a line that was made now.
func pipes(b *Beam, text string) bool {
	how, _ := b.sendPipe(text, turn{made: time.Now(), queue: newQueue()})
	return how == sent
}

func TestAnUnusedPipeCloses(t *testing.T) {
	f, b := newFake(t)
	lines := answering(t, b, "")
	f.set("living", "", "")
	shown(t, b)
	if !pipes(b, "key UP") {
		t.Fatal("no pipe")
	}
	p := b.pipe
	f.at = f.at.Add(pipeIdle)
	b.closeIdlePipe()
	if b.pipe != p {
		t.Error("closed within the minute")
	}
	f.at = f.at.Add(time.Second)
	b.closeIdlePipe()
	select {
	case <-p.ended:
	case <-time.After(10 * time.Second):
		t.Error("still running after a minute")
	}
	if got := lines(); b.pipe != nil || !slices.Equal(got, []string{"key_UP"}) {
		t.Errorf("pipe %v, it got %q", b.pipe, got)
	}
}

// A pipe that has ended is let go of whole: its end of the pipe is closed, not left to the GC.
func TestAnEndedPipeIsClosed(t *testing.T) {
	f, b := newFake(t)
	beam := filepath.Join(t.TempDir(), "beam")
	b.Path = func() string { return beam }
	if err := os.WriteFile(beam, []byte("#!/bin/sh\nread line\necho '{\"id\": 1, \"sent\": true}'\n"), 0o755); err != nil { // one line, then it ends
		t.Fatal(err)
	}
	f.set("living", "", "")
	shown(t, b)
	if !pipes(b, "key UP") {
		t.Fatal("no pipe")
	}
	p := b.pipe
	select {
	case <-p.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the pipe still runs")
	}
	if !pipes(b, "key DOWN") { // a new one
		t.Fatal("no new pipe")
	}
	if _, err := p.in.Write(nil); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the ended pipe is still open: %v", err)
	}
	b.Close()
}

// A pipe that has stopped reading holds nothing up: a line that can't go in fails, and while it
// waits the status is answered and the server can end.
func TestAStuckPipe(t *testing.T) {
	f, b := newFake(t)
	beam := filepath.Join(t.TempDir(), "beam")
	b.Path = func() string { return beam }
	if err := os.WriteFile(beam, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.set("living", "", "")
	shown(t, b)
	b.mu.Lock()
	if !b.openPipe() {
		t.Fatal("no pipe")
	}
	p := b.pipe
	b.mu.Unlock()
	full := strings.Repeat("x", 1<<17) // more than a pipe holds
	sent := make(chan bool, 1)
	go func() { sent <- pipes(b, full) }()
	select {
	case ok := <-sent:
		if ok {
			t.Error("a line that didn't go in went")
		}
	case <-time.After(pipeWait + 2*time.Second):
		t.Fatal("a line waits for the pipe for good")
	}
	select {
	case <-p.ended:
	case <-time.After(10 * time.Second):
		t.Error("the stuck pipe still runs")
	}

	go func() { sent <- pipes(b, full) }()
	time.Sleep(200 * time.Millisecond) // it waits for the pipe
	done := make(chan struct{})
	go func() {
		b.forgetStatus()
		b.status()
		b.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(pipeWait / 2):
		t.Fatal("held up by a line for the pipe")
	}
	select {
	case ok := <-sent:
		if ok {
			t.Error("a line went into a closed pipe")
		}
	case <-time.After(pipeWait / 2):
		t.Error("the line still waits after the end")
	}
}

// A command may take longer than a connection may be silent: the answer still gets there.
func TestALongCommandIsAnswered(t *testing.T) {
	_, b := newFake(t)
	b.run1 = func([]string, time.Duration, string) (bool, string) {
		time.Sleep(400 * time.Millisecond)
		return true, ""
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	token, err := LoadToken(false)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	s := &Server{Beam: b, Token: token, patience: 100 * time.Millisecond}
	go func() { ended <- s.Serve(ctx, l) }()
	r, _ := http.NewRequest("POST", "http://"+l.Addr().String()+"/api/media", strings.NewReader(`{"cmd": "play"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Beam-Token", token.Get())
	a, err := (&http.Client{Transport: &http.Transport{}}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	var got map[string]any
	if json.NewDecoder(a.Body).Decode(&got); a.StatusCode != 200 || got["ok"] != true {
		t.Errorf("%d %v", a.StatusCode, got)
	}
	stop()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

// What runs as the server stops is ended, and waited for: the command and what it started.
func TestAStopEndsWhatRuns(t *testing.T) {
	_, b := newFake(t)
	b.run1 = nil
	dir := t.TempDir()
	beam, pidFile := filepath.Join(dir, "beam"), filepath.Join(dir, "pid")
	b.Path = func() string { return beam }
	if err := os.WriteFile(beam, []byte("#!/bin/sh\nsleep 60 &\npid=\"${0%/*}/pid\"\necho $$ $! >\"$pid.new\"\nmv \"$pid.new\" \"$pid\"\nwait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	token, _ := LoadToken(false)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- (&Server{Beam: b, Token: token}).Serve(ctx, l) }()
	go func() {
		r, _ := http.NewRequest("POST", "http://"+l.Addr().String()+"/api/power", strings.NewReader(`{"on": true}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Beam-Token", token.Get())
		if a, err := (&http.Client{Transport: &http.Transport{}}).Do(r); err == nil {
			a.Body.Close()
		}
	}()
	var pid, child int // beam tv on, and what it started
	for began := time.Now(); child == 0; time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > 10*time.Second {
			t.Fatal("rimokon tv on never started")
		}
		data, _ := os.ReadFile(pidFile)
		fmt.Sscan(string(data), &pid, &child)
	}
	stop()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the server didn't end")
	}
	for what, pid := range map[string]int{"rimokon tv on": pid, "what rimokon tv on started": child} {
		if syscall.Kill(pid, 0) == nil {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("%s still runs", what)
		}
	}
}

// What it prints of a fault starts with the name the program was run as.
func TestAFaultSaysWhichProgram(t *testing.T) {
	t.Setenv("BEAM_STARTED", "1")
	defer naming.Start(naming.New, nil, os.Stderr)
	for _, name := range []string{naming.Old, naming.New} {
		naming.Start(name, nil, os.Stderr)
		_, b := newFake(t)
		b.run1 = func([]string, time.Duration, string) (bool, string) { panic("a fault") }
		token, _ := LoadToken(false)
		r := httptest.NewRequest("POST", "http://127.0.0.1:8770/api/media?t="+token.Get(), strings.NewReader(`{"cmd": "play"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Beam-Token", token.Get())
		said, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		stderr := os.Stderr
		os.Stderr = said
		func() {
			defer func() {
				os.Stderr = stderr
				if p := recover(); p != http.ErrAbortHandler {
					t.Errorf("it ended by %v", p)
				}
			}()
			(&Server{Beam: b, Token: token}).handle(httptest.NewRecorder(), r)
		}()
		said.Close()
		if got, _ := os.ReadFile(said.Name()); !strings.HasPrefix(string(got), name+" web: error: a fault\n") {
			t.Errorf("run as %s: %.200q", name, got)
		}
	}
}

func TestAFaultInARequestIsLoggedWithoutIt(t *testing.T) {
	_, b := newFake(t)
	b.run1 = func([]string, time.Duration, string) (bool, string) { panic("a fault") }
	token, _ := LoadToken(false)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go (&Server{Beam: b, Token: token}).Serve(ctx, l)
	r, _ := http.NewRequest("POST", "http://"+l.Addr().String()+"/api/media?t="+token.Get(), strings.NewReader(`{"cmd": "play"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Beam-Token", token.Get())
	if a, err := (&http.Client{Transport: &http.Transport{}}).Do(r); err == nil {
		a.Body.Close()
		t.Errorf("answered %d", a.StatusCode)
	}
	log, _ := os.ReadFile(rimokonlog.Path())
	if !strings.Contains(string(log), "error in a request: a fault") || strings.Contains(string(log), token.Get()) {
		t.Errorf("the log: %s", log)
	}
	if a, err := http.Get("http://" + l.Addr().String() + "/icon.svg"); err != nil || a.StatusCode != 200 { // the others go on
		t.Error(a, err)
	} else {
		a.Body.Close()
	}
}

// A request reads the key once: one let in with the key there was gets that key back, never one
// that beam web --new-token put in its place meanwhile. Here the key changes at every read.
func TestARequestReadsTheKeyOnce(t *testing.T) {
	_, b := newFake(t)
	var reads atomic.Int32
	keyAt := func(n int32) string { return fmt.Sprintf("key-%d-of-more-than-20-characters", n) }
	s := &Server{Beam: b, keyNow: func() string { return keyAt(reads.Add(1)) }}
	for _, c := range []struct {
		method, target, how string
		code                int
		check               func(w *httptest.ResponseRecorder, sent string) string
	}{
		{"GET", "/manifest.webmanifest", "cookie", 200, func(w *httptest.ResponseRecorder, sent string) string {
			var m struct {
				StartURL string `json:"start_url"`
			}
			json.Unmarshal(w.Body.Bytes(), &m)
			return cmpStr(m.StartURL, "/?t="+sent)
		}},
		{"GET", "/?t=", "query", 303, func(w *httptest.ResponseRecorder, sent string) string {
			return cmpStr(strings.Split(w.Header().Get("Set-Cookie"), ";")[0], cookie+"="+sent)
		}},
		{"GET", "/", "cookie", 200, nil},
		{"GET", "/tvs", "extension", 200, nil},
		{"POST", "/api/key", "header", 200, nil},
	} {
		sent := keyAt(reads.Load() + 1) // the key as the request will find it
		target, body := c.target, io.Reader(nil)
		if c.how == "query" {
			target += sent
		}
		if c.method == "POST" {
			body = strings.NewReader(`{"key": "up"}`)
		}
		r := httptest.NewRequest(c.method, target, body)
		switch c.how {
		case "cookie":
			r.Header.Set("Cookie", cookie+"="+sent)
		case "header":
			r.Header.Set("X-Beam-Token", sent)
			r.Header.Set("Content-Type", "application/json")
		case "extension":
			r.Header.Set("X-Beam-Token", sent)
			r.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
		}
		w := httptest.NewRecorder()
		before := reads.Load()
		s.handle(w, r)
		if w.Code != c.code {
			t.Errorf("%s %s: %d %s", c.method, c.target, w.Code, w.Body)
		}
		if n := reads.Load() - before; n != 1 {
			t.Errorf("%s %s: the key was read %d times", c.method, c.target, n)
		}
		if c.check != nil {
			if why := c.check(w, sent); why != "" {
				t.Errorf("%s %s: %s", c.method, c.target, why)
			}
		}
	}
}

// /cast and /tvs take the link in the JSON body: one in the query string would end up in logs and
// the history, so a request with any query is refused, and runs nothing (#408).
func TestAQueryOnCastAndTVsIsRefused(t *testing.T) {
	_, b := newFake(t)
	var ran [][]string
	run := b.run1
	b.run1 = func(argv []string, d time.Duration, in string) (bool, string) {
		ran = append(ran, argv)
		return run(argv, d, in)
	}
	const key = "a-key-of-more-than-20-characters"
	s := &Server{Beam: b, keyNow: func() string { return key }}
	for _, c := range []struct{ method, path, from, query string }{
		{"GET", "/tvs", "extension", "?url=https%3A%2F%2Fexample.com%2Fv"},
		{"GET", "/tvs", "outside a browser", "?x"},
		{"POST", "/cast", "extension", "?url=https%3A%2F%2Fexample.com%2Fv"},
		{"POST", "/cast", "outside a browser", "?a=b"},
	} {
		for _, query := range []string{c.query, ""} {
			var body io.Reader
			if c.method == "POST" {
				body = strings.NewReader(`{"url": "https://example.com/v"}`)
			}
			r := httptest.NewRequest(c.method, c.path+query, body)
			r.Header.Set("X-Beam-Token", key)
			r.Header.Set("Content-Type", "application/json")
			if c.from == "extension" {
				r.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
			}
			ran = nil
			w := httptest.NewRecorder()
			s.handle(w, r)
			refused := w.Code == 400 && strings.Contains(w.Body.String(), "send the link in the JSON body, not in the address")
			if query != "" && (!refused || len(ran) > 0) {
				t.Errorf("%s %s%s from %s: %d %s, ran %q", c.method, c.path, query, c.from, w.Code, w.Body, ran)
			}
			if query == "" && (w.Code != 200 || len(ran) == 0) { // the same without one is let through
				t.Errorf("%s %s from %s: %d %s, ran %q", c.method, c.path, c.from, w.Code, w.Body, ran)
			}
		}
	}
}

func cmpStr(got, want string) string {
	if got != want {
		return fmt.Sprintf("%q, want %q", got, want)
	}
	return ""
}

// A key kept before, in a file and a folder that others could read, is made private.
func TestAnOldKeyIsMadePrivate(t *testing.T) {
	newFake(t)
	dir := config.StateDir()
	file := filepath.Join(dir, "web-token")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("an-old-key-of-24-characters\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o755)
	os.Chmod(file, 0o644)
	token, err := LoadToken(false)
	if err != nil || token.Get() != "an-old-key-of-24-characters" {
		t.Fatal(token, err)
	}
	for path, want := range map[string]os.FileMode{file: 0o600, dir: 0o700} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, st.Mode().Perm(), err, want)
		}
	}
}

// beam logs --bundle keeps the web's own paths, and no other.
func TestTheBundleKnowsTheRoutes(t *testing.T) {
	newFake(t)                 // (folders of its own: no TV's name to replace)
	t.Setenv("LOGNAME", "pat") // and a user's name that's no word in a path
	for _, path := range append([]string{"(a path)"}, slices.Collect(maps.Keys(routes))...) {
		line := "2026-12-11T10:00:02.000+0000 web INFO [1] POST " + path + " 200 in 0.01s from 10.0.0.9"
		got, err := rimokonlog.BundleLines(line+"\n", false)
		if err != nil || len(got) != 1 || !strings.Contains(got[0], " POST "+path+" 200 in 0.01s") {
			t.Errorf("%s: %q %v", path, got, err)
		}
	}
}

func TestPageError(t *testing.T) {
	for in, want := range map[string]string{
		`no quote`:                      `no quote`,
		`it isn't open`:                 `it isn't open`,
		`"a" and "b`:                    `"a" and "…`,
		`x is 'a b' at "c d" line 3`:    `x is 'a b' at "c d" line 3`,
		"SyntaxError: “a film":          "SyntaxError: “…",
		"‘a’ «b» “c”":                   "‘a’ «b» “c”",
		`'`:                             `'…`,
		`"it isn't" then 'the rest isn`: `"it isn't" then '…`,
	} {
		if got := pageError(in); got != want {
			t.Errorf("pageError(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParse(t *testing.T) {
	for in, want := range map[string]any{
		`{"a": 10000000000000000001, "b": 1.50}`: object{"a": json.Number("10000000000000000001"), "b": json.Number("1.50")},
		` [] `:                                   []any{}, `null`: nil,
	} {
		if got, ok := parse([]byte(in)); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("parse(%s) = %v %v", in, got, ok)
		}
	}
	for _, in := range []string{``, `{} {}`, `{}]`, `{`, "\"\xff\"", `{"a": 1,}`, strings.Repeat("[", 8000)} {
		if got, ok := parse([]byte(in)); ok {
			t.Errorf("parse(%.20q) = %v", in, got)
		}
	}
}

// The key is taken by the header's new name and by the one before; sent by both, the new one's
// is what counts.
func TestTheKeyByEitherHeader(t *testing.T) {
	_, b := newFake(t)
	token, err := LoadToken(false)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Beam: b, Token: token}
	for _, c := range []struct {
		now, before string
		want        bool
	}{{token.Get(), "", true}, {"", token.Get(), true}, {token.Get(), "wrong", true}, {"wrong", token.Get(), false}, {"", "", false}} {
		r := httptest.NewRequest("GET", "/tvs", nil)
		if c.now != "" {
			r.Header.Set("X-Rimokon-Token", c.now)
		}
		if c.before != "" {
			r.Header.Set("X-Beam-Token", c.before)
		}
		q := &request{Request: r, s: s}
		if got := q.authorized(); got != c.want {
			t.Errorf("new %t, old %t: %t, want %t", c.now == token.Get(), c.before == token.Get(), got, c.want)
		}
	}
}

func TestShowActionOnlyUsesTheDisplayedNameAndExactTV(t *testing.T) {
	f, b := newFake(t)
	defer b.Close()
	f.status = `{"tv":{"id":"living","backend":"lg"},"shows":[{"name":"movie","service":"Netflix","app_only":false},{"name":"bedtime","service":"Netflix","app_only":true}]}`
	f.apps = "[]"
	shown(t, b)
	launch := actions["show"]
	if launch == nil {
		t.Fatal("phone has no action for a saved show")
	}
	for _, body := range []object{{"tv": "den", "name": "movie"}, {"tv": "living", "name": "other"}, {"tv": "living", "name": "--help"}, {"tv": "living", "name": "https://netflix.com/title/123"}} {
		if got, err := launch(b, body); err == nil || got.ok {
			t.Fatalf("accepted %#v", body)
		}
	}
	got, err := launch(b, object{"tv": "living", "name": "movie"})
	if err != nil || !got.ok {
		t.Fatalf("show button: %+v %v", got, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var opened []string
	for _, cmd := range f.ran {
		if strings.Contains(cmd, " show ") {
			opened = append(opened, cmd)
		}
	}
	if !slices.Equal(opened, []string{"beam -t =living show movie"}) {
		t.Fatalf("sent %q", opened)
	}
	if !strings.Contains(string(page), `act("show",`) || !strings.Contains(string(page), `s.shows`) || strings.Contains(string(page), `a.app_only`) {
		t.Error("phone must launch the show by name without marking every app-only button")
	}
}

func TestShowTapDoesNotWaitForASlowTVStatus(t *testing.T) {
	f, b := newFake(t)
	defer b.Close()
	f.status = `{"tv":{"id":"living","backend":"lg"},"shows":[{"name":"فيلم_العائلة","service":"Netflix","app_only":false}]}`
	f.apps = "[]"
	shown(t, b)
	b.forgetStatus()
	var waited time.Duration
	b.run1 = func(argv []string, timeout time.Duration, input string) (bool, string) {
		if argv[len(argv)-1] == "--remote-controls" {
			start := time.Now()
			time.Sleep(time.Second)
			waited = time.Since(start)
		}
		return f.run(argv, timeout, input)
	}
	start := time.Now()
	got, err := actions["show"](b, object{"tv": "living", "name": "فيلم_العائلة"})
	if !got.ok || err != nil || waited != 0 {
		t.Fatalf("tap to command %s, including %s of unnecessary status, response %+v, %v", time.Since(start), waited, got, err)
	}
	t.Logf("tap to command on fake with a one-second status: %s", time.Since(start))
	b.forgetTV()
	if _, err := actions["show"](b, object{"tv": "living", "name": "فيلم_العائلة"}); err == nil {
		t.Error("used the old button after switching TV")
	}
}
