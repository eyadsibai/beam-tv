package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// tube is YouTube's lounge, with the app on each screen: what it plays, which its links are told.
type tube struct {
	mu      sync.Mutex
	screens map[string]*tubeScreen
	plays   func(screen, video string, at int) // called when one is told to play
}

type tubeScreen struct {
	video, state string
	at           int
	changed      chan struct{}
}

func newTube(t *testing.T) *tube {
	y := &tube{screens: map[string]*tubeScreen{}}
	srv := httptest.NewServer(y)
	old := youtube.Lounge
	youtube.Lounge = srv.URL
	t.Cleanup(func() { youtube.Lounge = old; srv.CloseClientConnections(); srv.Close() })
	return y
}

func (y *tube) screen(name string) *tubeScreen {
	if y.screens[name] == nil {
		y.screens[name] = &tubeScreen{changed: make(chan struct{})}
	}
	return y.screens[name]
}

// set has a screen play video from at, in the lounge's word for the state ("1" playing, "2" paused).
func (y *tube) set(name, video, state string, at int) {
	y.mu.Lock()
	defer y.mu.Unlock()
	s := y.screen(name)
	s.video, s.state, s.at = video, state, at
	close(s.changed)
	s.changed = make(chan struct{})
}

func (y *tube) is(name string) (video, state string, at int) {
	y.mu.Lock()
	defer y.mu.Unlock()
	s := y.screen(name)
	return s.video, s.state, s.at
}

func (y *tube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	q := r.URL.Query()
	piece := func(events ...any) {
		b, _ := json.Marshal(events)
		fmt.Fprintf(w, "%d\n%s\n", len(b), b)
	}
	now := func(s *tubeScreen) any {
		return []any{3, []any{"nowPlaying", map[string]any{"videoId": s.video, "state": s.state, "currentTime": strconv.Itoa(s.at), "duration": "600"}}}
	}
	if strings.HasSuffix(r.URL.Path, "get_lounge_token_batch") {
		fmt.Fprintf(w, `{"screens": [{"loungeToken": %q}]}`, r.PostForm.Get("screen_ids"))
		return
	}
	token := q.Get("loungeIdToken")
	if token == "" {
		token = r.Header.Get("X-YouTube-LoungeId-Token")
	}
	y.mu.Lock()
	s := y.screen(token)
	changed := s.changed
	switch command := r.Form.Get("req0__sc"); {
	case command == "setPlaylist":
		at, _ := strconv.Atoi(r.Form.Get("req0_currentTime"))
		video := r.Form.Get("req0_videoId")
		plays := y.plays
		y.mu.Unlock()
		y.set(token, video, "1", at)
		if plays != nil {
			plays(token, video, at)
		}
		return
	case command == "pause":
		video, at := s.video, s.at
		y.mu.Unlock()
		y.set(token, video, "2", at)
		return
	case q.Get("RID") == "rpc":
		if s.video != "" {
			piece(now(s))
		}
		y.mu.Unlock()
		w.(http.Flusher).Flush()
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
		y.mu.Lock()
		piece(now(s))
		y.mu.Unlock()
		w.(http.Flusher).Flush()
		select {
		case <-time.After(2100 * time.Millisecond): // a stream that ends at once is a link that's gone
		case <-r.Context().Done():
		}
		return
	}
	events := []any{[]any{0, []any{"c", "SID1", "", 8}}, []any{1, []any{"S", "GS1"}}}
	if s.video != "" {
		events = append(events, now(s))
	}
	y.mu.Unlock()
	piece(events...)
}

// moveIt is rimokon -t =from move =to, as moveApp does it.
func moveIt(t *testing.T, from, to string, off bool) (string, error) {
	t.Helper()
	var out, errs bytes.Buffer
	b := &beam{stdout: &out, stderr: &errs}
	said, err := b.moveApp(t.Context(), from, to, off)
	if out.Len()+errs.Len() != 0 {
		t.Errorf("said too much: %q, %q", out.String(), errs.String())
	}
	return said, err
}

const anLG = "youtube.leanback.v4"

