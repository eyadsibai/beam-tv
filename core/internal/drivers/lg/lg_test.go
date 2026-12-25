package lg

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/wol"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// What a pasted link gives, as the Python tvcommon.parse_youtube_id said before it went: the
// rules are core/internal/shared/youtube's now, held to tests/link_cases.json too.
func TestYouTubeIDs(t *testing.T) {
	const none, playlist, channel = "can't find a YouTube video id in the link",
		"that YouTube link is a playlist with no video picked: open a video in it and copy that link",
		"that YouTube link is a channel, not a video: open one of its videos and copy that link"
	const page = "that YouTube link isn't a video: open the video and copy its link"
	for link, want := range map[string]string{
		"https://youtu.be/dQw4w9WgXcQ?t=1":                "dQw4w9WgXcQ",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=2": "dQw4w9WgXcQ",
		"https://youtube.com/shorts/abcdefghijk":          "abcdefghijk",
		"dQw4w9WgXcQ":                                     "dQw4w9WgXcQ",
		"https://example.com/x?token=abc":                 "error: " + none,
		"short":                                           "error: " + none,
		"":                                                "error: " + none,
		"https://www.youtube.com/playlist?list=PLabc":            "error: " + playlist,
		"https://youtube.com/@someone?si=x":                      "error: " + channel,
		"https://m.youtube.com/channel/UCx":                      "error: " + channel,
		"https://www.youtube.com/feed/subscriptions":             "error: " + page,
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=RDx": "dQw4w9WgXcQ",
		"HTTPS://YOUTU.BE/":                                      "error: " + page,
		"https://example.com/?u=youtube.com/@x":                  "error: " + none,
		"https://www.youtube.com/watch?v=dQw4w9W":                "error: that YouTube link's video id is cut short or garbled: copy the whole link again",
		"https://www.youtube.com/embed/videoseries?list=PLabc":   "error: " + playlist,
		"https://www.youtube.com/@chan?dev=abcdefghijk":          "error: " + channel,
	} {
		id, err := youtube.ParseID(link)
		if err != nil {
			id = "error: " + err.Error()
		}
		if id != want {
			t.Errorf("%q: %q, want %q", link, id, want)
		}
	}
}

