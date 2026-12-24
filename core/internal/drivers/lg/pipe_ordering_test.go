package lg

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

func pipeForeground(t *testing.T, p pointerPipe, app, grid string) {
	t.Helper()
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":"fg","payload":{"appId":%q}}`, app))
	want := fmt.Sprintf(`{"app": %q, "grid": %q}`, app, grid)
	select {
	case got := <-p.lines:
		if got != want {
			t.Fatalf("foreground app line %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("pipe didn't report %q", app)
	}
}

func holdGridGather(t *testing.T) {
	t.Helper()
	before := pipeGridGatherWait
	pipeGridGatherWait = time.Hour
	t.Cleanup(func() { pipeGridGatherWait = before })
}

func gridRequests(p pointerPipe) []string {
	var ids []string
	for _, raw := range p.ssapServer.Messages() {
		var req struct{ ID, URI string }
		if json.Unmarshal([]byte(raw), &req) == nil && strings.HasSuffix(req.URI, "/executeOneShot") {
			ids = append(ids, req.ID)
		}
	}
	return ids
}

func TestPipeDropsGatheredGridWhenForegroundChanges(t *testing.T) {
	for _, returnToOriginal := range []bool{false, true} {
		t.Run(fmt.Sprint("return=", returnToOriginal), func(t *testing.T) {
			holdGridGather(t)
			noPeriodicPointerPing(t, time.Hour)
			pointer, _ := pointerPeer(t)
			p := pipeWithPointer(t, pointer)
			// An outstanding IME request is an exact barrier between gathering
			// and grid typing. Hold it until the new foreground is observed.
			fmt.Fprintln(p.input, "text pending")
			ids := pipeRequests(t, p, "insertText")
			pipeForeground(t, p, "cdp-30", "Plex")
			// Separate writes to the pipe imply the reader delivered each of
			// the preceding two lines through the unbuffered lines channel.
			// Receiving the second line proves the first selected the grid.
			for _, line := range []string{"text x", "text y", "key RIGHT"} {
				fmt.Fprintln(p.input, line)
			}
			pipeForeground(t, p, "amazon", "Prime Video")
			if returnToOriginal {
				pipeForeground(t, p, "cdp-30", "Plex")
			}
			p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[0]))
			waitUntil(t, "the next key or an unintended grid request", func() bool {
				return len(pointer.Messages()) > 0 || len(gridRequests(p)) > 0
			})
			if len(gridRequests(p)) != 0 {
				p.cancel()
				p.tv.ws.Abort()
				t.Fatal("a batch dispatched on the old app began grid typing")
			}
			if got := pointer.Messages(); !slices.Equal(got, []string{"type:button\nname:RIGHT\n\n"}) {
				t.Fatalf("pointer after discarded grid batch: %q", got)
			}
			finishPipeInput(t, p)
		})
	}
}