// The video in an LG TV's YouTube app goes on at the same second on another LG, and on a Cast device;
// from there it comes back.
func TestMoveYouTube(t *testing.T) {
	y := newTube(t)
	living, bed := lgSim(t), lgSim(t)
	kitchen, err := castsim.Start(castsim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer kitchen.Close()
	sandbox(t, fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '%s'\n[tv.bed]\nkind = 'lg'\nhost = '%s'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '%s'\n",
		living.Host(), bed.Host(), kitchen.Host()))
	for _, name := range []string{"living", "bed"} {
		if code, _, errs, _ := runBeam(t, "-t", name, "tv", "status"); code != 0 {
			t.Fatalf("pair %s: %s", name, errs)
		}
	}
	// living plays a video, which DIAL gives a screen for
	const video = "dQw4w9WgXcQ"
	if code, _, errs, _ := runBeam(t, "-t", "living", "youtube", "https://youtu.be/"+video); code != 0 {
		t.Fatal(errs)
	}
	t.Setenv("LGTV_HOST", living.Host())
	if _, err := moveIt(t, "living", "bed", false); err == nil || !strings.Contains(err.Error(), "LGTV_HOST says another address than bed's") {
		t.Errorf("with living's address set for every LG TV: %v", err)
	}
	os.Unsetenv("LGTV_HOST")
	here := living.State().DIAL.Screen
	y.set(here, video, "1", 125)
	said, err := moveIt(t, "living", "bed", false)
	if err != nil || !strings.HasPrefix(said, "The YouTube video goes on at 2:0") || !strings.HasSuffix(said, " on bed. living is paused.") {
		t.Fatalf("%q, %v", said, err)
	}
	if v, state, at := y.is(bed.State().DIAL.Screen); v != video || state != "1" || at < 125 || at > 135 || bed.State().App != anLG {
		t.Errorf("bed: %s %s %d", v, state, at)
	}
	if _, state, _ := y.is(here); state != "2" {
		t.Error("living goes on", state)
	}
	// On to the Cast device: its app says what it plays over Google Cast, not over the lounge
	there := bed.State().DIAL.Screen
	y.plays = func(screen, video string, at int) {
		if screen != there && screen != here {
			if err := kitchen.Set(map[string]any{"playing": map[string]any{"url": video, "position": at, "in_app": true}}); err != nil {
				t.Error(err)
			}
		}
	}
	y.set(there, video, "1", 200)
	if said, err = moveIt(t, "bed", "kitchen", true); err != nil || !strings.HasPrefix(said, "The YouTube video goes on at 3:2") || !strings.HasSuffix(said, " on kitchen. bed is off.") || bed.State().Power != "off" {
		t.Fatalf("%q, %v, bed is %s", said, err, bed.State().Power)
	}
	if said, err = moveIt(t, "kitchen", "living", false); err != nil || !strings.HasSuffix(said, " on living. kitchen is paused.") {
		t.Fatalf("%q, %v; living is %s at %s, bed at %s", said, err, living.State().Power, living.Host(), bed.Host())
	}
	if v, state, at := y.is(living.State().DIAL.Screen); v != video || state != "1" || at < 200 || at > 215 {
		t.Errorf("living: %s %s %d", v, state, at)
	}
}

// room is an invented TV, which says and does what a test wants. Its log has what it was told.
type room struct {
	device.Config
	*roomState
}

type roomState struct {
	log     []string
	app     string           // on its screen
	name    string           // and what it calls that
	videos  []device.Playing // what its YouTube app says, a look at a time; the last goes on
	plays   *device.Playing  // what it says once it was given a video
	playErr error
	pause   error
	opens   func(*roomState, string) error
}

func (r room) Info() device.Info { return device.Info{Kind: r.Kind, Name: r.Name, Host: r.Host} }
func (r room) Connect(context.Context, device.PairMode) (device.Session, error) {
	return roomSession{Session: nil, roomState: r.roomState}, nil
}
func (r room) PlayYouTube(_ context.Context, link string, _ func(string)) error {
	r.log = append(r.log, "youtube "+link)
	if r.playErr == nil && r.plays != nil {
		r.videos = []device.Playing{*r.plays}
	}
	return r.playErr
}

// followedRoom is one whose YouTube app says what it plays.
type followedRoom struct{ room }

func (r followedRoom) FollowYouTube(context.Context) (device.YouTubeApp, error) {
	return roomApp{r.roomState}, nil
}

type roomApp struct{ *roomState }

func (a roomApp) Close() error { return nil }
func (a roomApp) Now(context.Context) (*device.Playing, error) {
	if len(a.videos) == 0 {
		return nil, nil
	}
	now := a.videos[0]
	if len(a.videos) > 1 {
		a.videos = a.videos[1:]
	}
	return &now, nil
}
func (a roomApp) Pause(context.Context) error {
	a.log = append(a.log, "pause")
	return a.pause
}