func TestPythonCompatibleHelpers(t *testing.T) {
	// The exact CPython input/output transcript of the former live comparison, including
	// the UUID and MAC arguments that the old script and Go side supplied as constants.
	b, err := os.ReadFile(filepath.Join("testdata", "cpython-compatible-helpers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		SourceCommit string `json:"source_commit"`
		Oracle       struct {
			Implementation string
			Version        string
			UnicodeVersion string `json:"unicode_version"`
		}
		Input struct {
			Ints, Floats []string
			UUIDName     string `json:"uuid_name"`
			MAC          string
		}
		Expected []any
	}
	if err := json.Unmarshal(b, &oracle); err != nil {
		t.Fatal(err)
	}
	if oracle.SourceCommit == "" || oracle.Oracle.Implementation != "CPython" || oracle.Oracle.Version == "" || oracle.Oracle.UnicodeVersion == "" {
		t.Fatal("missing CPython helper provenance")
	}
	if len(oracle.Expected) != 4 || len(oracle.Input.Ints) == 0 || len(oracle.Input.Floats) == 0 || oracle.Input.UUIDName == "" || oracle.Input.MAC == "" {
		t.Fatal("incomplete CPython helper transcript")
	}
	var ints, fls []any
	for _, s := range oracle.Input.Ints {
		if n, ok := pyInt(s); ok {
			ints = append(ints, float64(n))
		} else {
			ints = append(ints, nil)
		}
	}
	for _, s := range oracle.Input.Floats {
		f, ok := pyFloat(s)
		switch {
		case !ok:
			fls = append(fls, nil)
		case f < -1e308:
			fls = append(fls, "nan") // the Go helper's negative-infinity sentinel
		case f > 1e308:
			fls = append(fls, "inf")
		default:
			fls = append(fls, f)
		}
	}
	packet, err := wol.Packet(oracle.Input.MAC)
	if err != nil {
		t.Fatal(err)
	}
	got := []any{ints, fls, youtube.UUID5DNS(oracle.Input.UUIDName), hexOf(packet)}
	// JSON comparison preserves signed zero, which a numeric equality would lose.
	gj, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wj, err := json.Marshal(oracle.Expected)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gj, wj) {
		t.Errorf("\n go     %s\n CPython %s", gj, wj)
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	var s strings.Builder
	for _, c := range b {
		s.WriteByte(digits[c>>4])
		s.WriteByte(digits[c&15])
	}
	return s.String()
}

// What was on before is kept per TV: the configured one by name, an LGTV_HOST elsewhere
// by its address, and with no LG TV set up under "lg".
func TestPreviousIsPerTV(t *testing.T) {
	t.Setenv("LGTV_HOST", "")
	living := tvConf{name: "living", host: "192.0.2.5"}
	if k := living.previous().Key; k != "living" {
		t.Errorf("the configured TV: %q", k)
	}
	if k := (tvConf{}).previous().Key; k != "lg" {
		t.Errorf("none set up: %q", k)
	}
	t.Setenv("LGTV_HOST", "192.0.2.5")
	if k := living.previous().Key; k != "living" {
		t.Errorf("LGTV_HOST at the configured TV: %q", k)
	}
	t.Setenv("LGTV_HOST", "192.0.2.9")
	if k := living.previous().Key; k != "@192.0.2.9" {
		t.Errorf("LGTV_HOST elsewhere: %q", k)
	}
}

// The TV is known to be off when it doesn't take a connection, and not when there's no
// TV to ask (pipe then says nothing of its power before it connects).
func TestOffWhenTheTVDoesntAnswer(t *testing.T) {
	t.Setenv("LGTV_HOST", "")
	if (tvConf{}).off("3001") {
		t.Error("no TV is off")
	}
	if !(tvConf{name: "living", host: "127.77.77.77"}).off("3001") { // nothing listens there
		t.Error("the TV set up doesn't answer")
	}
	t.Setenv("LGTV_HOST", "127.77.77.78")
	if !(tvConf{}).off("3001") {
		t.Error("LGTV_HOST doesn't answer")
	}
}

func TestDevmodeURLFromTheEnvironment(t *testing.T) {
	t.Setenv("LGTV_DEVMODE_URL", "")
	if got := devmodeCheck(); got != "https://developer.lge.com/secure/CheckDevModeSession.dev" {
		t.Errorf("default check URL: %s", got)
	}
	t.Setenv("LGTV_DEVMODE_URL", "http://127.0.0.1:1817/")
	if got, want := devmodeReset(), "http://127.0.0.1:1817/secure/ResetDevModeSession.dev"; got != want {
		t.Errorf("reset URL: %s, want %s", got, want)
	}
}

// A failed call to LG's server never says the link: its query holds the Developer Mode
// token, and the weekly renew's errors go to the journal. A server that hangs up is said
// as Python says it.
func TestDevmodeErrorsKeepTheTokenOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Read(make([]byte, 4096))
			c.Close() // hangs up without an answer
		}
	}()
	const tok = "SECRET/tok en+123" // its raw, query and path forms all differ
	forms := []string{tok, url.QueryEscape(tok), url.PathEscape(tok), "SECRET"}
	// A server that echoes the token back in a malformed redirect, as it came and as the
	// query spelled it: Go's error quotes the Location it couldn't parse.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("sessionToken")
		if r.URL.Path == "/escaped" {
			v = strings.TrimPrefix(r.URL.RawQuery, "sessionToken=")
		}
		w.Header().Set("Location", "http://[bad/"+v)
		w.WriteHeader(http.StatusFound)
	}))
	defer echo.Close()
	// LG's server refusing the token and saying it back, as it came and as the query
	// spelled it: in its errorMsg, or (no errorMsg) anywhere in its answer
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		said := r.URL.Query().Get("sessionToken") + " " + strings.TrimPrefix(r.URL.RawQuery, "sessionToken=")
		answer := map[string]any{"result": "fail", "errorMsg": "Invalid token " + said}
		switch r.URL.Path {
		case "/object":
			answer = map[string]any{"result": "fail", "token": said}
		case "/plain":
			answer["errorMsg"] = "Invalid session token"
		}
		json.NewEncoder(w).Encode(answer)
	}))
	defer refuse.Close()
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9") // nothing there
	t.Setenv("http_proxy", "http://127.0.0.1:9")
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	for _, c := range []struct{ base, want string }{
		{"http://" + ln.Addr().String(), "couldn't reach developer.lge.com (Remote end closed connection without response)"},
		{"http://[::1", ""},            // not a link
		{"http://devmode.invalid", ""}, // through a proxy that isn't there
		{"ftp://" + ln.Addr().String(), `couldn't reach developer.lge.com (<urlopen error unsupported protocol scheme "ftp">)`}, // a scheme Go doesn't fetch: only the error inside the *url.Error
		{echo.URL + "/raw", ""},
		{echo.URL + "/escaped", ""},
		{refuse.URL + "/msg", "LG refused the Developer Mode token (Invalid token ... ...)"},
		{refuse.URL + "/object", "LG refused the Developer Mode token ({'result': 'fail', 'token': '... ...'})"},
		{refuse.URL + "/plain", "LG refused the Developer Mode token (Invalid session token)"},
	} {
		_, err := devmodeCall(c.base, tok)
		if err == nil {
			t.Errorf("%s: no error", c.base)
			continue
		}
		for _, f := range append(forms, "sessionToken") {
			if strings.Contains(err.Error(), f) {
				t.Errorf("%s: %q is in %q", c.base, f, err)
			}
		}
		if c.want != "" && err.Error() != c.want {
			t.Errorf("%s: %q, want %q", c.base, err, c.want)
		}
	}
}

