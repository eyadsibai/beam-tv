//go:build linux || darwin

package web

import (
	"slices"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// did is the one command that do ran, or none.
func (w *remote) did(do func() response) (response, []call) {
	w.t.Helper()
	before := len(w.commands())
	r := do()
	return r, w.commands()[before:]
}

func (w *remote) action(name string, body object) response {
	return w.req("POST", "/api/"+name, body, plus(w.cookie(), jsonHeader))
}

func TestTheLinksThatEveryClientIsGiven(t *testing.T) {
	w := running(t)
	for _, l := range contract.ClientLinks {
		for _, way := range []struct {
			name  string
			takes bool
			do    func() response
		}{
			{"/cast", l.Send, func() response { return w.req("POST", "/cast", object{"url": l.Link}, w.extensionHeaders()) }},
			{"Play link", l.Page, func() response { return w.action("link", object{"url": l.Link}) }},
		} {
			r, ran := w.did(way.do)
			if !way.takes {
				if r.code != 400 || len(ran) != 0 {
					t.Errorf("%s took %q: %d, ran %q", way.name, l.Link, r.code, ran)
				}
				continue
			}
			if r.code != 200 || len(ran) != 1 || ran[0].Argv[len(ran[0].Argv)-1] != "--stdin" || ran[0].In == "" {
				t.Errorf("%s with %q: %d, ran %q, want one command with the link on its stdin", way.name, l.Link, r.code, ran)
			}
		}
	}
	for _, l := range contract.YouTubeLinks {
		r, ran := w.did(func() response {
			return w.req("POST", "/cast", object{"url": l.Link, "start": 30}, w.extensionHeaders())
		})
		if (r.code == 200) != l.Start || (len(ran) == 1) != l.Start {
			t.Errorf("a start for %q: %d, ran %q", l.Link, r.code, ran)
		}
	}
	for _, id := range contract.NotVideoIDs {
		if r, ran := w.did(func() response { return w.action("youtube", object{"id": id}) }); r.code != 400 || len(ran) != 0 {
			t.Errorf("the id %q: %d, ran %q", id, r.code, ran)
		}
	}
}

func TestTheTextsThatEveryClientIsGiven(t *testing.T) {
	w := running(t)
	w.tv("living", "samsung") // no pipe: text goes to a command
	w.action("status", object{})
	for _, text := range contract.PrivateTexts {
		for name, body := range map[string]object{"type": {"text": text}, "search": {"q": text}, "tvsearch": {"q": text}} {
			r, ran := w.did(func() response { return w.action(name, body) })
			if r.code != 200 || len(ran) != 1 || ran[0].In != text+"\n" || !slices.Contains(ran[0].Argv, "--stdin") {
				t.Errorf("%s: %d, ran %q, want the text on a command's stdin", name, r.code, ran)
			}
		}
	}
	for _, text := range contract.ControlLines {
		for name, body := range map[string]object{"type": {"text": text}, "search": {"q": text}, "tvsearch": {"q": text}} {
			if r, ran := w.did(func() response { return w.action(name, body) }); r.code != 400 || len(ran) != 0 {
				t.Errorf("%s took %q: %d, ran %q", name, text, r.code, ran)
			}
		}
	}
}

func TestTheTVsThatArent(t *testing.T) {
	w := running(t)
	for _, tv := range contract.NotTVs("bedroom") {
		for name, do := range map[string]func() response{
			"/cast": func() response {
				return w.req("POST", "/cast", object{"url": "https://example.com/v.mp4", "tv": tv}, w.extensionHeaders())
			},
			"use": func() response { return w.action("use", object{"tv": tv}) },
		} {
			if r, ran := w.did(do); r.code != 400 || len(ran) != 0 {
				t.Errorf("%s took the TV %q: %d, ran %q", name, tv, r.code, ran)
			}
		}
	}
}

// Another site is refused with the right key and cookies too.
func TestOtherSites(t *testing.T) {
	w, sim := living(t, "")
	g := w.guest("3h", 40)
	before := now(sim)
	for _, site := range contract.OtherSites {
		from := headers{"Origin": site}
		signed := plus(plus(w.cookie(), headers{"X-Rimokon-Token": w.token}), from)
		for name, code := range map[string]int{
			"/cast":    w.req("POST", "/cast", object{"url": "https://example.com/v.mp4"}, plus(signed, jsonHeader)).code,
			"/tvs":     w.req("GET", "/tvs", nil, signed).code,
			"a guest":  g.req("POST", "/guest/api/key", object{"key": "up"}, plus(g.head, from)).code,
			"an owner": w.req("POST", "/guest/owner", `{"action":"list"}`, plus(w.proof(w.token, []byte(`{"action":"list"}`)), from)).code,
		} {
			if code != 403 {
				t.Errorf("%s answers %q with %d", name, site, code)
			}
		}
	}
	equals(t, now(sim), before)
}

func TestWithoutTheKey(t *testing.T) {
	w, sim := living(t, "")
	g := w.guest("3h", 40)
	before := now(sim)
	for _, key := range append(contract.NotKeys(w.token), "", g.key) {
		for name, r := range map[string]response{
			"/cast from the extension": w.req("POST", "/cast", object{"url": "https://example.com/v.mp4"},
				plus(jsonHeader, headers{"Origin": extension, "X-Rimokon-Token": key})),
			"the page's cookie": w.req("POST", "/api/key", object{"key": "up"}, plus(jsonHeader, headers{"Cookie": "beam_web=" + key})),
			"the list of TVs":   w.req("GET", "/tvs", nil, headers{"X-Rimokon-Token": key}),
		} {
			if r.code != 403 {
				t.Errorf("%s: a wrong key is answered with %d", name, r.code)
			}
		}
	}
	for _, key := range append(contract.NotKeys(g.key), "", w.token) {
		r := g.req("POST", "/guest/api/key", object{"key": "up"}, plus(jsonHeader, headers{"Cookie": "rimokon_guest=" + key}))
		if r.code != 403 {
			t.Errorf("a guest with a wrong key is answered with %d", r.code)
		}
	}
	equals(t, now(sim), before)
}