type roomSession struct {
	device.Session
	*roomState
}

func (roomSession) Close() error { return nil }
func (roomSession) Status(context.Context) (device.Status, error) {
	return device.Status{Power: "Active", Answered: device.Answered{Power: true}}, nil
}
func (s roomSession) Foreground(context.Context) (device.App, error) {
	return device.App{ID: s.app, Name: s.name}, nil
}
func (s roomSession) Media(_ context.Context, action string) error {
	s.log = append(s.log, action)
	return s.pause
}
func (s roomSession) Power(context.Context, bool) error {
	s.log = append(s.log, "off")
	return nil
}
func (s roomSession) Resolve(_ context.Context, words []string) (device.App, error) {
	return device.App{ID: words[0]}, nil
}
func (s roomSession) Launch(_ context.Context, a device.App, _ device.Params) error {
	s.log = append(s.log, "open "+a.ID)
	if s.opens != nil {
		return s.opens(s.roomState, a.ID)
	}
	s.app = a.ID
	return nil
}

// rooms are two TVs of invented kinds, with what's known of each kind.
func rooms(t *testing.T, a, b device.Kind, from, to *roomState, mute bool) {
	t.Helper()
	moveOpens, moveLook = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { moveOpens, moveLook = 25*time.Second, time.Second })
	name := func(k device.Kind, s *roomState, silent bool) string {
		kind := fmt.Sprintf("room-%d", screenDriverNumber.Add(1))
		k.New = func(c device.Config) device.Driver {
			if silent {
				return room{c, s}
			}
			return followedRoom{room{c, s}}
		}
		device.Register(kind, k)
		return kind
	}
	sandbox(t, fmt.Sprintf("[tv.living]\nkind = '%s'\nhost = '127.0.0.8'\n[tv.bed]\nkind = '%s'\nhost = '127.0.0.9'\n", name(a, from, false), name(b, to, mute)))
}

// The first TV is left alone unless the second says that it plays the same video, from about there.
func TestMoveYouTubeNeedsProof(t *testing.T) {
	const video = "dQw4w9WgXcQ"
	playing := func(id, state string, at int) device.Playing {
		return device.Playing{App: "YouTube", ID: id, State: state, Position: time.Duration(at) * time.Second}
	}
	is := func(p device.Playing) *device.Playing { return &p }
	here := playing(video, "playing", 90)
	for _, c := range []struct {
		name     string
		from, to roomState
		mute     bool // bed can't say what it plays
		off      bool
		want     string
		log      []string // what living was told
		opened   bool
	}{
		{"moved", roomState{videos: []device.Playing{here}}, roomState{plays: is(here)}, false, false, "The YouTube video goes on at 1:30 on bed. living is paused.", []string{"pause"}, true},
		{"after an ad there", roomState{videos: []device.Playing{here}}, roomState{plays: is(playing(video, "ad", 3))}, false, true, "The YouTube video goes on at 1:30 on bed. living is off.", []string{"pause", "off"}, true},
		{"paused before", roomState{videos: []device.Playing{playing(video, "paused", 90)}}, roomState{plays: is(here)}, false, false, "The YouTube video goes on at 1:30 on bed. living is paused.", nil, true},
		{"from its start there", roomState{videos: []device.Playing{here}}, roomState{plays: is(playing(video, "playing", 2))}, false, true, "couldn't confirm that it plays there from 1:30", nil, true},
		{"another video there", roomState{videos: []device.Playing{here}}, roomState{plays: is(playing("another-one", "playing", 90))}, false, false, "couldn't confirm", nil, true},
		{"it can't say", roomState{videos: []device.Playing{here}}, roomState{}, true, true, "couldn't confirm", nil, true},
		{"it won't", roomState{videos: []device.Playing{here}}, roomState{playErr: errors.New("no account")}, false, false, "bed didn't take the video, and living goes on: no account", nil, true},
		{"bed is in use", roomState{videos: []device.Playing{here}}, roomState{videos: []device.Playing{here}}, false, false, "bed already plays something", nil, false},
		{"nothing plays", roomState{}, roomState{plays: is(here)}, false, false, "no YouTube video plays on living", nil, false},
		{"an ad here", roomState{videos: []device.Playing{playing(video, "ad", 3)}}, roomState{plays: is(here)}, false, false, "an ad plays on living", nil, false},
		{"living goes on to another", roomState{videos: []device.Playing{here, here, playing("another-one", "playing", 0)}}, roomState{plays: is(here)}, false, true, "living was left alone, as it went on to something else", nil, true},
		{"it won't pause", roomState{videos: []device.Playing{here}, pause: errors.New("refused")}, roomState{plays: is(here)}, false, false, "But living may go on, as it didn't pause: refused", []string{"pause"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rooms(t, device.Kind{Remote: true, YouTube: true}, device.Kind{YouTube: true}, &c.from, &c.to, c.mute)
			said, err := moveIt(t, "living", "bed", c.off)
			if err != nil {
				said = err.Error()
			}
			if !strings.Contains(said, c.want) || (err == nil) != strings.HasPrefix(said, "The YouTube video goes on at 1:30 on bed. living is ") {
				t.Errorf("%q, %v", said, err)
			}
			if !slices.Equal(c.from.log, c.log) {
				t.Errorf("living was told %q, want %q", c.from.log, c.log)
			}
			if want := []string{"youtube https://www.youtube.com/watch?t=90&v=" + video}; c.opened && !slices.Equal(c.to.log, want) || !c.opened && c.to.log != nil {
				t.Errorf("bed was told %q", c.to.log)
			}
		})
	}
}