func TestPipeDoesNotRetryGridAfterForegroundChanges(t *testing.T) {
	holdGridGather(t)
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text x\nkey RIGHT")
	waitUntil(t, "the first grid screenshot", func() bool { return len(gridRequests(p)) == 1 })
	id := gridRequests(p)[0]
	pipeForeground(t, p, "amazon", "Prime Video")
	// Refuse the already-started screenshot only once the app change has
	// been delivered. Previously its error led to a retry using stale app.
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{}}`, id))
	waitUntil(t, "the next key or a stale retry", func() bool {
		return len(pointer.Messages()) > 0 || len(gridRequests(p)) > 1
	})
	if len(gridRequests(p)) != 1 {
		p.cancel()
		p.tv.ws.Abort()
		t.Fatal("the grid retried after the app changed")
	}
	if got := pointer.Messages(); !slices.Equal(got, []string{"type:button\nname:RIGHT\n\n"}) {
		t.Fatalf("pointer after interrupted grid: %q", got)
	}
	finishPipeInput(t, p)
}

func seekFixture(q urlopen.Form) *pipeState {
	p := &pipeState{out: bufio.NewWriter(&bytes.Buffer{}), lookupTitle: func(string) (string, string) { return "fixture title", "fixture channel" }}
	link := &youtubeLink{q: q}
	p.yt.link, p.yt.stopTick, p.yt.id, p.yt.rate = link, make(chan struct{}), "fixture-video", 1
	p.ytEvent(link, "nowPlaying", obj("videoId", p.yt.id, "state", "2", "currentTime", "20", "duration", "100"))
	return p
}

func seekSession() urlopen.Form {
	return urlopen.Form{"SID", "fixture-session", "gsessionid", "fixture-gs"}
}

func TestPipeCoalescesUnstartedSeeks(t *testing.T) {
	lounge := &fakeLounge{}
	serveLounge(t, lounge)
	p := seekFixture(seekSession())
	first := p.seekWork("10")
	second := p.seekWork("50")
	if first == nil {
		t.Fatal("first seek has no work")
	}
	// Deliberately schedule later work first if there is a second sender.
	// This is the ordering old independent goroutines permitted, without
	// relying on the scheduler to choose the unlucky order.
	if second != nil {
		second()
	}
	first()
	var targets []string
	for _, got := range lounge.sends() {
		targets = append(targets, got.newTime)
	}
	if !slices.Equal(targets, []string{"50"}) {
		t.Errorf("seek arrival order %v, want latest target only", targets)
	}
}

func TestPipeReconcilesSeekWithoutSession(t *testing.T) {
	p := seekFixture(nil)
	at := p.yt.at
	work := p.seekWork("70")
	if work == nil {
		t.Fatal("seek didn't update playbar")
	}
	if p.yt.position != 70 || p.yt.reported {
		t.Fatal("seek was not optimistic")
	}
	work() // the real link can have lost its Lounge session
	if p.yt.position != 20 || !p.yt.reported || !p.yt.at.Equal(at) || !strings.Contains(p.saidPlaying, `"position": 20`) {
		t.Errorf("unsent seek left playbar at %g (reported=%t), want last confirmed 20", p.yt.position, p.yt.reported)
	}
}

// A local Lounge endpoint whose request arrivals and responses the test gates.
// The server records actual HTTP form targets, with no real YouTube connection.
func seekLounge(t *testing.T, answer func(string) int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bc/bind" || r.Method != "POST" || r.ParseForm() != nil || r.PostForm.Get("req0__sc") != "seekTo" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(answer(r.PostForm.Get("req0_newTime")))
	}))
	t.Cleanup(srv.Close)
	old := youtube.Lounge
	youtube.Lounge = srv.URL
	t.Cleanup(func() { youtube.Lounge = old })
}

func waitTarget(t *testing.T, targets <-chan string, want string) {
	t.Helper()
	select {
	case got := <-targets:
		if got != want {
			t.Fatalf("seek arrived at %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("seek %q didn't arrive", want)
	}
}

func waitSeekWorker(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("seek worker didn't finish")
	}
}

func TestPipeSerializesSeekAndPreservesNewerOptimisticPosition(t *testing.T) {
	targets := make(chan string, 8)
	firstRelease, lastRelease := make(chan struct{}), make(chan struct{})
	var done chan struct{}
	// Always release the HTTP handlers and join the sender before restoring
	// the production Lounge URL, even on a failed assertion.
	defer func() {
		if firstRelease != nil {
			close(firstRelease)
		}
		if lastRelease != nil {
			close(lastRelease)
		}
		if done != nil {
			waitSeekWorker(t, done)
		}
	}()
	firstGate, lastGate := firstRelease, lastRelease
	seekLounge(t, func(target string) int {
		targets <- target
		if target == "10" {
			<-firstGate
			return http.StatusServiceUnavailable
		}
		<-lastGate
		return http.StatusOK
	})
	p := seekFixture(seekSession())
	work := p.seekWork("10")
	if work == nil {
		t.Fatal("first seek has no work")
	}
	done = make(chan struct{})
	go func() { defer close(done); work() }()
	waitTarget(t, targets, "10")
	second, third := p.seekWork("50"), p.seekWork("70")
	if second != nil || third != nil {
		close(firstRelease)
		firstRelease = nil
		close(lastRelease)
		lastRelease = nil
		waitSeekWorker(t, done)
		t.Fatal("a newer seek created a concurrent sender")
	}
	close(firstRelease)
	firstRelease = nil
	waitTarget(t, targets, "70")
	p.mu.Lock()
	position, reported := p.yt.position, p.yt.reported
	p.mu.Unlock()
	if position != 70 || reported {
		t.Errorf("failed older seek replaced newer optimistic position: %g, reported=%t", position, reported)
	}
	close(lastRelease)
	lastRelease = nil
	waitSeekWorker(t, done)
	select {
	case got := <-targets:
		t.Errorf("unexpected extra seek %q", got)
	default:
	}
}

func TestPipeFailedSeekDoesNotUndoFreshTVReport(t *testing.T) {
	targets := make(chan string, 1)
	release := make(chan struct{})
	var done chan struct{}
	defer func() {
		if release != nil {
			close(release)
		}
		if done != nil {
			waitSeekWorker(t, done)
		}
	}()
	gate := release
	seekLounge(t, func(target string) int { targets <- target; <-gate; return http.StatusServiceUnavailable })
	p := seekFixture(seekSession())
	work := p.seekWork("70")
	if work == nil {
		t.Fatal("seek has no work")
	}
	done = make(chan struct{})
	go func() { defer close(done); work() }()
	waitTarget(t, targets, "70")
	p.ytEvent(p.yt.link, "onStateChange", obj("state", "2", "currentTime", "33", "duration", "100"))
	close(release)
	release = nil
	waitSeekWorker(t, done)
	if p.yt.position != 33 || !p.yt.reported || !strings.Contains(p.saidPlaying, `"position": 33`) {
		t.Errorf("failed seek undid a fresh report: %g, reported=%t", p.yt.position, p.yt.reported)
	}
}

func TestPipeLatestRejectedSeekRestoresConfirmedRatherThanOptimistic(t *testing.T) {
	seekLounge(t, func(target string) int {
		if target == "10" {
			return http.StatusOK
		}
		return http.StatusServiceUnavailable
	})
	p := seekFixture(seekSession())
	first := p.seekWork("10")
	if first == nil {
		t.Fatal("first seek has no work")
	}
	first() // A successful send is not yet a confirmed TV report.
	if p.yt.position != 10 || p.yt.reported {
		t.Fatal("successful send did not preserve its optimistic position")
	}
	second := p.seekWork("70")
	if second == nil {
		t.Fatal("new seek after completed sender has no work")
	}
	second()
	if p.yt.position != 20 || !p.yt.reported || !strings.Contains(p.saidPlaying, `"position": 20`) {
		t.Errorf("rejected latest seek left %g, reported=%t, want confirmed 20", p.yt.position, p.yt.reported)
	}
}

func TestPipeDiscardsQueuedSeekOnVideoChangeOrLinkGone(t *testing.T) {
	for _, stopLink := range []bool{false, true} {
		t.Run(fmt.Sprint("stop link=", stopLink), func(t *testing.T) {
			lounge := &fakeLounge{}
			serveLounge(t, lounge)
			p := seekFixture(seekSession())
			work := p.seekWork("70")
			if work == nil {
				t.Fatal("seek has no work")
			}
			if stopLink {
				p.yt.stopTick = make(chan struct{})
				p.mu.Lock()
				p.ytFollow(false)
				p.mu.Unlock()
			} else {
				p.ytEvent(p.yt.link, "nowPlaying", obj("videoId", "next-video", "state", "2", "currentTime", "3", "duration", "50"))
				waitUntil(t, "the local title lookup", func() bool {
					p.mu.Lock()
					defer p.mu.Unlock()
					return p.yt.title == "fixture title"
				})
			}
			work()
			if got := lounge.sends(); len(got) != 0 {
				t.Errorf("queued seek reached the old session: %+v", got)
			}
			if !stopLink && (p.yt.position != 3 || !p.yt.reported) {
				t.Errorf("old seek changed the new video: %g, reported=%t", p.yt.position, p.yt.reported)
			}
		})
	}
}

func TestPipeSeekCannotStartOnStoppedLoungeSession(t *testing.T) {
	lounge := &fakeLounge{}
	serveLounge(t, lounge)
	// The caller can stop a link while a sender waits for the session lock.
	// Its parameters have not necessarily been cleared by follow yet.
	link := &youtubeLink{q: seekSession()}
	link.stop()
	if link.send("seekTo", urlopen.Form{"newTime", "70"}) || len(lounge.sends()) != 0 {
		t.Fatal("stopped Lounge session accepted a seek")
	}
}

func TestPipeGridChangeDuringScreenshotSendsNoGridKey(t *testing.T) {
	holdGridGather(t)
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, "cdp-30", "Plex")
	// The stale screenshot is a valid Plex grid with its first letter selected.
	// If processed after the app switch, it would make gridType walk keys.
	oldGrid := &fakePlex{g: gridApp("cdp-30").layouts[0].g}
	png := oldGrid.draw()
	shots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	}))
	t.Cleanup(shots.Close)
	fmt.Fprintln(p.input, "text z\nkey HOME")
	waitUntil(t, "the old app's screenshot request", func() bool { return len(gridRequests(p)) == 1 })
	id := gridRequests(p)[0]
	pipeForeground(t, p, "amazon", "Prime Video")
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"imageUri":%q}}`, id, shots.URL+"/capture.png"))
	waitUntil(t, "the next pointer command", func() bool { return len(pointer.Messages()) > 0 })
	if got := pointer.Messages(); !slices.Equal(got, []string{"type:button\nname:HOME\n\n"}) {
		p.cancel()
		p.tv.ws.Abort()
		t.Fatalf("keys from the stale grid reached the pointer: %q", got)
	}
	finishPipeInput(t, p)
}

