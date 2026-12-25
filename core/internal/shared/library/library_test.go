package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/places"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

const secret = "tok-3f9a1c0d5e7b4a2f"

func TestMain(m *testing.M) { // a scratch home: never the user's libraries
	dir, err := os.MkdirTemp("", "beam-library-")
	if err != nil {
		panic(err)
	}
	for k, v := range map[string]string{"HOME": "", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache"} {
		os.Setenv(k, filepath.Join(dir, v))
	}
	for _, k := range []string{"http_proxy", "https_proxy", "all_proxy"} {
		os.Unsetenv(k)
		os.Unsetenv(strings.ToUpper(k))
	}
	os.Setenv("BEAM_NO_DISCOVERY", "1")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// home sets up libraries in a home of the test's own, each with the token secret.
func home(t *testing.T, libs ...Library) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	for _, l := range libs {
		if err := l.SaveToken(secret, false); err != nil {
			t.Fatal(err)
		}
		if _, err := config.SaveLibrary(l.Name, l.Setting()); err != nil {
			t.Fatal(err)
		}
	}
}

// serve is a server on loopback; seen gives what it was asked so far.
func serve(t *testing.T, answer http.HandlerFunc) (url string, seen func() []*http.Request) {
	t.Helper()
	var mu sync.Mutex
	var asked []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r)
		mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []*http.Request { mu.Lock(); defer mu.Unlock(); return asked }
}

func hasSecret(r *http.Request) bool {
	return strings.Contains(fmt.Sprint(r.Header, r.URL), secret)
}

// ---------- the corpus (tests/library_corpus.json), which library.py was held to as well ----------

type corpus struct {
	URL, Token string
	Items      []struct {
		Name, Server, Label string
		Error, Log          string
		Item                json.RawMessage
		Playable            any
	}
	SameOrigin []struct {
		From, To string
		Same     bool
	} `json:"same_origin"`
	WithoutSecretParams []struct{ In, Out string } `json:"without_secret_params"`
	SameServer          []struct {
		URL, Server, Recorded, Identity string
		Same                            bool
	} `json:"same_server"`
}

func readCorpus(t *testing.T) (c corpus) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "library_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Items) < 30 || len(c.SameOrigin) < 15 || len(c.WithoutSecretParams) < 8 || len(c.SameServer) < 6 {
		t.Fatal("the corpus is short: were its keys renamed?")
	}
	return c
}

func headersOf(h http.Header) map[string]any {
	m := map[string]any{}
	for k := range h {
		m[k] = strings.ReplaceAll(h.Get(k), DeviceID(), "DEVICE")
	}
	return m
}

