//go:build linux || darwin

package web

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func (w *remote) casts() []call {
	return slices.DeleteFunc(w.commands(), func(c call) bool { return !slices.Contains(c.Argv, "cast") })
}

func TestAnExtensionMayAskAndReadTheAnswers(t *testing.T) {
	w := running(t)
	for _, origin := range []string{extension, "moz-extension://0b7f6a2e-8c3d-4f5e-9a1b-2c3d4e5f6a7b"} {
		r := w.req("OPTIONS", "/cast", nil, headers{
			"Origin": origin, "Access-Control-Request-Method": "POST",
			"Access-Control-Request-Headers": "content-type,x-beam-token", "Access-Control-Request-Private-Network": "true",
		})
		equals(t, r.code, 204)
		got := headers{}
		for h := range r.head {
			if strings.HasPrefix(h, "Access-Control") || h == "Vary" {
				got[h] = r.head.Get(h)
			}
		}
		equals(t, got, headers{
			"Access-Control-Allow-Origin": origin, "Vary": "Origin", "Access-Control-Allow-Methods": "GET, POST",
			"Access-Control-Allow-Headers": "Content-Type, X-Rimokon-Token, X-Beam-Token", "Access-Control-Max-Age": "600",
			"Access-Control-Allow-Private-Network": "true",
		})
		equals(t, w.req("GET", "/tvs", nil, headers{"Origin": origin, "X-Rimokon-Token": w.token}).code, 200)
		r = w.req("GET", "/tvs", nil, headers{"Origin": origin, "X-Beam-Token": w.token})
		equals(t, r.code, 200)
		equals(t, r.head.Get("Access-Control-Allow-Origin"), origin)
		equals(t, r.head.Get("Vary"), "Origin")
		var names []any
		for _, tv := range r.object(t)["data"].(object)["tvs"].([]any) {
			names = append(names, tv.(object)["name"])
		}
		equals(t, names, []any{"living", "bedroom"})
	}
}

func TestAnyOtherSiteIsRefusedWhateverItSends(t *testing.T) {
	w := running(t)
	body := object{"url": "https://example.com/s3cret"}
	for _, origin := range []string{
		"https://evil.example", "null", "", "http://chrome-extension.example", "chrome-extension://a/b",
		"https://127.0.0.1:" + w.port(), "http://127.0.0.1", extension + "\u00a0",
	} {
		r := w.req("OPTIONS", "/cast", nil, headers{"Origin": origin, "Access-Control-Request-Method": "POST"})
		equals(t, r.code, 403)
		absentHeader(t, r.head, "Access-Control-Allow-Origin")
		r = w.req("POST", "/cast", body, plus(w.cookie(), headers{"Origin": origin, "X-Beam-Token": w.token}))
		equals(t, r.code, 403)
		equals(t, r.object(t)["error"], "only the Rimokon extension or this server's own pages can send")
		absentHeader(t, r.head, "Access-Control-Allow-Origin")
		r = w.req("GET", "/tvs", nil, plus(w.cookie(), headers{"Origin": origin}))
		equals(t, r.code, 403)
		absentHeader(t, r.head, "Access-Control-Allow-Origin")
	}
	for _, path := range []string{"/api/key", "/", "/send"} {
		equals(t, w.req("OPTIONS", path, nil, headers{"Origin": extension}).code, 403)
	}
	equals(t, len(w.calls()), 0)
}

func TestFromAnExtensionOnlyTheKeyInItsHeaderCounts(t *testing.T) {
	w := running(t)
	for _, extra := range []headers{nil, {"X-Beam-Token": "wrong"}, {"Cookie": "beam_web=" + w.token}} {
		r := w.req("POST", "/cast", object{"url": "https://example.com/v.mp4"}, plus(plus(jsonHeader, headers{"Origin": extension}), extra))
		equals(t, r.code, 403)
		equals(t, r.object(t)["error"], "pairing rejected: the key is wrong or out of date")
		equals(t, r.head.Get("Access-Control-Allow-Origin"), extension)
	}
	equals(t, len(w.calls()), 0)
}