// A command has left the queue, but cannot start its HTTP POST because a
// previous Lounge operation owns the session lock. This also models a video
// event whose aid was received before that operation acquired the lock: the
// event callback runs without link.mu.
func holdSeekBeforeSend(t *testing.T, p *pipeState, target string) (release func(), done <-chan struct{}) {
	t.Helper()
	link := p.yt.link
	link.mu.Lock()
	var once sync.Once
	release = func() { once.Do(link.mu.Unlock) }
	work := p.seekWork(target)
	if work == nil {
		release()
		t.Fatal("seek has no work")
	}
	finished := make(chan struct{})
	go func() { defer close(finished); work() }()
	t.Cleanup(func() {
		release()
		waitSeekWorker(t, finished)
	})
	waitUntil(t, "seek dequeued while Lounge lock is held", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.yt.queuedSeek == nil && p.yt.seekRunning
	})
	return release, finished
}

func TestPipeSeekWaitingForLinkLockDoesNotReachChangedVideo(t *testing.T) {
	for _, returnToOriginal := range []bool{false, true} {
		t.Run(fmt.Sprint("return=", returnToOriginal), func(t *testing.T) {
			lounge := &fakeLounge{}
			serveLounge(t, lounge)
			p := seekFixture(seekSession())
			release, done := holdSeekBeforeSend(t, p, "70")
			newVideo := func(id, position string) {
				p.ytEvent(p.yt.link, "nowPlaying", obj("videoId", id, "state", "2", "currentTime", position, "duration", "100"))
				waitUntil(t, "local new-video title", func() bool {
					p.mu.Lock()
					defer p.mu.Unlock()
					return p.yt.title == "fixture title"
				})
			}
			newVideo("next-video", "3")
			want := 3.0
			if returnToOriginal {
				newVideo("fixture-video", "5")
				want = 5
			}
			release()
			waitSeekWorker(t, done)
			if count := len(lounge.sends()); count != 0 {
				t.Errorf("lock-waiting old seek made %d stale HTTP POSTs", count)
			}
			if p.yt.position != want || !p.yt.reported {
				t.Errorf("video changed while waiting: position=%g reported=%t, want %g confirmed", p.yt.position, p.yt.reported, want)
			}
		})
	}
}

