//go:build linux || darwin

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	"github.com/eyadsibai/beam-tv/core/internal/sim/samsung"
	websrv "github.com/eyadsibai/beam-tv/core/internal/web"
)

func (w *remote) guestOwnerHeaders(body object) headers {
	w.t.Helper()
	raw, err := json.Marshal(body)
	must(w.t, err)
	challenge := w.req("GET", "/guest/owner", nil, nil)
	equals(w.t, challenge.code, 200)
	instance := challenge.object(w.t)["data"].(object)["instance"].(string)
	proof, err := websrv.GuestOwnerProof(w.token, instance, raw)
	must(w.t, err)
	return plus(jsonHeader, headers{websrv.GuestOwnerProofHeader: proof})
}
func (w *remote) guestOwnerReq(body object) response {
	return w.req("POST", "/guest/owner", body, w.guestOwnerHeaders(body))
}

func TestGuestPassControlsOneTV(t *testing.T) {
	w := newRemote(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	w.ConfigTOML(fmt.Sprintf("default = 'another'\n[tv.living]\nkind = 'lg'\nhost = %q\nspeaker = 'sound'\n[tv.another]\nkind = 'lg'\nhost = '127.0.0.9'\n[speaker.sound]\nkind = 'sonos'\nhost = '127.0.0.8'\n", sim.Host()))
	w.Beam("-t", "living", "tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	w.start(startWeb{})
	response := w.guestOwnerReq(object{"action": "create", "tv": "living", "expires": "3h", "max_volume": 12})
	equals(t, response.code, 200)
	pass := response.object(t)["data"].(object)
	key := pass["token"].(string)
	id := pass["id"].(string)
	if key == w.token || key == id || key == "" {
		t.Fatal("guest pass shares an administrator credential or identifier")
	}
	w.tokens = append(w.tokens, key)
	link := w.req("GET", "/guest?t="+key, nil, nil)
	equals(t, link.code, http.StatusSeeOther)
	equals(t, link.head.Get("Location"), "/guest")
	for _, part := range []string{"beam_guest=", "HttpOnly", "SameSite=Strict", "Path=/guest"} {
		if !strings.Contains(link.head.Get("Set-Cookie"), part) {
			t.Fatalf("guest cookie is missing %s", part)
		}
	}
	equals(t, link.head.Get("Referrer-Policy"), "no-referrer")
	guest := plus(jsonHeader, headers{"Cookie": strings.Split(link.head.Get("Set-Cookie"), ";")[0]})
	page := w.req("GET", "/guest", nil, guest)
	equals(t, page.code, 200)
	lacks(t, string(page.body), w.token)
	lacks(t, string(page.body), key)
	status := w.req("POST", "/guest/api/status", object{}, guest)
	equals(t, status.code, 200)
	state := status.object(t)["data"].(object)
	equals(t, state["volume"], float64(12))
	for _, name := range []string{"another", "speaker", "apps", "scenes", "cast", "host", "token"} {
		lacks(t, string(status.body), name)
	}
	for _, route := range []string{"/api/power", "/api/sleep", "/api/status", "/api/key", "/api/media", "/api/volume", "/api/scene", "/api/use", "/api/app", "/api/type", "/api/search", "/api/tvsearch", "/api/link", "/api/youtube", "/api/cast", "/api/log", "/cast", "/guest/owner", "/guest/api/power", "/guest/api/app", "/guest/api/link", "/guest/api/cast", "/guest/api/scene", "/guest/api/use"} {
		if code := w.req("POST", route, object{}, guest).code; code != 403 && code != 404 {
			t.Errorf("forbidden route %s returned %d", route, code)
		}
	}
	for _, route := range []string{"/tvs", "/", "/guest/api/events", "/guest/owner"} {
		equals(t, w.req("GET", route, nil, guest).code, 403)
	}
	extensionGuest := plus(jsonHeader, headers{"X-Beam-Token": key, "Origin": extension})
	equals(t, w.req("GET", "/tvs", nil, extensionGuest).code, 403)
	equals(t, w.req("POST", "/cast", object{"url": "https://example.invalid/video"}, extensionGuest).code, 403)
	lacks(t, string(w.req("GET", "/manifest.webmanifest", nil, guest).body), w.token)
	for _, bad := range []object{{"step": "up", "speaker": "sound"}, {"step": "up", "tv": "another"}, {"step": "up", "all": true}, {"step": "up", "mute": false}, {"volume": 100}} {
		equals(t, w.req("POST", "/guest/api/volume", bad, guest).code, 400)
	}
	for _, body := range []object{{"key": "up", "tv": "another"}, {"key": "up", "all": true}, {"key": "power"}, {"key": "volumeup"}, {"key": "up", "hold": 1000}} {
		equals(t, w.req("POST", "/guest/api/key", body, guest).code, 400)
	}
	equals(t, w.req("POST", "/guest/api/key", object{"key": "up"}, guest).object(t)["ok"], true)
	equals(t, w.req("POST", "/guest/api/media", object{"cmd": "pause"}, guest).object(t)["ok"], true)
	var observed lg.State
	sim.State(&observed)
	equals(t, observed.Keys, []string{"UP"})
	equals(t, observed.Media, []string{"pause"})
	equals(t, observed.Prompts, 1)
	equals(t, w.req("POST", "/guest/api/volume", object{"step": "up"}, guest).object(t)["ok"], false)
	equals(t, w.req("POST", "/guest/api/volume", object{"step": "down"}, guest).object(t)["ok"], true)
	equals(t, w.req("POST", "/guest/api/status", object{}, guest).object(t)["data"].(object)["volume"], float64(11))
	listed := w.guestOwnerReq(object{"action": "list"})
	equals(t, listed.code, 200)
	if !strings.Contains(string(listed.body), id) {
		t.Fatal("guest pass list omitted its ID")
	}
	lacks(t, string(listed.body), key)
	equals(t, w.guestOwnerReq(object{"action": "revoke", "id": id}).code, 200)
	equals(t, w.req("POST", "/guest/api/key", object{"key": "up"}, guest).code, 403)
	equals(t, w.req("GET", "/guest", nil, guest).code, 403)
}

func TestGuestExpiryRotationRestartAndChangedBinding(t *testing.T) {
	w := newRemote(t)
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	must(t, os.MkdirAll(w.Path("config/beam/keys"), 0700))
	w.File("config/beam/keys/living.lg-client-key", "fixture-key", 0600)
	w.start(startWeb{})
	mint := func(ttl string) headers {
		t.Helper()
		r := w.guestOwnerReq(object{"action": "create", "tv": "living", "expires": ttl, "max_volume": 40})
		equals(t, r.code, 200)
		key := r.object(t)["data"].(object)["token"].(string)
		w.tokens = append(w.tokens, key)
		return plus(jsonHeader, headers{"Cookie": "beam_guest=" + key})
	}
	page := func(h headers) int { return w.req("GET", "/guest", nil, h).code }
	short := mint("200ms")
	time.Sleep(300 * time.Millisecond)
	equals(t, page(short), 403)
	live := mint("3h")
	equals(t, page(live), 200)
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	equals(t, page(live), 403)
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	equals(t, page(live), 403) // a changed binding permanently ends the pass
	live = mint("3h")
	equals(t, w.Beam("web", "--host", "127.0.0.1", "--port", w.port(), "--new-token").Code, 0)
	w.rememberToken()
	equals(t, page(live), 403)
	live = mint("3h")
	addr := w.address
	w.stop(syscall.SIGINT)
	_, port, _ := strings.Cut(addr, ":")
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n[web]\nport = " + port + "\n")
	w.start(startWeb{address: addr})
	equals(t, page(live), 403)
}

func TestGuestOwnerAndBindingRefusals(t *testing.T) {
	w := newRemote(t)
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.other]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	must(t, os.MkdirAll(w.Path("config/beam/keys"), 0700))
	w.File("config/beam/keys/living.lg-client-key", "fixture-key", 0600)
	w.start(startWeb{})
	create := object{"action": "create", "tv": "living", "expires": "3h", "max_volume": 40}
	for _, h := range []headers{jsonHeader, w.cookie(), plus(jsonHeader, headers{"X-Beam-Token": w.token}), plus(w.guestOwnerHeaders(create), headers{"Origin": "https://example.invalid"}), plus(w.guestOwnerHeaders(create), headers{"Origin": w.baseURL()})} {
		equals(t, w.req("POST", "/guest/owner", create, h).code, 403)
	}
	for _, extra := range []object{{"tv": "liv"}, {"tv": "missing"}, {"tv": "127.0.0.9"}, {"expires": "0s"}, {"max_volume": 101}, {"max_volume": -1}, {"max_volume": 40.5}, {"host": "127.0.0.8"}} {
		equals(t, w.guestOwnerReq(plus(create, extra)).code, 400)
	}
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n[environment]\nLGTV_HOST = '127.0.0.8'\n")
	equals(t, w.guestOwnerReq(create).code, 400)
}

func TestGuestCLIListsAndRevokesAOneTimeLink(t *testing.T) {
	w := newRemote(t)
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	must(t, os.MkdirAll(w.Path("config/beam/keys"), 0700))
	w.File("config/beam/keys/living.lg-client-key", "fixture-key", 0600)
	w.start(startWeb{})
	opts := []string{"web", "--host", "127.0.0.1", "--port", w.port()}
	p := w.Beam(append(append([]string{}, opts...), "--guest", "--tv", "living", "--expires", "3h", "--max-vol", "40")...)
	equals(t, p.Code, 0)
	if !strings.Contains(p.Out, "/guest?t=") {
		t.Fatal("guest link was not printed")
	}
	var token string
	for _, line := range strings.Fields(p.Out) {
		if _, key, ok := strings.Cut(line, "/guest?t="); ok {
			token = key
			break
		}
	}
	if token == "" || token == w.token {
		t.Fatal("guest link is missing or shares admin token")
	}
	w.tokens = append(w.tokens, token)
	listed := w.Beam(append(append([]string{}, opts...), "--guest-list")...)
	equals(t, listed.Code, 0)
	lacks(t, listed.Out, token)
	var id string
	for _, line := range strings.Split(listed.Out, "\n") {
		if strings.Contains(line, "living") {
			id = strings.Fields(line)[0]
			break
		}
	}
	if id == "" {
		t.Fatal("list omitted the guest pass ID")
	}
	equals(t, w.Beam(append(append([]string{}, opts...), "--guest-revoke", id)...).Code, 0)
	equals(t, w.req("GET", "/guest?t="+token, nil, nil).code, 403)
}

func TestGuestRequiresStableIdentity(t *testing.T) {
	w := newRemote(t)
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	w.start(startWeb{})
	body := object{"action": "create", "tv": "living", "expires": "3h", "max_volume": 40}
	for _, kind := range []string{"lg", "samsung", "androidtv", "chromecast", "dlna", "cec"} {
		w.ConfigTOML("[tv.living]\nkind = '" + kind + "'\nhost = '127.0.0.9'\n")
		equals(t, w.guestOwnerReq(body).code, 400)
	}
	w.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	must(t, os.MkdirAll(w.Path("config/beam/keys"), 0700))
	w.File("config/beam/keys/living.lg-client-key", "fixture-key", 0600)
	r := w.guestOwnerReq(body)
	equals(t, r.code, 200)
	token := r.object(t)["data"].(object)["token"].(string)
	w.tokens = append(w.tokens, token)
	cookie := headers{"Cookie": "beam_guest=" + token}
	equals(t, w.req("GET", "/guest", nil, cookie).code, 200)
	w.File("config/beam/keys/living.lg-client-key", "replaced-key", 0600)
	equals(t, w.req("GET", "/guest", nil, cookie).code, 403)
}

func TestGuestForgottenLGPairingCannotSendKeys(t *testing.T) {
	w := newRemote(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	w.ConfigTOML(fmt.Sprintf("[tv.living]\nkind = 'lg'\nhost = %q\n", sim.Host()))
	equals(t, w.Beam("-t", "living", "tv", "vol").Code, 0)
	w.start(startWeb{})
	r := w.guestOwnerReq(object{"action": "create", "tv": "living", "expires": "3h", "max_volume": 40})
	equals(t, r.code, 200)
	key := r.object(t)["data"].(object)["token"].(string)
	w.tokens = append(w.tokens, key)
	guest := plus(jsonHeader, headers{"Cookie": "beam_guest=" + key})
	sim.Set(object{"forget": true, "clear": true, "pairing": "deny"})
	equals(t, w.req("POST", "/guest/api/key", object{"key": "up"}, guest).code, 403)
	var state lg.State
	sim.State(&state)
	if len(state.Keys) != 0 || state.Paired != 0 {
		t.Fatal("guest applied a key or paired after its TV forgot the key")
	}
	equals(t, w.req("GET", "/guest", nil, guest).code, 403)
}

func TestGuestSamsungVerifiesRecordedIdentity(t *testing.T) {
	w := newRemote(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
	var state samsung.State
	sim.State(&state)
	w.ConfigTOML(fmt.Sprintf("[tv.living]\nkind = 'samsung'\nhost = %q\nmac = %q\n", sim.Host(), state.MAC))
	equals(t, w.Beam("-t", "living", "tv", "pair").Code, 0)
	w.start(startWeb{})
	r := w.guestOwnerReq(object{"action": "create", "tv": "living", "expires": "3h", "max_volume": 40})
	equals(t, r.code, 200)
	key := r.object(t)["data"].(object)["token"].(string)
	w.tokens = append(w.tokens, key)
	guest := plus(jsonHeader, headers{"Cookie": "beam_guest=" + key})
	equals(t, w.req("POST", "/guest/api/key", object{"key": "up"}, guest).object(t)["ok"], true)
	sim.State(&state)
	if len(state.Keys) != 1 {
		t.Fatalf("expected exactly one guest key, got %d", len(state.Keys))
	}
	sim.Set(object{"garbled": "no_device", "clear": true})
	equals(t, w.req("POST", "/guest/api/key", object{"key": "up"}, guest).code, 403)
	sim.State(&state)
	if len(state.Keys) != 0 {
		t.Fatal("guest redirected to a different identity")
	}
}

func TestGuestOwnerProofCannotReplayAfterRestart(t *testing.T) {
	w := newRemote(t)
	w.start(startWeb{})
	body := object{"action": "list"}
	proof := w.guestOwnerHeaders(body)
	equals(t, w.req("POST", "/guest/owner", body, proof).code, 200)
	addr := w.address
	w.stop(syscall.SIGINT)
	w.ConfigTOML(config + "[web]\nport = " + w.port() + "\n")
	w.start(startWeb{address: addr})
	equals(t, w.req("POST", "/guest/owner", body, proof).code, 403)
	equals(t, w.guestOwnerReq(body).code, 200)
}