// Nor for an app that the second TV doesn't say is on its screen.
func TestMoveAppNeedsProof(t *testing.T) {
	const pkg = "netflix"
	says := device.Kind{Remote: true, OpensApps: true, SaysApp: true, AppID: regexp.MustCompile(`^[a-z.]+$`)}
	quiet := says
	quiet.SaysApp = false
	for _, c := range []struct {
		name     string
		from, to roomState
		bed      device.Kind
		want     string
		log      []string
	}{
		{"moved", roomState{app: pkg}, roomState{app: "launcher"}, says, "Netflix is open on bed. Find the show in its own list of what to continue watching. living is paused.", []string{"pause"}},
		{"the store opens", roomState{app: pkg}, roomState{opens: func(r *roomState, _ string) error { r.app = "com.android.vending"; return nil }}, says, "bed was asked to open Netflix but didn't say that it's on its screen, so living was left as it is", nil},
		{"bed can't say", roomState{app: pkg}, roomState{}, quiet, "didn't say that it's on its screen", nil},
		{"bed refuses", roomState{app: pkg}, roomState{opens: func(*roomState, string) error { return errors.New("not now") }}, says, "bed didn't open Netflix, and living goes on: ", nil},
		{"bed opens no apps", roomState{app: pkg}, roomState{}, device.Kind{}, "Rimokon can't open apps on bed", nil},
		{"it can't pause", roomState{app: pkg, pause: errors.New("refused")}, roomState{}, says, "living may go on, as it didn't pause: refused", []string{"pause"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rooms(t, says, c.bed, &c.from, &c.to, true)
			said, err := moveIt(t, "living", "bed", false)
			if err != nil {
				said = err.Error()
			}
			if !strings.Contains(said, c.want) || (err == nil) != (c.name == "moved") || !slices.Equal(c.from.log, c.log) {
				t.Errorf("%q, %v; living was told %q", said, err, c.from.log)
			}
		})
	}
}