// asPython is a Playable as library.py gave it, through JSON: the corpus's form.
func asPython(t *testing.T, p *Playable) any {
	orNil := func(v any) any {
		if reflect.ValueOf(v).IsZero() {
			return nil
		}
		return v
	}
	m := map[string]any{"title": p.Title, "duration": p.Duration, "position": p.Position, "tv_url": p.TVURL, "url": p.URL,
		"headers": headersOf(p.Headers), "mime": p.MIME, "info": nil, "subs": nil}
	if p.Info != nil {
		var streams []any
		for _, s := range p.Info.Streams {
			st := map[string]any{"index": s.Index, "codec_type": s.Type, "codec_name": s.Codec}
			if s.Type == "video" {
				st["pix_fmt"], st["width"], st["height"], st["fps"] = s.PixFmt, orNil(s.Width), orNil(s.Height), orNil(s.FPS)
			}
			streams = append(streams, st)
		}
		m["info"] = map[string]any{"format": map[string]any{"format_name": p.Info.Format}, "streams": streams}
	}
	if s := p.Subtitles; s != nil {
		m["subs"] = map[string]any{"url": s.URL, "headers": headersOf(s.Headers), "format": s.Format}
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	json.Unmarshal(data, &v)
	return v
}

func TestCorpusItems(t *testing.T) {
	c := readCorpus(t)
	for _, k := range c.Items {
		t.Run(k.Server+"/"+k.Name, func(t *testing.T) {
			v, err := py.Load(k.Item)
			if err != nil {
				t.Fatal(err)
			}
			s := Library{Name: "films", Kind: k.Server, URL: c.URL, User: "u1"}.With(c.Token)
			if got := s.api.row(s, py.AsObject(v)).Label(); got != discover.Clean(k.Label) { // no space before a year alone
				t.Errorf("label %q, want %q", got, k.Label)
			}
			p, err := s.api.play(s, "x", py.AsObject(v))
			if k.Error != "" {
				if err == nil || err.Error() != k.Error || LogText(err) != k.Log {
					t.Errorf("error %v, want %q (%q in the log)", err, k.Error, k.Log)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := asPython(t, p); !reflect.DeepEqual(got, k.Playable) {
				t.Errorf("got  %v\nwant %v", got, k.Playable)
			}
		})
	}
}

func TestCorpusRules(t *testing.T) {
	c := readCorpus(t)
	for _, k := range c.SameOrigin {
		if got := SameOrigin(k.From, k.To); got != k.Same {
			t.Errorf("SameOrigin(%s, %s) = %v", k.From, k.To, got)
		}
	}
	for _, k := range c.WithoutSecretParams {
		if got := WithoutSecretParams(k.In); got != k.Out {
			t.Errorf("WithoutSecretParams(%s) = %s, want %s", k.In, got, k.Out)
		}
	}
	for _, k := range c.SameServer {
		l := Library{URL: k.URL, Server: k.Server}
		if l.Identity() != k.Identity || l.SameServer(k.Recorded) != k.Same {
			t.Errorf("%+v: identity %s, same %v", k, l.Identity(), l.SameServer(k.Recorded))
		}
	}
}

// ---------- the token ----------

// Once a redirect leaves the server, the token stays behind, and doesn't come back on the way
// home: the server it left to chose where that is.
func TestRedirectsLeaveTheTokenBehind(t *testing.T) {
	var home string
	away, awaySeen := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/back":
			http.Redirect(w, r, home+"/landed", http.StatusFound)
			return
		case "/within":
			http.Redirect(w, r, "/landed", http.StatusFound)
			return
		}
		io.WriteString(w, "{}")
	})
	home, homeSeen := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, away+"/landed?ApiKey="+secret+"&a=1", http.StatusFound)
		case "/round":
			http.Redirect(w, r, away+"/back", http.StatusTemporaryRedirect)
		case "/within":
			http.Redirect(w, r, away+"/within", http.StatusFound)
		case "/here":
			http.Redirect(w, r, "/landed", http.StatusMovedPermanently)
		}
	})
	headers := http.Header{"X-Plex-Token": {secret}, "Authorization": {"MediaBrowser Token=" + secret}, "Cookie": {"a=" + secret},
		"X-Emby-Token": {secret}, "X-Mediabrowser-Token": {secret}, "X-Plex-Product": {"Beam"}}
	for _, path := range []string{"/away", "/round", "/here", "/within"} {
		if _, err := fetch(context.Background(), home+path, headers, nil, timeout); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	for _, r := range awaySeen() {
		if hasSecret(r) {
			t.Errorf("another server was sent the token: %s %v", r.URL, r.Header)
		}
	}
	if got := awaySeen()[0].URL.String(); got != "/landed?a=1" {
		t.Errorf("the rest of the address went too: %s", got)
	}
	seen := homeSeen() // away, round, landed (from away), here, landed, within
	if len(seen) != 6 || hasSecret(seen[2]) || !hasSecret(seen[4]) {
		t.Errorf("home was asked %d times, with the token after the round trip: %v, after its own redirect: %v",
			len(seen), len(seen) > 2 && hasSecret(seen[2]), len(seen) > 4 && hasSecret(seen[4]))
	}
}

func TestAPasswordIsSentOnce(t *testing.T) {
	for _, code := range []int{307, 308} {
		url, seen := serve(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/again", code)
		})
		_, err := (Library{Kind: "jellyfin", URL: url}).SignIn(context.Background(), "alice", "pw-correct-horse")
		if want := fmt.Sprintf("%s answered HTTP %d", url, code); err == nil || err.Error() != want {
			t.Errorf("%v, want %s", err, want)
		}
		if len(seen()) != 1 {
			t.Errorf("HTTP %d: asked %d times", code, len(seen()))
		}
	}
}

func TestRedirectsEnd(t *testing.T) {
	url, seen := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/x", http.StatusFound) })
	_, err := fetch(context.Background(), url, nil, nil, timeout)
	if err == nil || err.Error() != url+" redirects in a loop" || len(seen()) != 11 {
		t.Errorf("%v after %d requests", err, len(seen()))
	}
}

// A redirect that can't be followed says so, and never says where to: that may have the token.
func TestRedirectsThatArentFollowed(t *testing.T) {
	for to, want := range map[string]string{
		"ftp://elsewhere.example/?ApiKey=" + secret:           "redirects to an address that isn't http or https",
		"file:///etc/passwd":                                  "redirects to an address that isn't http or https",
		"http://elsewhere.example/%zz?X-Plex-Token=" + secret: "redirects to something that isn't an address",
	} {
		url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
		})
		_, err := fetch(context.Background(), url, nil, nil, timeout)
		if err == nil || err.Error() != url+" "+want {
			t.Errorf("%s: %v", to, err)
		}
	}
}