func TestTheSendPageUsesTheCookieFromTheSameOrigin(t *testing.T) {
	w := running(t)
	same := plus(jsonHeader, headers{"Origin": w.baseURL()})
	body := object{"url": "https://example.com/v.mp4", "mode": "queue"}
	equals(t, w.req("POST", "/cast", body, same).code, 403)
	r := w.req("POST", "/cast", body, plus(w.cookie(), same))
	equals(t, r.code, 200)
	equals(t, r.object(t)["ok"], true)
	absentHeader(t, r.head, "Access-Control-Allow-Origin")
	equals(t, w.req("GET", "/tvs", nil, w.cookie()).code, 200)
	equals(t, w.casts(), []call{{Argv: []string{"beam", "cast", "add", "--stdin"}, In: "https://example.com/v.mp4\n"}})
}

func (w *remote) send(body any, code int) object {
	w.t.Helper()
	r := w.req("POST", "/cast", body, w.extensionHeaders())
	equals(w.t, r.code, code)
	equals(w.t, r.head.Get("Access-Control-Allow-Origin"), extension)
	return r.object(w.t)
}

func TestWhatItSendsAndWhere(t *testing.T) {
	w := running(t)
	link := "https://www.youtube.com/watch?v=aqz-KE-bpKQ&list=PL1&token=s3cret"
	for _, tc := range []struct {
		extra object
		argv  []string
		data  object
	}{
		{nil, []string{"beam", "cast", "play", "--stdin"}, object{"tv": nil, "mode": "now"}},
		{object{"mode": "queue"}, []string{"beam", "cast", "add", "--stdin"}, object{"tv": nil, "mode": "queue"}},
		{object{"tv": "bedroom"}, []string{"beam", "-t", "bedroom", "cast", "play", "--stdin"}, object{"tv": "bedroom", "mode": "now"}},
		{object{"tv": "", "mode": "queue"}, []string{"beam", "cast", "add", "--stdin"}, object{"tv": nil, "mode": "queue"}},
		{object{"tv": nil}, []string{"beam", "cast", "play", "--stdin"}, object{"tv": nil, "mode": "now"}},
		{object{"all": true}, []string{"beam", "cast", "play", "--all", "--stdin"}, object{"tv": nil, "all": true, "mode": "now"}},
	} {
		jsonEqual(t, w.send(plus(object{"url": link}, tc.extra), 200), successful(tc.data))
		casts := w.casts()
		equals(t, casts[len(casts)-1], call{Argv: tc.argv, In: link + "\n"})
	}
}

func TestAYoutubeStartSetsTAndKeepsTheRestOfTheLink(t *testing.T) {
	w := running(t)
	for _, tc := range []struct {
		url   string
		start int
		sent  string
	}{
		{"https://www.youtube.com/watch?v=aqz-KE-bpKQ", 90, "https://www.youtube.com/watch?v=aqz-KE-bpKQ&t=90"},
		{"https://youtu.be/aqz-KE-bpKQ?t=5&si=x%20y", 75, "https://youtu.be/aqz-KE-bpKQ?si=x%20y&t=75"},
		{"https://youtu.be/aqz-KE-bpKQ?t=5", 0, "https://youtu.be/aqz-KE-bpKQ"},
		{"https://m.youtube.com/watch?start=3&v=aqz-KE-bpKQ#c", 0, "https://m.youtube.com/watch?v=aqz-KE-bpKQ#c"},
	} {
		w.send(object{"url": tc.url, "start": tc.start}, 200)
		casts := w.casts()
		equals(t, casts[len(casts)-1].In, tc.sent+"\n")
	}
}