// What a TV says is on its screen can be anything. It's opened on another TV only as the ID of an app,
// never as a link, and nothing it says reaches the terminal as it is.
func TestMoveDoesntTrustWhatATVSays(t *testing.T) {
	box := func(host, mac string) *atvremote.Sim {
		t.Helper()
		s, err := atvremote.Start(atvremote.Options{Host: host, MAC: mac})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	living, bed, lg, other := box("127.0.0.31", "02:00:00:00:00:31"), box("127.0.0.32", "02:00:00:00:00:32"), lgSim(t), lgSim(t)
	conf := "default = 'living'\n"
	for name, s := range map[string]*atvremote.Sim{"living": living, "bed": bed} {
		conf += fmt.Sprintf("[tv.%s]\nkind = 'androidtv'\nhost = '%s'\napi_port = %d\npair_port = %d\n", name, s.Host(), s.APIPort(), s.PairPort())
	}
	for name, s := range map[string]*lgsim.Sim{"den": lg, "attic": other} {
		conf += fmt.Sprintf("[tv.%s]\nkind = 'lg'\nhost = '%s'\n", name, s.Host())
	}
	sandbox(t, conf)
	for name, s := range map[string]*atvremote.Sim{"living": living, "bed": bed} {
		drv, err := device.Open(device.Config{Name: name, Kind: "androidtv", Host: s.Host(),
			Fields: map[string]string{"api_port": strconv.Itoa(s.APIPort()), "pair_port": strconv.Itoa(s.PairPort())}})
		if err != nil {
			t.Fatal(err)
		}
		in, typed := io.Pipe()
		defer in.Close()
		if _, err := drv.(device.CodePairer).PairWithCode(t.Context(), "", in, codeTyper{s, typed}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"den", "attic"} {
		if code, _, errs, _ := runBeam(t, "-t", name, "tv", "status"); code != 0 {
			t.Fatalf("pair %s: %s", name, errs)
		}
	}
	moveOpens, moveLook = 100*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { moveOpens, moveLook = 25*time.Second, time.Second })
	appOn := func(app string) {
		raw, _ := json.Marshal(app)
		if err := living.Set(map[string]json.RawMessage{"app": raw}); err != nil {
			t.Fatal(err)
		}
		if err := lg.Set(map[string]any{"app": app}); err != nil {
			t.Fatal(err)
		}
	}
	for _, app := range []string{"https://example.com/x", "market://details?id=com.example.app", "intent:#Intent;component=a/.b;end", "tel:123",
		"com.example.app&url=https://example.com", "com.example.app\x1b]0;x\x07", "com.example.app\nliving is paused.", "\x1b[2J", "../x", "com.example.app/.Main", "--params"} {
		appOn(app)
		for from, to := range map[string]string{"living": "bed", "den": "attic"} {
			said, err := moveIt(t, from, to, false)
			if err == nil || !strings.Contains(err.Error(), "isn't an app's ID") {
				t.Errorf("%q on %s: %q, %v", app, from, said, err)
			}
			if err != nil && strings.IndexFunc(err.Error(), unicode.IsControl) >= 0 {
				t.Errorf("%q on %s is said as it is: %q", app, from, err)
			}
		}
		if got := bed.State().Launches; len(got) > 0 {
			t.Fatalf("%q: bed was told to open %q", app, got)
		}
		if got := other.State().Launches; len(got) > 0 {
			t.Fatalf("%q: attic was told to open %q", app, got)
		}
	}
	// An app that Rimokon doesn't know is opened by its ID
	appOn("com.example.app")
	if said, err := moveIt(t, "living", "bed", false); err != nil || !strings.Contains(said, "is open on bed") {
		t.Errorf("%q, %v", said, err)
	}
	if got := bed.State().Launches; !slices.Equal(got, []string{"market://launch?id=com.example.app"}) {
		t.Errorf("bed was told to open %q", got)
	}
	// What the second TV says that it plays, and why it doesn't open one
	esc := "\x1b[2J\nliving is paused."
	from, to := roomState{app: "netflix"}, roomState{videos: []device.Playing{{App: "Player" + esc, State: "playing"}}}
	says := device.Kind{Remote: true, OpensApps: true, SaysApp: false, AppID: regexp.MustCompile(`^[a-z.]+$`)}
	first := says
	first.SaysApp = true
	rooms(t, first, says, &from, &to, false)
	_, playing := moveIt(t, "living", "bed", false)
	to = roomState{opens: func(*roomState, string) error { return errors.New("no" + esc) }}
	_, refused := moveIt(t, "living", "bed", false)
	from.app, from.name = "tvinput.x", "Input"+esc
	_, input := moveIt(t, "living", "bed", false)
	for want, err := range map[string]error{"already plays something": playing, "didn't open": refused, "which can't be moved": input} {
		if err == nil || !strings.Contains(err.Error(), want) || strings.IndexFunc(err.Error(), unicode.IsControl) >= 0 {
			t.Errorf("%s: %q", want, err)
		}
	}
}

// codeTyper types the code that the TV shows, when it's asked for.
type codeTyper struct {
	tv *atvremote.Sim
	w  io.Writer
}

func (c codeTyper) Write(b []byte) (int, error) {
	if string(b) == "code: " {
		code := c.tv.State().Code
		go io.WriteString(c.w, code+"\n")
	}
	return len(b), nil
}