// A certificate's names are the user's own: the log doesn't have them.
func TestACertificateThatIsntTrusted(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	_, err := fetch(context.Background(), srv.URL, nil, nil, timeout)
	if err == nil || !strings.HasPrefix(err.Error(), "can't reach "+srv.URL+" (") || LogText(err) != "can't reach the server (why is on stderr)" {
		t.Errorf("%v (%s in the log)", err, LogText(err))
	}
}

// What an error, a log line or a stray print says never has the token, whatever went wrong.
func TestNothingSaysTheToken(t *testing.T) {
	broken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer broken.Close()
	go func() {
		for {
			c, err := broken.Accept()
			if err != nil {
				return
			}
			c.Read(make([]byte, 4096)) // asked first: Go's client takes words before that for another thing
			io.WriteString(c, "not http "+secret+"\r\n\r\n")
			c.Close()
		}
	}()
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()
	status, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, secret, 500) })
	slow, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	where := "http://" + broken.Addr().String()
	for _, k := range []struct {
		at, want string
		wait     time.Duration // short for the slow server alone: a busy computer takes a while to say no too
	}{
		{where, where + " sent a broken reply (BadStatusLine)", timeout},
		{"http://" + gone.Addr().String(), "can't reach http://" + gone.Addr().String() + " (Connection refused)", timeout},
		{status, status + " answered HTTP 500", timeout},
		{slow, slow + " didn't answer within 0.2s", 200 * time.Millisecond},
		{"http://127.0.0.1:1\x7f", "", timeout},
	} {
		_, err := fetch(context.Background(), k.at+"/x?ApiKey="+secret, http.Header{"Authorization": {secret}}, nil, k.wait)
		if err == nil || k.want != "" && err.Error() != k.want || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: %v, want %s", k.at, err, k.want)
		}
	}
	s := Library{Name: "a", Kind: "jellyfin", URL: "http://h"}.With(secret)
	it := py.NewObject().Set("Id", "m1").Set("MediaSources", []any{py.NewObject().Set("Id", "s").Set("MediaStreams",
		[]any{py.NewObject().Set("Type", "Subtitle").Set("IsTextSubtitleStream", true)})})
	p, err := s.api.play(s, "m1", it)
	if err != nil || p.Subtitles == nil {
		t.Fatal(err, p)
	}
	asJSON, _ := json.Marshal([]any{p, *p, p.Subtitles})
	for _, said := range []string{fmt.Sprint(p, *p, p.Subtitles, s, *s), fmt.Sprintf("%+v %#v %+v %#v %+v", *p, *p, *p.Subtitles, *p.Subtitles, *s),
		string(asJSON), rimokonlog.Redact("refused " + secret)} {
		if strings.Contains(said, secret) {
			t.Errorf("says the token: %s", said)
		}
	}
}

func TestATooLongReplyIsRefused(t *testing.T) {
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 1<<20)
		for range sizeMax>>20 + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	if _, err := fetch(context.Background(), url, nil, nil, timeout); err == nil || err.Error() != url+" sent more than 64 MB" {
		t.Error(err)
	}
}

// A token is for the address it was saved with, and no other.
func TestATokenForAnotherAddress(t *testing.T) {
	l := Library{Name: "a", Kind: "plex", URL: "http://192.0.2.10:32400"}
	home(t, l)
	for _, url := range []string{"http://192.0.2.11:32400", "http://192.0.2.10:32401", "https://192.0.2.10:32400"} {
		other := Library{Name: "a", Kind: "plex", URL: url}
		if _, err := other.Open(); err == nil || other.Token() != "" {
			t.Errorf("%s has it: %v", url, err)
		}
	}
	if l.Token() != secret {
		t.Error("its own address hasn't")
	}
}

// A library that can't be saved, or removed, stays as it was: its token too.
func TestAChangeThatFailsLeavesTheTokenAsItWas(t *testing.T) {
	old := Library{Name: "a", Kind: "plex", URL: "http://h"}
	home(t, old)
	unlock, err := LockMutation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	// The separate configuration lock fails after the library lock has been obtained.
	path := filepath.Join(config.StateDir(), "settings.lock")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (Library{Name: "a", Kind: "plex", URL: "http://new"}).With("new-token").SaveHeld(false); err == nil {
		t.Error("saved")
	}
	if _, _, err := (Library{Name: "b", Kind: "plex", URL: "http://new"}).With("new-token").SaveHeld(false); err == nil {
		t.Error("saved")
	}
	if _, err := os.Stat(TokenFile("b")); err == nil {
		t.Error("the token of a library that wasn't set up is kept")
	}
	if err := old.ForgetHeld(); err == nil {
		t.Error("removed")
	}
	if old.Token() != secret {
		t.Error("the library lost its token")
	}
}

// ---------- what the caster asks ----------