// A Developer Mode token from LGTV_DEVMODE_TOKEN or a hand-edited file is checked with
// tokenRe before any call to LG's server, and never echoed in the error.
func TestDevmodeTokenValidatedFromEnvAndFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"result": "success", "errorMsg": "512:00:00"})
	}))
	defer srv.Close()
	t.Setenv("LGTV_DEVMODE_URL", srv.URL)

	d := &Driver{conf: tvConf{name: "living", host: "127.0.0.1"}}
	file := d.conf.devmodeFile()
	if err := config.WritePrivate(file, []byte("goodToken123\n")); err != nil {
		t.Fatal(err)
	}
	bad := []string{"short", `bad\tok/123`, "tok\u00e9123456", "other Tok+en/1&2"}

	// Bad LGTV_DEVMODE_TOKEN: refused without falling back to the file, even with --quiet
	wantEnvErr := "LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; unset LGTV_DEVMODE_TOKEN or set it to the token"
	for _, tok := range bad {
		t.Setenv("LGTV_DEVMODE_TOKEN", tok)
		for _, args := range [][]string{{"status"}, {"renew", "--quiet"}} {
			var out strings.Builder
			err := d.DevMode(context.Background(), args, &out)
			if err == nil {
				t.Errorf("env %q %v: nil error", tok, args)
				continue
			}
			if err.Error() != wantEnvErr {
				t.Errorf("env %q %v: %v", tok, args, err)
			}
			if strings.Contains(err.Error(), tok) {
				t.Errorf("env %q echoed in %q", tok, err)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("bad env token hit server %d times", n)
	}

	// Bad token in the saved file: refused, names the file, never echoes the token
	t.Setenv("LGTV_DEVMODE_TOKEN", "")
	wantFileErr := file + " doesn't look like an LG Developer Mode token; run `rimokon tv devmode fetch` (after adding the TV in `rimokon tv devmode gui`) or `rimokon tv devmode set <token>`"
	for _, tok := range bad {
		if err := os.WriteFile(file, []byte(tok+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"status"}, {"renew", "--quiet"}} {
			var out strings.Builder
			err := d.DevMode(context.Background(), args, &out)
			if err == nil {
				t.Errorf("file %q %v: nil error", tok, args)
				continue
			}
			if err.Error() != wantFileErr {
				t.Errorf("file %q %v: %v", tok, args, err)
			}
			if strings.Contains(err.Error(), tok) {
				t.Errorf("file %q echoed in %q", tok, err)
			}
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("bad file token hit server %d times", n)
	}

	// Valid token in file works; whitespace-only file counts as no token (--quiet succeeds)
	if err := os.WriteFile(file, []byte("  good_Token-123  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := d.DevMode(context.Background(), []string{"status"}, &out); err != nil || out.String() != "Developer Mode session: 512:00:00 remaining\n" {
		t.Errorf("valid file: %v %q", err, out.String())
	}
	if err := os.WriteFile(file, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := d.DevMode(context.Background(), []string{"renew", "--quiet"}, &out); err != nil || out.Len() != 0 {
		t.Errorf("empty file --quiet: %v %q", err, out.String())
	}

	// Unreadable token file surfaces its read error instead of pretending no token is saved
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"status"}, {"renew", "--quiet"}} {
		out.Reset()
		if err := d.DevMode(context.Background(), args, &out); err == nil || !strings.Contains(err.Error(), file) {
			t.Errorf("directory at token path %v: %v", args, err)
		}
	}
}
