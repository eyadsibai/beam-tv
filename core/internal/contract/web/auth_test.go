//go:build linux || darwin

package web

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func running(t *testing.T) *remote {
	t.Helper()
	w := newRemote(t)
	w.start(startWeb{stub: true})
	return w
}

func TestThePageNeedsTheLink(t *testing.T) {
	w := running(t)
	for _, path := range []string{"/", "/?t=wrong", "/?t=", "/?t=%FF"} {
		r := w.req("GET", path, nil, nil)
		equals(t, r.code, 403)
		lacks(t, string(r.body), w.token)
		absentHeader(t, r.head, "Set-Cookie")
	}
	r := w.req("GET", "/?t="+w.token, nil, nil)
	equals(t, r.code, 303)
	equals(t, r.head.Get("Location"), "/")
	if r.head.Get("Set-Cookie") != "beam_web="+w.token+"; Path=/; Max-Age=31536000; HttpOnly; SameSite=Strict" {
		t.Fatal("unexpected sign-in cookie")
	}
	r = w.req("GET", "/", nil, headers{"Cookie": "a=1; beam_web=" + w.token + "; b=2"})
	equals(t, r.code, 200)
	contains(t, string(r.body), "<title>Rimokon</title>")
	lacks(t, string(r.body), w.token)
	equals(t, r.head.Get("Content-Security-Policy"), "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src 'self' https://i.ytimg.com; manifest-src 'self'; font-src 'self'")
}

func TestEveryAnswerIsKeptOutOfCachesFramesAndReferrers(t *testing.T) {
	w := running(t)
	for _, tc := range []struct {
		method, path string
		head         headers
	}{
		{"GET", "/", nil}, {"GET", "/", w.cookie()}, {"GET", "/send", nil},
		{"GET", "/nothing", nil}, {"GET", "/manifest.webmanifest", w.cookie()},
		{"POST", "/api/status", w.cookie()}, {"POST", "/api/status", jsonHeader},
	} {
		var body any
		if tc.method == "POST" {
			body = "{}"
		}
		r := w.req(tc.method, tc.path, body, tc.head)
		for k, v := range (headers{
			"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
			"Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY",
		}) {
			equals(t, r.head.Get(k), v)
		}
		equals(t, strings.HasPrefix(r.head.Get("Server"), "beam-web"), true)
	}
}

func TestTheManifestTheIconAndTheSendPageArePublic(t *testing.T) {
	w := running(t)
	r := w.req("GET", "/manifest.webmanifest", nil, nil)
	equals(t, r.head.Get("Content-Type"), "application/manifest+json")
	equals(t, r.object(t)["start_url"], "/")
	r = w.req("GET", "/manifest.webmanifest", nil, w.cookie())
	manifest := r.object(t)
	if manifest["start_url"] != "/?t="+w.token {
		t.Fatal("the signed-in manifest did not use the link")
	}
	delete(manifest, "start_url")
	jsonEqual(t, manifest, object{
		"name": "Rimokon", "short_name": "Rimokon", "display": "standalone",
		"background_color": "#bcdccb", "theme_color": "#bcdccb",
		"icons": []object{{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}},
	})
	r = w.req("GET", "/manifest.webmanifest", nil, headers{"Cookie": "beam_web=nope"})
	equals(t, r.object(t)["start_url"], "/")
	r = w.req("GET", "/icon.svg", nil, nil)
	equals(t, r.code, 200)
	equals(t, r.head.Get("Content-Type"), "image/svg+xml")
	equals(t, strings.HasPrefix(string(r.body), "<svg"), true)
	r = w.req("GET", "/send", nil, nil)
	equals(t, r.code, 200)
	contains(t, string(r.body), "<title>Send to TV</title>")
	equals(t, r.head.Get("Content-Security-Policy"), "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src 'self'")
}