func jellyfinServer(t *testing.T) (url string, seen func() []*http.Request) {
	ep := func(id string, n int) string {
		return fmt.Sprintf(`{"Id": %q, "Name": "Ep %d", "Type": "Episode", "SeriesName": "Show", "ParentIndexNumber": 1, "IndexNumber": %d, "SeasonId": "s1"}`, id, n, n)
	}
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case !strings.Contains(r.Header.Get("Authorization"), secret):
			w.WriteHeader(401)
		case r.URL.Path == "/subs":
			io.WriteString(w, "1\n00:00:01,000 --> 00:00:02,000\nHello\n")
		case r.URL.Path == "/empty":
			io.WriteString(w, " \n")
		case q.Get("Ids") == "m1":
			io.WriteString(w, `{"Items": [{"Id": "m1", "Name": "Film", "Type": "Movie", "ProductionYear": 2016}]}`)
		case q.Get("Ids") == "e2":
			io.WriteString(w, `{"Items": [`+ep("e2", 2)+`]}`)
		case q.Get("ParentId") == "s1":
			io.WriteString(w, `{"Items": [`+ep("e1", 1)+`,`+ep("e2", 2)+`,`+ep("e3", 3)+`]}`)
		default:
			io.WriteString(w, `{"Items": []}`)
		}
	})
}

func TestDescribe(t *testing.T) {
	url, _ := jellyfinServer(t)
	home(t, Library{Name: "jf", Kind: "jellyfin", URL: url})
	film, two, three := Titled{"library:jf:m1", "Film (2016)"}, Titled{"library:jf:e2", "Show · S1E2 · Ep 2"}, Titled{"library:jf:e3", "Show · S1E3 · Ep 3"}
	for _, k := range []struct {
		srcs   []string
		folder bool
		want   []Titled
	}{{[]string{"library:jf:e2", "m1"}, false, []Titled{two, film}}, {[]string{"jf:e2", "jf:m1"}, true, []Titled{two, three, film}}} {
		if got, err := Describe(context.Background(), k.srcs, k.folder); err != nil || !reflect.DeepEqual(got, k.want) {
			t.Errorf("%v: %v %v", k.srcs, got, err)
		}
	}
	_, err := Describe(context.Background(), []string{"jf:m1", "jf:none"}, false)
	if err == nil || err.Error() != "jf has no item none" || strings.Contains(LogText(err), "jf") {
		t.Errorf("%v (%s in the log)", err, LogText(err))
	}
	if p, err := Play(context.Background(), "jf:m1"); err != nil || p.Title != "Film (2016)" || p.URL != url+"/Videos/m1/stream?static=true" {
		t.Errorf("%+v %v", p, err)
	}
}

func TestParseSrc(t *testing.T) {
	one := Library{Name: "library", Kind: "plex", URL: "http://a"}
	two := Library{Name: "films", Kind: "plex", URL: "http://b"}
	home(t, one)
	for _, k := range []struct{ src, want string }{{"32", "library:library:32"}, {"library:32", "library:library:32"},
		{"library:library:32", "library:library:32"}, {"library:lib:a-b_C", "library:library:a-b_C"}} {
		if l, id, err := ParseSrc(k.src); err != nil || l.Src(id) != k.want {
			t.Errorf("%s: %s %v", k.src, l.Src(id), err)
		}
	}
	home(t, one, two)
	// With two, library: still names the one called library when no other name follows it, and
	// gives way to the name that does
	for _, k := range []struct{ src, want string }{{"library:32", "library:library:32"}, {"library:library:32", "library:library:32"},
		{"library:films:m1", "library:films:m1"}, {"films:m1", "library:films:m1"}} {
		if l, id, err := ParseSrc(k.src); err != nil || l.Src(id) != k.want {
			t.Errorf("%s with two libraries: %s %v", k.src, l.Src(id), err)
		}
	}
	for _, k := range []struct{ src, err string }{
		{"32", "which library? --library NAME (library, films)"},
		{"films:../x", "not a library item: 'films:../x' (see: rimokon library search)"},
		{"films:", "not a library item: 'films:' (see: rimokon library search)"},
		{"films:" + strings.Repeat("a", 65), "not a library item: 'films:" + strings.Repeat("a", 65) + "' (see: rimokon library search)"},
		{"tv:1", "no library called 'tv' (known: library, films)"}} {
		if _, _, err := ParseSrc(k.src); err == nil || err.Error() != k.err {
			t.Errorf("%s: %v, want %s", k.src, err, k.err)
		} else if strings.Contains(LogText(err), "films") {
			t.Errorf("the log would name a library: %s", LogText(err))
		}
	}
}

