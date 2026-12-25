//go:build linux || darwin

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	server "github.com/eyadsibai/rimokon/core/internal/web"
)

// owner is what rimokon web --guest... sends, with its proof of the link's key.
func (w *remote) owner(body object) response {
	w.t.Helper()
	data, err := json.Marshal(body)
	must(w.t, err)
	return w.req("POST", "/guest/owner", string(data), w.proof(w.token, data))
}

func (w *remote) proof(key string, body []byte) headers {
	w.t.Helper()
	asked := w.req("GET", "/guest/owner", nil, nil)
	equals(w.t, asked.code, 200)
	word := asked.object(w.t)["data"].(object)["challenge"].(string)
	return plus(jsonHeader, headers{server.GuestProofHeader: server.GuestProof(key, word, body)})
}

// guest is a phone that has opened a new guest link.
type guest struct {
	*remote
	id, key string
	head    headers
}

func (w *remote) guest(expires string, most int) guest {
	w.t.Helper()
	r := w.owner(object{"action": "create", "tv": "living", "expires": expires, "max_volume": most})
	if r.code != 200 {
		w.t.Fatalf("no link: %d %s", r.code, r.body)
	}
	made := r.object(w.t)["data"].(object)
	g := guest{w, made["id"].(string), made["key"].(string), nil}
	w.tokens = append(w.tokens, g.key)
	g.head = plus(jsonHeader, headers{"Cookie": "rimokon_guest=" + g.key})
	return g
}

func (g guest) press(action string, body object) response {
	g.t.Helper()
	return g.req("POST", "/guest/api/"+action, body, g.head)
}

func (g guest) does(action string, body object) object {
	g.t.Helper()
	r := g.press(action, body)
	equals(g.t, r.code, 200)
	return r.object(g.t)
}

// over is that every way in is closed to the guest.
func (g guest) over(why string) {
	g.t.Helper()
	for what, code := range map[string]int{
		"the page":   g.req("GET", "/guest", nil, g.head).code,
		"the link":   g.req("GET", "/guest?t="+g.key, nil, nil).code,
		"the status": g.press("status", object{}).code,
		"a key":      g.press("key", object{"key": "up"}).code,
		"playback":   g.press("media", object{"cmd": "pause"}).code,
		"the volume": g.press("volume", object{"step": "down"}).code,
	} {
		if code != 403 {
			g.t.Errorf("%s: %s answers %d", why, what, code)
		}
	}
}

// touched is what of the TV a guest could have changed.
type touched struct {
	Power, App, Text string
	Volume           int
	Muted            bool
	Keys, Media      []string
	Launches, Toasts int
	Prompts          int
}

func now(sim *contract.Sim) touched {
	var s lg.State
	sim.State(&s)
	return touched{s.Power, s.App, s.Text, s.Volume, s.Muted, s.Keys, s.Media, len(s.Launches), len(s.Toasts), s.Prompts}
}