func TestTheRemotesFontsComeFromBeamItself(t *testing.T) {
	w := running(t)
	body := string(w.req("GET", "/", nil, w.cookie()).body)
	for _, name := range []string{"latin-500", "latin-800", "arabic"} {
		path := "/fonts/" + name
		contains(t, body, "url("+path+")")
		r := w.req("GET", path, nil, nil)
		equals(t, r.code, 200)
		equals(t, r.head.Get("Content-Type"), "font/woff2")
		equals(t, strings.HasPrefix(string(r.body), "wOF2"), true)
	}
	for _, path := range []string{"/fonts/", "/fonts/OFL.txt", "/fonts/../web.html"} {
		equals(t, w.req("GET", path, nil, w.cookie()).code, 404)
	}
}

func TestNothingElseIsThere(t *testing.T) {
	w := running(t)
	for _, path := range []string{"/web.py", "/web.html", "/../web.html", "/%2e%2e/web-token", "/api/status", "/cast", "/index.html"} {
		equals(t, w.req("GET", path, nil, w.cookie()).code, 404)
	}
	for _, path := range []string{"/", "/tvs"} {
		equals(t, w.req("POST", path, "{}", w.cookie()).code, 404)
	}
	for _, method := range []string{"PUT", "DELETE", "HEAD"} {
		equals(t, w.req(method, "/", nil, w.cookie()).code, 501)
	}
	equals(t, len(w.calls()), 0)
}

func TestAnActionNeedsTheKeyAndJSON(t *testing.T) {
	w := running(t)
	body := object{"key": "ok"}
	for _, h := range []headers{
		jsonHeader, plus(jsonHeader, headers{"Cookie": "beam_web=nope"}),
		plus(jsonHeader, headers{"Cookie": "beam_web="}), plus(jsonHeader, headers{"X-Beam-Token": "nope"}),
		plus(w.cookie(), headers{"X-Beam-Token": "nope"}), plus(jsonHeader, headers{"Cookie": "other=" + w.token}),
	} {
		w.req("POST", "/api/key", body, h).want(t, 403, failed("not signed in"))
		equals(t, w.req("POST", "/api/key?t="+w.token, body, h).code, 403)
	}
	for _, kind := range []string{"application/x-www-form-urlencoded", "text/plain", ""} {
		w.req("POST", "/api/key", body, plus(w.cookie(), headers{"Content-Type": kind})).want(t, 415, failed("send JSON"))
	}
	equals(t, len(w.calls()), 0)
	for _, h := range []headers{
		w.cookie(), plus(jsonHeader, headers{"X-Beam-Token": w.token}),
		{"Content-Type": "application/json; charset=utf-8", "X-Beam-Token": w.token},
	} {
		w.req("POST", "/api/key", body, h).want(t, 200, successful(nil))
	}
	commands := w.commands()
	equals(t, len(commands), 3)
	for _, c := range commands {
		equals(t, c, call{Argv: []string{"beam", "tv", "key", "ENTER"}})
	}
}

func TestBadActionRequests(t *testing.T) {
	w := running(t)
	for _, tc := range []struct {
		path, body string
		code       int
		why        string
	}{
		{"/api/key", "{\"key\": \"POWER\"}", 400, "unknown key"},
		{"/api/nope", "{}", 400, "unknown action 'nope'"}, {"/api/do_key", "{}", 400, "unknown action 'do_key'"},
		{"/api/", "{}", 400, "unknown action ''"}, {"/api/../status", "{}", 400, "unknown action '../status'"},
		{"/api/beam", "{}", 400, "unknown action 'beam'"},
		{"/api/key", "[1]", 400, "bad JSON"}, {"/api/key", "{", 400, "bad JSON"},
		{"/api/key", "{\"key\": \"up\"} x", 400, "bad JSON"}, {"/api/key", strings.Repeat("[", 8000), 400, "bad JSON"},
		{"/api/key", strings.Repeat("x", 8193), 413, "too large"},
	} {
		t.Logf("%s, want %d: %s", tc.path, tc.code, tc.why)
		w.req("POST", tc.path, tc.body, w.cookie()).want(t, tc.code, failed(tc.why))
	}
	equals(t, len(w.calls()), 0)
	r := w.req("POST", "/api/status", "", w.cookie())
	equals(t, r.code, 200)
	equals(t, r.object(t)["ok"], true)
}