func TestFetchSubtitles(t *testing.T) {
	url, _ := jellyfinServer(t)
	dir := t.TempDir()
	h := jellyfinAuth(secret, "")
	for _, k := range []struct {
		sub  *Subtitles
		want string
	}{{nil, ""}, {&Subtitles{nil, url + "/subs", h, "srt"}, filepath.Join(dir, "library-subs.srt")},
		{&Subtitles{nil, url + "/subs", nil, "srt"}, ""}, {&Subtitles{nil, url + "/empty", h, "srt"}, ""}} {
		if got, err := FetchSubtitles(context.Background(), k.sub, dir); got != k.want || err != nil {
			t.Errorf("%v: %q %v", k.sub, got, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "library-subs.srt")); !strings.Contains(string(data), "Hello") {
		t.Errorf("saved %q", data)
	}
}

// ---------- replies that aren't as they should be ----------

// A field missing or of another type is as good as empty: no reply can stop Beam.
func TestOddReplies(t *testing.T) {
	odd := []string{"null", "5", `"x"`, "[]", "{}", "[null, 5, [], {}]", `[{"Id": 5, "ratingKey": 5}]`}
	for _, kind := range Kinds {
		for _, a := range odd {
			for _, wrap := range []string{"%s", `{"Items": %s}`, `{"MediaContainer": %s}`, `{"MediaContainer": {"Metadata": %s, "Hub": %[1]s, "Directory": %[1]s}}`,
				`{"MediaContainer": {"Metadata": [{"ratingKey": "1", "type": "episode", "parentRatingKey": "2", "Media": %s, "title": %[1]s, "year": %[1]s, "index": %[1]s, "thumb": %[1]s}]}}`,
				`{"Items": [{"Id": "1", "Type": "Episode", "SeasonId": "2", "MediaSources": %s, "Name": %[1]s, "ImageTags": %[1]s, "UserData": %[1]s, "RunTimeTicks": %[1]s, "DateCreated": %[1]s}]}`} {
				body := fmt.Sprintf(wrap, a)
				if strings.Contains(body, "%!(EXTRA") {
					t.Fatal(body)
				}
				url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
				home(t, Library{Name: "x", Kind: kind, URL: url})
				s, err := Library{Name: "x", Kind: kind, URL: url}.Open()
				if err != nil {
					t.Fatal(err)
				}
				ctx := context.Background()
				rows, _ := s.Search(ctx, "q", 5)
				more, _ := s.Recent(ctx, 5)
				for _, r := range append(rows, more...) {
					_, _ = r.Label(), py.Dumps(r.Object(), false)
				}
				s.Check(ctx, "alice")
				Describe(ctx, []string{"x:1"}, true)
				Play(ctx, "x:1")
				(Library{Kind: "jellyfin", URL: url}).SignIn(ctx, "a", "pw-correct-horse")
			}
		}
	}
}

// JSON of another shape than a media server's is an error, for everything Beam asks.
func TestRepliesOfAnotherShape(t *testing.T) {
	ctx := context.Background()
	for _, k := range []struct{ kind, body string }{
		{"jellyfin", "null"}, {"jellyfin", "[]"}, {"jellyfin", `"x"`}, {"jellyfin", `{"Items": {}}`}, {"jellyfin", `{"Items": [5]}`},
		{"jellyfin", `{"Items": [{"Id": "a"}, null]}`}, {"plex", "5"}, {"plex", "[]"}, {"plex", `{"Items": []}`},
		{"plex", `{"MediaContainer": []}`}, {"plex", `{"MediaContainer": {"Metadata": 5, "Hub": {}, "Directory": "x"}}`},
	} {
		url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, k.body) })
		l := Library{Name: "x", Kind: k.kind, URL: url}
		home(t, l)
		s := l.With(secret)
		want := url + " didn't answer like a media server (it sent something else); is the address right?"
		_, searched := s.Search(ctx, "q", 5)
		_, recent := s.Recent(ctx, 5)
		_, played := Play(ctx, "x:1")
		for what, err := range map[string]error{"search": searched, "recent": recent, "play": played} {
			if err == nil || err.Error() != want {
				t.Errorf("%s %s: %s: %v", k.kind, k.body, what, err)
			}
		}
	}
	for _, k := range []struct{ kind, body string }{{"jellyfin", "[]"}, {"jellyfin", "null"}, {"plex", `{"a": 1}`}} {
		url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, k.body) })
		if _, err := (Library{Name: "x", Kind: k.kind, URL: url}).With(secret).Check(ctx, ""); err == nil {
			t.Errorf("%s: %s is a server", k.kind, k.body)
		}
		want := url + " didn't answer like a media server (it sent something else); is the address right?"
		if strings.HasPrefix(k.body, "{") { // an object, at least
			want = "the server didn't hand out a token"
		}
		if _, err := (Library{Kind: "jellyfin", URL: url}).SignIn(ctx, "a", "pw-correct-horse"); err == nil || err.Error() != want {
			t.Errorf("%s signs in: %v", k.body, err)
		}
	}
}