// living is a paired LG TV, at volume 12, and rimokon web for it, a second TV and a speaker.
func living(t *testing.T, more string) (*remote, *contract.Sim) {
	t.Helper()
	w := newRemote(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	w.ConfigTOML(fmt.Sprintf("default = 'other'\n[tv.living]\nkind = 'lg'\nhost = %q\nspeaker = 'sound'\n"+
		"[tv.other]\nkind = 'lg'\nhost = '127.0.0.9'\n[speaker.sound]\nkind = 'sonos'\nhost = '127.0.0.8'\n", sim.Host()) + more)
	equals(t, w.Beam("-t", "living", "tv", "vol").Code, 0)
	w.start(startWeb{})
	return w, sim
}

func TestWhatAGuestMayDo(t *testing.T) {
	w, sim := living(t, "")
	g := w.guest("3h", 40)
	if g.key == w.token || len(g.key) < 40 || g.id == g.key {
		t.Fatal("the guest's key isn't its own")
	}
	link := w.req("GET", "/guest?t="+g.key, nil, nil)
	equals(t, link.code, http.StatusSeeOther)
	equals(t, link.head.Get("Location"), "/guest")
	equals(t, link.head.Get("Referrer-Policy"), "no-referrer")
	cookie := link.head.Get("Set-Cookie")
	for _, part := range []string{"rimokon_guest=" + g.key, "HttpOnly", "SameSite=Lax", "Path=/guest", "Expires="} {
		if !strings.Contains(cookie, part) {
			t.Errorf("the cookie has no %s", strings.Split(part, "=")[0])
		}
	}
	page := w.req("GET", "/guest", nil, g.head)
	equals(t, page.code, 200)
	contains(t, page.head.Get("Content-Security-Policy"), "default-src 'none'")
	lacks(t, string(page.body), w.token)
	lacks(t, string(page.body), g.key)

	status := g.does("status", object{})["data"].(object)
	for name, want := range (object{"tv": "living", "max_volume": 40.0, "volume": 12.0, "muted": false, "answers": true, "can_keys": true, "can_media": true, "can_level": true}) {
		equals(t, status[name], want)
	}
	equals(t, len(status), 9) // and when it ends: nothing else of the home
	for _, key := range []string{"up", "down", "left", "right", "ok", "back"} {
		equals(t, g.does("key", object{"key": key})["ok"], true)
	}
	equals(t, now(sim).Keys, []string{"UP", "DOWN", "LEFT", "RIGHT", "ENTER", "BACK"})
	for _, cmd := range []string{"play", "pause", "stop", "ff", "rew"} {
		equals(t, g.does("media", object{"cmd": cmd})["ok"], true)
	}
	equals(t, now(sim).Media, []string{"play", "pause", "stop", "fastForward", "rewind"})
	equals(t, g.does("volume", object{"step": "up"})["data"].(object)["volume"], 13.0)
	equals(t, g.does("volume", object{"step": "down"})["data"].(object)["volume"], 12.0)
	equals(t, g.does("volume", object{"mute": true})["data"].(object)["muted"], true)
	equals(t, g.does("volume", object{"mute": false})["data"].(object)["muted"], false)
}

func TestWhatAGuestMayNot(t *testing.T) {
	w, sim := living(t, "[volume_limits]\ntimezone = 'UTC'\n[volume_limits.tv.living]\napp_startup = {netflix = 60}\n")
	w.scene("loud")
	g := w.guest("3h", 40)
	before := now(sim)

	type ask struct {
		method, path string
		body         any
	}
	web := object{"url": "https://example.com/video.mp4"}
	refused := map[string][]ask{
		"power":                  {{"POST", "/api/power", object{"on": false}}, {"POST", "/guest/api/power", object{"on": false}}, {"POST", "/guest/api/key", object{"key": "power"}}, {"POST", "/api/sleep", object{"cancel": true}}},
		"another TV":             {{"POST", "/api/use", object{"tv": "other"}}, {"POST", "/guest/api/use", object{"tv": "other"}}, {"POST", "/guest/api/key", object{"key": "up", "tv": "other"}}, {"POST", "/guest/api/key", object{"key": "up", "all": true}}, {"POST", "/guest/api/status", object{"tv": "other"}}, {"GET", "/tvs", nil}},
		"a speaker":              {{"POST", "/guest/api/volume", object{"step": "up", "speaker": "sound"}}, {"POST", "/guest/api/volume", object{"step": "up", "source": "speaker"}}, {"POST", "/guest/api/media", object{"cmd": "pause", "source": "speaker"}}},
		"a scene":                {{"POST", "/api/scene", object{"name": "loud"}}, {"POST", "/guest/api/scene", object{"name": "loud"}}},
		"a saved show":           {{"POST", "/api/show", object{"name": "movie", "tv": "living"}}, {"POST", "/guest/api/show", object{"name": "movie", "tv": "living"}}},
		"an app":                 {{"POST", "/api/app", object{"app": "netflix"}}, {"POST", "/guest/api/app", object{"app": "netflix"}}},
		"an input":               {{"POST", "/api/inputs", object{}}, {"POST", "/guest/api/inputs", object{}}, {"POST", "/guest/api/input", object{"input": "HDMI_1"}}},
		"a video or a link":      {{"POST", "/api/link", web}, {"POST", "/guest/api/link", web}, {"POST", "/api/youtube", object{"id": "dQw4w9WgXcQ"}}, {"POST", "/guest/api/youtube", object{"id": "dQw4w9WgXcQ"}}},
		"casting":                {{"POST", "/cast", web}, {"POST", "/api/cast", object{"cmd": "stop"}}, {"POST", "/guest/api/cast", object{"cmd": "stop"}}, {"POST", "/guest/cast", web}},
		"typing":                 {{"POST", "/api/type", object{"text": "hello"}}, {"POST", "/guest/api/type", object{"text": "hello"}}, {"POST", "/api/search", object{"q": "cats"}}, {"POST", "/api/tvsearch", object{"q": "cats"}}},
		"other keys":             {{"POST", "/api/key", object{"key": "up"}}, {"POST", "/guest/api/key", object{"key": "home"}}, {"POST", "/guest/api/key", object{"key": "menu"}}, {"POST", "/guest/api/key", object{"key": "info"}}, {"POST", "/guest/api/key", object{"key": "volumeup"}}, {"POST", "/guest/api/key", object{"key": "UP"}}, {"POST", "/guest/api/key", object{"key": []string{"up"}}}, {"POST", "/guest/api/key", object{}}},
		"a held or repeated key": {{"POST", "/guest/api/key", object{"key": "up", "hold": 1000}}, {"POST", "/guest/api/key", object{"key": "up", "times": 50}}, {"POST", "/guest/api/volume", object{"step": "down", "times": 50}}},
		"a level":                {{"POST", "/api/volume", object{"step": "up"}}, {"POST", "/guest/api/volume", object{"volume": 100}}, {"POST", "/guest/api/volume", object{"to": 100}}, {"POST", "/guest/api/volume", object{"step": "100"}}, {"POST", "/guest/api/volume", object{"step": "up", "mute": false}}, {"POST", "/guest/api/volume", object{"mute": "false"}}, {"POST", "/guest/api/volume", object{}}},
		"other playback":         {{"POST", "/api/media", object{"cmd": "pause"}}, {"POST", "/guest/api/media", object{"cmd": "next"}}},
		"the home's status":      {{"POST", "/api/status", object{}}, {"GET", "/", nil}, {"GET", "/?t=" + g.key, nil}},
		"the log":                {{"POST", "/api/log", object{"message": "x"}}, {"POST", "/guest/api/log", object{"message": "x"}}},
		"making or ending links": {{"POST", "/guest/owner", object{"action": "create", "tv": "living", "expires": "9h", "max_volume": 100}}, {"POST", "/guest/owner", object{"action": "list"}}, {"GET", "/guest/owner", nil}},
	}
	for kind, asks := range refused {
		for _, a := range asks {
			for who, head := range map[string]headers{
				"the cookie":                    g.head,
				"its key as the owner's cookie": plus(g.head, headers{"Cookie": "beam_web=" + g.key + "; rimokon_guest=" + g.key}),
				"its key as the owner's header": plus(g.head, headers{"X-Rimokon-Token": g.key}),
			} {
				r := w.req(a.method, a.path, a.body, head)
				if r.code != 400 && r.code != 403 && r.code != 404 {
					t.Errorf("%s, with %s: %s %s answers %d", kind, who, a.method, a.path, r.code)
				}
				for _, private := range []string{w.token, "other", "sound", sim.Host()} {
					if strings.Contains(string(r.body), private) {
						t.Errorf("%s: the answer of %s has %s in it", kind, a.path, map[bool]string{true: "the owner's key", false: private}[private == w.token])
					}
				}
			}
		}
	}
	// Pages anyone may have don't hand a guest the owner's key
	lacks(t, string(w.req("GET", "/manifest.webmanifest", nil, g.head).body), w.token)
	lacks(t, string(w.req("GET", "/send", nil, g.head).body), w.token)
	// Nor may another site press for a guest, or a form
	for what, head := range map[string]headers{
		"another site": plus(g.head, headers{"Origin": "https://example.com"}),
		"an extension": plus(g.head, headers{"Origin": extension}),
		"a form":       plus(g.head, headers{"Content-Type": "text/plain"}),
	} {
		if code := w.req("POST", "/guest/api/key", object{"key": "up"}, head).code; code != 403 && code != 415 {
			t.Errorf("%s: %d", what, code)
		}
	}
	equals(t, w.req("POST", "/guest/api/key?tv=other", object{"key": "up"}, g.head).code, 415)
	equals(t, now(sim), before)
}

// Each way that anything in Rimokon has to make the TV louder, tried by a guest.
func TestAGuestsVolumeLimit(t *testing.T) {
	const most = 14
	w, sim := living(t, "[volume_limits]\ntimezone = 'UTC'\n[volume_limits.tv.living]\napp_startup = {netflix = 60}\n")
	w.scene("loud")
	// An app's startup volume goes to the linked speaker, when there is one
	w.ConfigTOML(strings.Replace(read(t, w.Path("config/beam/config.toml")), "speaker = 'sound'\n", "", 1))
	w.File("config/beam/scenes/loud", "tv vol 60\n", 0o600)
	g := w.guest("3h", most)
	level := func(why string, want int) {
		t.Helper()
		if at := now(sim).Volume; at != want {
			t.Fatalf("%s: the volume is %d, want %d", why, at, want)
		}
	}
	for want := 13; want <= most; want++ {
		equals(t, g.does("volume", object{"step": "up"})["ok"], true)
		level("a step below the limit", want)
	}
	for range 3 {
		r := g.does("volume", object{"step": "up"})
		equals(t, r["ok"], false)
		contains(t, r["error"].(string), "louder than this link may go")
	}
	level("steps at the limit", most)

	for _, body := range []object{{"volume": 60}, {"level": 60}, {"to": 60}, {"step": 60}, {"step": "up", "times": 9}, {"step": "up", "max_volume": 100}} {
		equals(t, g.press("volume", body).code, 400)
	}
	level("a level", most)
	for _, key := range []string{"volumeup", "VOLUMEUP", "mute"} {
		equals(t, g.press("key", object{"key": key}).code, 400)
	}
	level("the volume keys", most)

	// The scene and the app do turn it up for the owner, and a guest gets to neither
	for _, path := range []string{"/api/scene", "/guest/api/scene"} {
		equals(t, w.req("POST", path, object{"name": "loud"}, g.head).code, 403)
	}
	level("a scene", most)
	for _, path := range []string{"/api/app", "/guest/api/app"} {
		equals(t, w.req("POST", path, object{"app": "netflix"}, g.head).code, 403)
	}
	level("an app's startup volume", most)
	equals(t, now(sim).Launches, 0)
	equals(t, w.Beam("-t", "living", "loud").Code, 0)
	level("the owner's scene", 60)
	equals(t, w.Beam("-t", "living", "tv", "vol", "20").Code, 0)
	equals(t, w.Beam("-t", "living", "tv", "app", "netflix").Code, 0)
	level("the owner's app", 60)

	// The owner has turned it up, and muted it: a guest can't bring that back, only turn it down
	sim.Set(object{"muted": true})
	equals(t, g.does("volume", object{"mute": false})["ok"], false)
	equals(t, now(sim).Muted, true)
	equals(t, g.does("volume", object{"step": "up"})["ok"], false)
	level("a step above the limit", 60)
	equals(t, g.does("volume", object{"step": "down"})["ok"], true)
	level("a step down", 59)

	// A TV that doesn't say its volume isn't turned up either
	sim.Set(object{"volume": 10, "muted": true, "errors": object{"ssap://audio/getVolume": "401 insufficient permissions"}})
	equals(t, g.does("volume", object{"step": "up"})["ok"], false)
	equals(t, g.does("volume", object{"mute": false})["ok"], false)
	level("an unknown level", 10)
	equals(t, now(sim).Muted, true)
}

// The settings' own limit still counts for a guest whose link would allow more.
func TestAGuestInQuietHours(t *testing.T) {
	w, sim := living(t, "[volume_limits]\ntimezone = 'UTC'\n[volume_limits.tv.living]\n"+
		"quiet_hours = [{from = '00:00', to = '12:00', max = 13}, {from = '12:00', to = '00:00', max = 13}]\n")
	g := w.guest("3h", 40)
	equals(t, g.does("volume", object{"step": "up"})["ok"], true)
	equals(t, g.does("volume", object{"step": "up"})["ok"], false)
	equals(t, now(sim).Volume, 13)
}

func TestWhenAGuestLinkEnds(t *testing.T) {
	w, sim := living(t, "")
	before := now(sim)
	conf := read(t, w.Path("config/beam/config.toml"))

	short, long := w.guest("1s", 40), w.guest("3h", 40)
	equals(t, w.req("GET", "/guest", nil, short.head).code, 200)
	time.Sleep(1100 * time.Millisecond)
	short.over("expired")
	equals(t, w.req("GET", "/guest", nil, long.head).code, 200)

	ended := w.guest("3h", 40)
	equals(t, w.owner(object{"action": "revoke", "id": ended.id}).code, 200)
	ended.over("ended by the owner")
	equals(t, w.req("GET", "/guest", nil, long.head).code, 200) // only that one
	equals(t, w.owner(object{"action": "revoke", "id": ended.id}).code, 404)

	w.ConfigTOML(strings.Replace(conf, sim.Host(), "127.0.0.9", 1))
	long.over("another address")
	w.ConfigTOML(conf)
	long.over("another address, and back")

	repaired := w.guest("3h", 40)
	key := w.Path("config/beam/keys/living.lg-client-key")
	was := read(t, key)
	w.File("config/beam/keys/living.lg-client-key", "another", 0o600)
	repaired.over("paired anew")
	w.File("config/beam/keys/living.lg-client-key", was, 0o600)

	saving := w.guest("3h", 40)
	w.ConfigTOML("")
	equals(t, saving.press("key", object{"key": "up"}).code, 503) // as an editor leaves it for a moment
	w.ConfigTOML(conf)
	equals(t, w.req("GET", "/guest", nil, saving.head).code, 200)

	forgotten := w.guest("3h", 40)
	equals(t, w.Beam("web", "--host", "127.0.0.1", "--port", w.port(), "--new-token").Code, 0)
	w.rememberToken()
	forgotten.over("a new link for the owner")

	restarted := w.guest("3h", 40)
	address := w.address
	_, port, _ := strings.Cut(address, ":")
	w.stop(syscall.SIGINT)
	w.proc = w.Home.Start("web", "--host", "127.0.0.1", "--port", port)
	w.proc.CloseInput()
	w.comesUp()
	equals(t, w.address, address)
	restarted.over("rimokon web restarted")
	equals(t, string(w.owner(object{"action": "list"}).body), `{"data":[],"error":"","ok":true}`)
	equals(t, now(sim), before)
}

// What's on its way to a slow TV when the link ends isn't sent after that.
func TestAGuestLinkEndsMidway(t *testing.T) {
	for name, end := range map[string]func(*remote, guest){
		"ended":    func(w *remote, g guest) { w.owner(object{"action": "revoke", "id": g.id}) },
		"new link": func(w *remote, _ guest) { w.Beam("web", "--host", "127.0.0.1", "--port", w.port(), "--new-token") },
	} {
		t.Run(name, func(t *testing.T) {
			w, sim := living(t, "")
			g := w.guest("3h", 40)
			sim.Set(object{"unanswered": []string{"ssap://audio/getVolume"}})
			done := make(chan int, 1)
			go func() { done <- g.press("volume", object{"step": "up"}).code }()
			time.Sleep(500 * time.Millisecond) // it's waiting for the TV to say its volume
			end(w, g)
			sim.Set(object{"unanswered": []string{}})
			select {
			case code := <-done:
				equals(t, code, 403)
			case <-time.After(5 * time.Second):
				t.Fatal("the press goes on")
			}
			equals(t, now(sim).Volume, 12)
			w.rememberToken()
		})
	}
}

func TestOnlyTheOwnerMakesLinks(t *testing.T) {
	w, _ := living(t, "")
	create := object{"action": "create", "tv": "living", "expires": "3h", "max_volume": 40}
	data, err := json.Marshal(create)
	must(t, err)
	used := w.proof(w.token, data)
	equals(t, w.req("POST", "/guest/owner", string(data), used).code, 200)
	list := []byte(`{"action":"list"}`)
	for what, r := range map[string]response{
		"no proof":            w.req("POST", "/guest/owner", create, jsonHeader),
		"the owner's cookie":  w.req("POST", "/guest/owner", create, w.cookie()),
		"the owner's header":  w.req("POST", "/guest/owner", create, plus(jsonHeader, headers{"X-Rimokon-Token": w.token})),
		"a proof used before": w.req("POST", "/guest/owner", string(data), used),
		"another key":         w.req("POST", "/guest/owner", string(data), w.proof("nobody", data)),
		"another body":        w.req("POST", "/guest/owner", string(data), w.proof(w.token, list)),
		"a word of its own":   w.req("POST", "/guest/owner", string(data), plus(jsonHeader, headers{server.GuestProofHeader: server.GuestProof(w.token, "mine", data)})),
		"a web page":          w.req("POST", "/guest/owner", string(data), plus(w.proof(w.token, data), headers{"Origin": "http://" + w.address})),
		"a browser":           w.req("POST", "/guest/owner", string(data), plus(w.proof(w.token, data), headers{"Cookie": "beam_web=" + w.token})),
	} {
		if r.code != 403 {
			t.Errorf("%s: %d", what, r.code)
		}
	}
	for what, change := range map[string]object{
		"part of a name": {"tv": "liv"}, "no such TV": {"tv": "nope"}, "an address": {"tv": "127.0.0.9"}, "no TV": {"tv": ""},
		"no pairing": {"tv": "other"}, "no time": {"expires": "0s"}, "time gone by": {"expires": "-1h"}, "not a time": {"expires": "soon"},
		"too loud": {"max_volume": 101}, "below nothing": {"max_volume": -1}, "half a step": {"max_volume": 40.5}, "a word": {"max_volume": "40"},
	} {
		if r := w.owner(plus(create, change)); r.code != 400 {
			t.Errorf("%s: %d %s", what, r.code, r.body)
		}
	}
}

func TestGuestCommands(t *testing.T) {
	w, _ := living(t, "")
	at := []string{"web", "--host", "127.0.0.1", "--port", w.port()}
	web := func(args ...string) *contract.Result { return w.Beam(append(slices.Clone(at), args...)...) }
	web("--guest-list").Want(0, "no guest links\n", "")
	made := web("--guest", "--tv", "living", "--expires", "3h", "--max-vol", "40")
	equals(t, made.Code, 0)
	link := regexp.MustCompile(`http://` + regexp.QuoteMeta(w.address) + `(/guest\?t=([\w-]+))`).FindStringSubmatch(made.Out)
	if link == nil {
		t.Fatal("no link")
	}
	w.tokens = append(w.tokens, link[2])
	contains(t, made.Out, "living, volume up to 40, until ")
	lacks(t, made.Out, w.token)
	equals(t, w.req("GET", link[1], nil, nil).code, 303)
	listed := web("--guest-list")
	equals(t, listed.Code, 0)
	lacks(t, listed.Out, link[2]) // it's shown only once
	row := regexp.MustCompile(`^(g[0-9a-f]{8})  living, volume up to 40, until [^\n]+\n$`).FindStringSubmatch(listed.Out)
	if row == nil {
		t.Fatalf("the list is %q", listed.Out)
	}
	contains(t, made.Out, "--guest-revoke "+row[1]+"\n")
	web("--guest-revoke", row[1]).Want(0, "the guest link has ended\n", "")
	equals(t, w.req("GET", link[1], nil, nil).code, 403)
	web("--guest-revoke", row[1]).Want(1, "", "beam: no guest link has that ID; rimokon web --guest-list shows them\n")
	web("--guest", "--tv", "nope", "--expires", "3h", "--max-vol", "40").Want(1, "", "beam: no TV has that name; rimokon tvs lists them\n")

	const usage = "usage: rimokon web [-h] [--host HOST] [--port PORT] [--new-token]\nbeam web: error: "
	for args, why := range map[string]string{
		"--guest":              "--guest needs --tv, --expires and --max-vol",
		"--guest --tv living":  "--guest needs --tv, --expires and --max-vol",
		"--max-vol 40":         "--tv, --expires and --max-vol go with --guest",
		"--guest-list --tv x":  "--tv, --expires and --max-vol go with --guest",
		"--guest --guest-list": "--guest, --guest-list and --guest-revoke are for one at a time",
		"--guest --tv living --expires never --max-vol 40": "argument --expires: give a time such as 3h or 90m",
		"--guest --tv living --expires 3h --max-vol 101":   "argument --max-vol: must be 0 to 100",
		"--guest-revoke":           "argument --guest-revoke: expected one argument",
		"--guest-list --new-token": "--new-token ends every guest link; run it by itself",
	} {
		web(strings.Fields(args)...).Want(2, "", usage+why+"\n")
	}
	w.stop(syscall.SIGINT)
	web("--guest-list").Want(1, "", "beam: rimokon web isn't running here; start it first (and give the same --host and --port, if any)\n")
}

// Another TV that has taken the address gets nothing, nor one that has forgotten its pairing, which
// isn't made to ask for a new one.
func TestAGuestStaysWithTheTV(t *testing.T) {
	t.Run("forgotten", func(t *testing.T) {
		w, sim := living(t, "")
		g := w.guest("3h", 40)
		sim.Set(object{"forget": true, "clear": true, "pairing": "deny"})
		equals(t, g.press("key", object{"key": "up"}).code, 403)
		equals(t, len(now(sim).Keys), 0)
		g.over("the TV has forgotten its pairing")
	})
	t.Run("another", func(t *testing.T) {
		w := newRemote(t)
		sim := contract.NewSim(t, func() (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
		})
		var s samsung.State
		sim.State(&s)
		conf := func(mac string) {
			w.ConfigTOML(fmt.Sprintf("[tv.living]\nkind = 'samsung'\nhost = %q\nmac = %q\n", sim.Host(), mac))
		}
		conf(s.MAC)
		equals(t, w.Beam("-t", "living", "tv", "pair").Code, 0)
		w.start(startWeb{})
		g := w.guest("3h", 40)
		equals(t, g.does("key", object{"key": "up"})["ok"], true)
		sim.State(&s)
		equals(t, len(s.Keys), 1)
		conf("02:00:00:00:00:99")
		g.over("another TV in the settings")
	})
}

// What's learned while a guest uses a TV is saved for that TV, not for the default one.
func TestAGuestsTVKeepsItsOwnAddress(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	for kind, start := range map[string]func() (contract.Simulator, error){
		"lg": func() (contract.Simulator, error) {
			return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
		},
		"samsung": func() (contract.Simulator, error) {
			return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
		},
	} {
		t.Run(kind, func(t *testing.T) {
			w := newRemote(t)
			sim := contract.NewSim(t, start)
			const other = "[tv.other]\nkind = '%s'\nhost = '127.0.0.9'\n"
			w.ConfigTOML(fmt.Sprintf("default = 'other'\n[tv.living]\nkind = '%s'\nhost = '%s'\n"+other, kind, sim.Host(), kind))
			equals(t, w.Beam("-t", "living", "tv", "pair").Code, 0)
			w.ConfigTOML(fmt.Sprintf("default = 'other'\n[tv.living]\nkind = '%s'\nhost = '%s'\n"+other, kind, sim.Host(), kind))
			w.start(startWeb{})
			g := w.guest("3h", 40)
			equals(t, g.does("key", object{"key": "up"})["ok"], true)
			g.does("status", object{})
			contains(t, read(t, w.Path("config/beam/config.toml")), fmt.Sprintf(other, kind))
		})
	}
}