func TestALongBodyThatDoesNotSaySo(t *testing.T) {
	w := running(t)
	body := io.MultiReader(strings.NewReader("{\"key\": \"ok\""), strings.NewReader(strings.Repeat(" ", 9000)), strings.NewReader("}"))
	equals(t, w.req("POST", "/api/key", body, w.cookie()).code, 413)
	equals(t, len(w.calls()), 0)
}

func TestASilentOrShortRequestIsDropped(t *testing.T) {
	w := running(t)
	incomplete := "POST /api/key HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nX-Beam-Token: " +
		w.token + "\r\nContent-Length: 100\r\n\r\n{}"
	var sockets []net.Conn
	for _, text := range []string{"", "GET / HT", incomplete} {
		c, err := net.DialTimeout("tcp", w.address, 5*time.Second)
		must(t, err)
		defer c.Close()
		must(t, c.SetDeadline(time.Now().Add(25*time.Second)))
		_, err = io.WriteString(c, text)
		must(t, err)
		sockets = append(sockets, c)
	}
	for i, c := range sockets {
		line, err := bufio.NewReader(c).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			must(t, err)
		}
		if i == 1 && strings.HasPrefix(line, "HTTP/1.1 400 ") {
			continue
		}
		equals(t, line, "")
	}
	equals(t, len(w.calls()), 0)
}

func TestANewKeySignsEverybodyOut(t *testing.T) {
	w := running(t)
	w.statusWithApps()
	mode := func() {
		info, err := os.Stat(w.Path(tokenFile))
		must(t, err)
		equals(t, info.Mode().Perm(), os.FileMode(0o600))
	}
	mode()
	equals(t, regexp.MustCompile("^[A-Za-z0-9_-]{32}$").MatchString(w.token), true)
	old := w.cookie()
	w.restore()
	p := w.Beam("web", "--host", "127.0.0.1", "--port", w.port(), "--new-token")
	equals(t, p.Code, 0)
	equals(t, p.Err, "")
	w.rememberToken()
	lacks(t, old["Cookie"], w.token)
	prefix := "rimokon web is already running: it takes only this new link now, and every phone is signed out.\n\n" +
		"Open this on your phone (on the same Wi-Fi):\n\n  " + w.baseURL() + "/?t=" + w.token + "\n"
	equals(t, strings.HasPrefix(p.Out, prefix), true)
	lacks(t, p.Out, "Ctrl+C")
	mode()
	entries, err := os.ReadDir(w.Path("state/beam"))
	must(t, err)
	var tokenNames []string
	for _, f := range entries {
		if strings.Contains(f.Name(), "token") {
			tokenNames = append(tokenNames, f.Name())
		}
	}
	equals(t, tokenNames, []string{"web-token"})
	w.standIn()
	equals(t, w.req("POST", "/api/status", "{}", old).code, 403)
	equals(t, w.req("POST", "/api/status", "{}", w.cookie()).code, 200)
	w.restore()
	p = w.Beam("web", "--host", "127.0.0.1", "--port", w.port())
	equals(t, strings.HasPrefix(p.Out, "rimokon web is already running.\n"), true)
	if strings.TrimSpace(read(t, w.Path(tokenFile))) != w.token {
		t.Fatal("the existing key was replaced")
	}
	w.standIn()
	w.File(tokenFile, "short\n", 0o600)
	equals(t, w.req("POST", "/api/status", "{}", w.cookie()).code, 200)
	must(t, os.Remove(w.Path(tokenFile)))
	equals(t, w.req("POST", "/api/status", "{}", w.cookie()).code, 200)
	w.File(tokenFile, w.token, 0o600)
}