func TestAByteOrderMarkIsNoMatter(t *testing.T) {
	for body, want := range map[string]int{"\ufeff" + `{"Items": [{"Id": "a"}]}`: 1, "\ufeff": 0, "": 0} {
		url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		home(t)
		if rows, err := (Library{Name: "x", Kind: "jellyfin", URL: url}).With(secret).Recent(context.Background(), 5); err != nil || len(rows) != want {
			t.Errorf("%q: %v %v", body, rows, err)
		}
	}
}

// What a server calls its videos, and itself, can't do anything to a terminal.
func TestNamesAreSafeToPrint(t *testing.T) {
	const odd = "A \x1b[31mred\u202e\x07  film\r\n"
	const safe = "A [31mred film"
	s := Library{Name: "films", Kind: "plex", URL: "http://h"}.With(secret)
	it := py.NewObject().Set("title", odd).Set("type", "episode").Set("grandparentTitle", odd).Set("parentIndex", "\x1b").Set("index", []any{})
	if got := s.api.row(s, it).Label(); got != safe+" · "+safe {
		t.Errorf("%q", got)
	}
	if _, err := s.api.play(s, "1", it); err == nil || err.Error() != "films has no file for "+safe {
		t.Errorf("%v", err)
	}
	for kind, reply := range map[string]any{"jellyfin": py.NewObject().Set("ServerName", odd),
		"plex": py.NewObject().Set("MediaContainer", py.NewObject().Set("friendlyName", odd))} {
		url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, py.Dumps(reply, true)) })
		if name, err := (Library{Name: "x", Kind: kind, URL: url}).With(secret).Check(context.Background(), ""); name != safe || err != nil {
			t.Errorf("%s: %q %v", kind, name, err)
		}
	}
}

// An id a server gives goes into the library's line in the config: it can't add to it.
func TestAServersIdStaysOneWord(t *testing.T) {
	for id, want := range map[string]string{"jf-1": "jf-1", "a server=b": "", "a\nBEAM_TV=x": "", "a'b": "", strings.Repeat("a", 129): ""} {
		url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
			o := py.NewObject().Set("Id", id).Set("AccessToken", secret).Set("User", py.NewObject().Set("Id", id))
			if r.URL.Path == "/Users" {
				io.WriteString(w, py.Dumps([]any{py.NewObject().Set("Id", id).Set("Name", "Al")}, true))
				return
			}
			io.WriteString(w, py.Dumps(o, true))
		})
		s := Library{Name: "x", Kind: "jellyfin", URL: url}.With(secret)
		_, err := s.Check(context.Background(), "al")
		if s.User != want || s.Server != want && want != "" || (err == nil) != (want != "") {
			t.Errorf("%q: user %q, server %q, %v", id, s.User, s.Server, err)
		}
		if err != nil && LogText(err) != "no such user on that server" {
			t.Errorf("the log: %s", LogText(err))
		}
		s.Check(context.Background(), "")
		if s.Server != want {
			t.Errorf("%q: server %q", id, s.Server)
		}
		if signed, err := (Library{Kind: "jellyfin", URL: url}).SignIn(context.Background(), "al", "pw-correct-horse"); err != nil || signed.User != want {
			t.Errorf("%q: wrong signed-in user or sign-in failure: %v", id, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for given, want := range map[string]string{" http://h:8096/ ": "http://h:8096", "HTTPS://h/jelly/": "https://h/jelly",
		"http://h/my films": "", "http://h/a\u00a0b": "", "http://h\n:80": "", "http://h/\x1b[1m": "", "http://[::1]:80": "http://[::1]:80",
		"http://[::1": "", "http://[::1:80": ""} {
		if got, err := CheckURL(given); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", given, got, err)
		}
	}
}

// Numbers no video has (a hostile or broken server's) are as good as none.
func TestOddNumbers(t *testing.T) {
	for _, n := range []any{py.Number("1e400"), py.Number("-1e300"), "nan", "inf", true} {
		if got := number(n); got != 0 {
			t.Errorf("%v: %v", n, got)
		}
	}
	if number("12.5") != 12.5 || number(py.Number("7")) != 7 {
		t.Error("a usual one is lost")
	}
}

// An item whose id can't be one isn't listed: nothing could play it.
func TestAnIdThatIsntOne(t *testing.T) {
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Items": [{"Id": "../x", "SeasonId": "s"}, {"Id": "\u001b[1m"}, {}, {"Id": "ok"}]}`)
	})
	home(t, Library{Name: "x", Kind: "jellyfin", URL: url})
	ctx := context.Background()
	if rows, err := (Library{Name: "x", Kind: "jellyfin", URL: url}).With(secret).Recent(ctx, 9); err != nil || len(rows) != 1 || rows[0].ID() != "x:ok" {
		t.Errorf("%v %v", rows, err)
	}
	if p, err := Play(ctx, "x:1"); err == nil {
		t.Errorf("%+v", p)
	}
}