func TestPipeSeekWaitingForLinkLockCoalescesNewerTarget(t *testing.T) {
	lounge := &fakeLounge{}
	serveLounge(t, lounge)
	p := seekFixture(seekSession())
	release, done := holdSeekBeforeSend(t, p, "10")
	if p.seekWork("50") != nil || p.seekWork("70") != nil {
		t.Fatal("newer seek started another sender")
	}
	release()
	waitSeekWorker(t, done)
	var targets []string
	for _, sent := range lounge.sends() {
		targets = append(targets, sent.newTime)
	}
	if !slices.Equal(targets, []string{"70"}) {
		t.Errorf("lock-waiting seek targets %v, want latest unsent target only", targets)
	}
}

func TestPipeSeekWaitingForLinkLockSurvivesFreshSameVideoReport(t *testing.T) {
	lounge := &fakeLounge{}
	serveLounge(t, lounge)
	p := seekFixture(seekSession())
	release, done := holdSeekBeforeSend(t, p, "70")
	p.ytEvent(p.yt.link, "onStateChange", obj("state", "2", "currentTime", "33", "duration", "100"))
	release()
	waitSeekWorker(t, done)
	got := lounge.sends()
	if len(got) != 1 || got[0].newTime != "70" {
		t.Error("same-video report suppressed a requested seek")
	}
	if p.yt.position != 33 || !p.yt.reported {
		t.Errorf("sending after a fresh report changed the position to %g, reported=%t", p.yt.position, p.yt.reported)
	}
}

// shotRequest is the id of a request for a screenshot, if text is one.
func shotRequest(text string) (id string, ok bool) {
	var req struct{ ID, URI string }
	ok = json.Unmarshal([]byte(text), &req) == nil && strings.HasSuffix(req.URI, "/executeOneShot")
	return req.ID, ok
}