func TestBadCastRequestsRunNothing(t *testing.T) {
	w := running(t)
	const u = "https://a/"
	const yt = "https://youtu.be/x"
	for i, body := range []any{
		object{}, object{"url": 5}, object{"url": ""}, object{"url": "file:///etc/passwd"}, object{"url": "javascript:alert(1)"},
		object{"url": "ftp://example.com/v.mp4"}, object{"url": "-x"}, object{"url": "https://"}, object{"url": "http://[::1"},
		object{"url": "https://a b"}, object{"url": "https://a\nhttps://b"}, object{"url": "https://a\u2028b"},
		object{"url": "https://a/\x00"}, object{"url": "https://a/" + strings.Repeat("x", 2000)},
		object{"url": "http://x\uff0fy/"}, object{"url": "https://a\u2100b.com/"},
		object{"url": u, "mode": "later"}, object{"url": u, "mode": []string{"now"}}, object{"url": u, "mode": nil},
		object{"url": u, "tv": "garage"}, object{"url": u, "tv": "-t"}, object{"url": u, "tv": 3}, object{"url": u, "tv": false},
		object{"url": u, "start": 30}, object{"url": yt, "start": -1}, object{"url": yt, "start": "30"}, object{"url": yt, "start": true},
		object{"url": yt, "start": 1.5}, object{"url": yt, "start": 1_000_000},
		object{"url": u, "all": "yes"}, object{"url": u, "all": 1}, object{"url": u, "all": true, "tv": "bedroom"},
		object{"url": u, "all": true, "mode": "queue"}, "[1]", "{",
	} {
		t.Logf("cast case %d", i+1)
		j := w.send(body, 400)
		equals(t, j["ok"], false)
		if err, _ := j["error"].(string); err == "" {
			t.Fatalf("empty error for cast case %d", i+1)
		}
	}
	r := w.req("POST", "/cast", "url=https://a/", plus(w.extensionHeaders(), headers{"Content-Type": "text/plain"}))
	equals(t, r.code, 415)
	equals(t, r.head.Get("Access-Control-Allow-Origin"), extension)
	equals(t, len(w.casts()), 0)
}

func TestTheTVList(t *testing.T) {
	w := running(t)
	w.answer(object{"beam tvs --json": []any{
		object{"name": "living", "kind": "lg", "host": "127.0.0.20", "current": true},
		object{"name": "bedroom", "kind": "androidtv"}, object{"kind": "odd"}, "x",
	}})
	h := headers{"Origin": extension, "X-Beam-Token": w.token}
	jsonEqual(t, w.req("GET", "/tvs", nil, h).object(t), successful(object{
		"tvs": []object{{"name": "living", "kind": "lg", "current": true, "can_cast": true}, {"name": "bedroom", "kind": "androidtv", "current": false, "can_cast": true}}, "pinned": "",
	}))
	for _, odd := range []string{"not json", "5"} {
		w.answer(object{"beam tvs --json": odd})
		jsonEqual(t, w.req("GET", "/tvs", nil, h).object(t), object{"ok": false, "error": "rimokon tvs didn't return its usual JSON", "data": nil})
	}
}

// The example for scripts finds the key in the state folder in use, by either name.
func TestTheExampleFindsTheKey(t *testing.T) {
	text, err := os.ReadFile(contract.Repo("extension/README.md"))
	must(t, err)
	header := regexp.MustCompile(`(?m)^curl -H @<\((printf .*)\) \\$`).FindSubmatch(text)
	if header == nil {
		t.Fatal("extension/README.md has no curl example that reads the key")
	}
	for _, c := range []struct {
		name  string
		keys  []string // the folders that have one
		empty string   // a folder without one
		link  bool     // the old name leads to the new one
		want  string
	}{
		{"an upgraded install", []string{"beam"}, "", false, "beam"},
		{"upgraded, with an empty new folder", []string{"beam"}, "rimokon", false, "beam"},
		{"a new install", []string{"rimokon"}, "", false, "rimokon"},
		{"moved", []string{"rimokon"}, "", true, "rimokon"},
		{"both", []string{"beam", "rimokon"}, "", false, "rimokon"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := contract.New(t)
			for _, name := range c.keys {
				must(t, os.MkdirAll(h.Path(".local/state", name), 0o700))
				h.File(".local/state/"+name+"/web-token", "key-of-"+name+"\n", 0o600)
			}
			if c.empty != "" {
				must(t, os.MkdirAll(h.Path(".local/state", c.empty), 0o700))
			}
			if c.link {
				must(t, os.Symlink("rimokon", h.Path(".local/state/beam")))
			}
			h.Run("bash", "-c", string(header[1])).Want(0, "X-Rimokon-Token: key-of-"+c.want+"\nContent-Type: application/json\n", "")
		})
	}
}