// ---------- what the table doesn't hold ----------

// A path from Plex that isn't one would make the address another server's, with the token in it.
func TestPlexsPathsStayOnItsServer(t *testing.T) {
	s := Library{Name: "films", Kind: "plex", URL: "http://192.0.2.10:32400"}.With(secret)
	item := func(file, subs string) *py.Object {
		return py.NewObject().Set("ratingKey", "1").Set("title", "Dune").Set("Media", []any{py.NewObject().Set("Part",
			[]any{py.NewObject().Set("key", file).Set("Stream", []any{py.NewObject().Set("streamType", py.Number("3")).
				Set("codec", "ssa").Set("key", subs)})})})
	}
	for _, bad := range []string{"@elsewhere.example/a.mkv", ".elsewhere.example/a.mkv", "http://elsewhere.example/a", "9/a"} {
		if p, err := s.api.play(s, "1", item(bad, "/s")); err == nil || s.api.row(s, item(bad, "/s")).stream != "" {
			t.Errorf("%s: %s", bad, p.TVURL)
		}
		if p, err := s.api.play(s, "1", item("/a.mkv", bad)); err != nil || p.Subtitles != nil {
			t.Errorf("%s: %v %v", bad, p.Subtitles, err)
		}
	}
	p, err := s.api.play(s, "1", item("/a.mkv?x=1", "/s/5"))
	if err != nil || p.TVURL != s.URL+"/a.mkv?x=1&X-Plex-Token="+secret || p.Subtitles.Format != "ssa" || p.Subtitles.URL != s.URL+"/s/5" {
		t.Errorf("%+v %v", p, err)
	}
	if r := s.api.row(s, item("/a.mkv", "/s")); !r.subtitles {
		t.Error("the row says it has no subtitles")
	}
}

func TestJellyfinSubtitles(t *testing.T) {
	s := Library{Name: "films", Kind: "jellyfin", URL: "http://192.0.2.10:8096"}.With(secret)
	sub := func(index string, words bool) any {
		return py.NewObject().Set("Type", "Subtitle").Set("Index", py.Number(index)).Set("IsTextSubtitleStream", words)
	}
	item := func(subs ...any) *py.Object {
		return py.NewObject().Set("Id", "m1").Set("MediaSources", []any{py.NewObject().Set("Id", "s1").Set("MediaStreams", subs)})
	}
	if r := s.api.row(s, item(sub("2", false))); r.subtitles { // a picture of them
		t.Error("the row says it has subtitles")
	}
	p, err := s.api.play(s, "m1", item(sub("4", true), sub("3", true), sub("2", false)))
	if err != nil || p.Subtitles == nil || p.Subtitles.URL != s.URL+"/Videos/m1/s1/Subtitles/3/0/Stream.srt" {
		t.Errorf("%+v %v", p, err)
	}
}

func TestMIME(t *testing.T) {
	for container, want := range map[string]string{"avi": "video/x-msvideo", "MKV": "video/x-matroska", "mov,mp4": "video/quicktime",
		"mpegts": "video/mp2t", "webm": "video/webm", "": "video/mp4"} {
		if got := mimeOf(container); got != want {
			t.Errorf("%s: %s", container, got)
		}
	}
}

func TestWhereToGoOn(t *testing.T) {
	for _, k := range []struct {
		pos, length float64
		want        int
	}{{29.9, 600, 0}, {30, 600, 30}, {569.9, 600, 569}, {570, 600, 0}, {30, 0, 30}} {
		if got := places.ResumeAt(k.pos, k.length); got != k.want {
			t.Errorf("%v of %v: %d, want %d", k.pos, k.length, got, k.want)
		}
	}
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"Items": [{"Id": "m1", "RunTimeTicks": 6000000000, "UserData": {"PlaybackPositionTicks": 1200000000}}]}`)
	})
	home(t, Library{Name: "jf", Kind: "jellyfin", URL: url})
	if p, err := Play(context.Background(), "jf:m1"); err != nil || p.Position != 120 || p.Duration != 600 {
		t.Errorf("%+v %v", p, err)
	}
}

// An episode of Plex's, and the rest of its season from it on, in Plex's order.
func TestPlexsSeason(t *testing.T) {
	ep := func(n int) string {
		return fmt.Sprintf(`{"ratingKey": "3%d", "type": "episode", "parentRatingKey": "20", "grandparentTitle": "Show", "title": "Ep", "parentIndex": 1, "index": %d}`, n, n)
	}
	film := func(n int) string {
		return fmt.Sprintf(`{"ratingKey": "%d", "type": "movie", "parentRatingKey": "21", "title": "Film", "year": 2021}`, n)
	}
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/library/metadata/32":
			fmt.Fprintf(w, `{"MediaContainer": {"Metadata": [%s]}}`, ep(2))
		case "/library/metadata/20/children":
			fmt.Fprintf(w, `{"MediaContainer": {"Metadata": [%s, %s, %s]}}`, ep(1), ep(2), ep(3))
		case "/library/metadata/100": // a movie that names a parent all the same, one with more in it
			io.WriteString(w, `{"MediaContainer": {"Metadata": [`+film(100)+`]}}`)
		case "/library/metadata/21/children":
			io.WriteString(w, `{"MediaContainer": {"Metadata": [`+film(100)+`, `+film(101)+`]}}`)
		default:
			w.WriteHeader(404)
		}
	})
	home(t, Library{Name: "px", Kind: "plex", URL: url})
	got, err := Describe(context.Background(), []string{"px:32"}, true)
	if want := []Titled{{"library:px:32", "Show · S1E2 · Ep"}, {"library:px:33", "Show · S1E3 · Ep"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
	if got, err := Describe(context.Background(), []string{"px:100"}, true); err != nil || !reflect.DeepEqual(got, []Titled{{"library:px:100", "Film (2021)"}}) {
		t.Errorf("a movie isn't just itself: %v %v", got, err)
	}
	if _, err := Play(context.Background(), "px:9"); err == nil || err.Error() != "px has no item 9" { // Plex's 404
		t.Errorf("%v", err)
	}
}

// Jellyfin's season: by SeasonId before ParentId, in the episodes' order, from the chosen one on.
func TestJellyfinsSeason(t *testing.T) {
	var ids string
	url, seen := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("Ids") != "" {
			io.WriteString(w, ids)
			return
		}
		io.WriteString(w, `{"Items": [{"Id": "e1"}, {"Id": "e2"}, {"Id": "../e"}, {"Id": "e3"}]}`)
	})
	home(t, Library{Name: "jf", Kind: "jellyfin", URL: url, User: "u1"})
	for item, parent := range map[string]string{`"SeasonId": "s1", "ParentId": "folder"`: "s1", `"ParentId": "folder"`: "folder"} {
		ids = `{"Items": [{"Id": "e2", "Type": "Episode", ` + item + `}]}`
		got, err := Describe(context.Background(), []string{"jf:e2"}, true)
		if err != nil || len(got) != 2 || got[0].Src != "library:jf:e2" || got[1].Src != "library:jf:e3" {
			t.Errorf("%v %v", got, err)
		}
		asked := seen()[len(seen())-1].URL.Query()
		if asked.Get("ParentId") != parent || asked.Get("SortBy") != "ParentIndexNumber,IndexNumber,SortName" || asked.Get("userId") != "u1" ||
			asked.Get("IncludeItemTypes") != "Episode" {
			t.Errorf("asked %v", asked)
		}
	}
	ids = `{"Items": [{"Id": "m1", "Type": "Movie", "ParentId": "folder"}]}` // a movie is in none
	if got, err := Describe(context.Background(), []string{"jf:m1"}, true); err != nil || len(got) != 1 {
		t.Errorf("%v %v", got, err)
	}
}

// ---------- stopping ----------

func TestAStopIsntAFailure(t *testing.T) {
	asked := make(chan bool, 9)
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { asked <- true; <-r.Context().Done() })
	dir := t.TempDir()
	home(t, Library{Name: "jf", Kind: "jellyfin", URL: url})
	for what, do := range map[string]func(context.Context) error{
		"play": func(ctx context.Context) error { _, err := Play(ctx, "jf:m1"); return err },
		"subtitles": func(ctx context.Context) error {
			_, err := FetchSubtitles(ctx, &Subtitles{nil, url + "/subs", nil, "srt"}, dir)
			return err
		}} {
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-asked; cancel() }()
		start := time.Now()
		if err := do(ctx); !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
			t.Errorf("%s: %v after %v", what, err, time.Since(start))
		}
	}
}

// Signing out is the last thing beam library remove does: it waits 5 s at most.
func TestSignOutDoesntWaitLong(t *testing.T) {
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	err := Library{Name: "jf", Kind: "jellyfin", URL: url}.With(secret).SignOut(context.Background())
	if err == nil || err.Error() != url+" didn't answer within 5s" {
		t.Error(err)
	}
}

func TestTheLogNamesNoLibrary(t *testing.T) {
	err := fmt.Errorf("x: %w", config.Unsafe{Path: "/c", Why: "line 3 sets BEAM_LIBRARY_kids; edit it there", Setting: "BEAM_LIBRARY_kids"})
	if got := LogText(err); strings.Contains(got, "kids") {
		t.Error(got)
	}
}

func TestErrorsAs(t *testing.T) {
	url, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	_, err := fetch(context.Background(), url, nil, nil, timeout)
	var e *Error
	if !errors.As(err, &e) || e.Status != 403 {
		t.Errorf("%v", err)
	}
}
