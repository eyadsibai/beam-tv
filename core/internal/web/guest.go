package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pair"
)

//go:embed guest.html
var guestPage []byte

const guestCookie = "beam_guest"

// Guest passes contain only a digest of their bearer credential. They are bound to
// the effective TV record, never resolved by prefix, kind, or the current selection.
type guestPass struct {
	ID        string    `json:"id"`
	TV        string    `json:"tv"`
	Expires   time.Time `json:"expires"`
	MaxVolume int       `json:"max_volume"`
	binding   [32]byte
	ctx       context.Context
	cancel    context.CancelFunc
}

type guestBook struct {
	mu            sync.Mutex
	closed        bool
	admin         [32]byte
	passes        map[[32]byte]*guestPass
	ownerNonces   map[[32]byte]time.Time
	ownerInstance string
	// Serialize guest device effects, including read-before-write volume checks,
	// across all passes. A canceled queued request never acquires permission to act.
	gate chan struct{}
}

func (g *guestBook) refresh(keyNow func() string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.refreshLocked(keyNow)
}

// Read the live key under the book's lock, so a delayed request with an older
// observation cannot roll the book back and revoke freshly issued passes.
func (g *guestBook) refreshLocked(keyNow func() string) string {
	admin := keyNow()
	digest := sha256.Sum256([]byte(admin))
	if g.admin != digest {
		for _, pass := range g.passes {
			pass.cancel()
		}
		g.passes = nil
		g.ownerNonces = nil
		g.admin = digest
	}
	for hash, pass := range g.passes {
		if pass.ctx.Err() != nil {
			delete(g.passes, hash)
		}
	}
	return admin
}

const GuestOwnerProofHeader = "X-Beam-Owner-Proof"
const ownerProofDomain = "beam-web-guest-owner-v1\nPOST\n/guest/owner\n"
const ownerProofLifetime = 30 * time.Second
const maxOwnerNonces = 512

func ownerMAC(key, instance, prefix string, body []byte) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(ownerProofDomain + instance + "\n" + prefix + "\n"))
	h.Write(body)
	return h.Sum(nil)
}

// GuestOwnerProof authenticates one local owner command without sending the
// administrator credential to whatever happens to be listening at that port.
func GuestOwnerProof(key, instance string, body []byte) (string, error) {
	nonce, err := randomGuestWord()
	if err != nil {
		return "", err
	}
	prefix := strconv.FormatInt(time.Now().Unix(), 10) + "." + nonce
	return prefix + "." + base64.RawURLEncoding.EncodeToString(ownerMAC(key, instance, prefix, body)), nil
}

func (g *guestBook) authorizeOwner(keyNow func() string, proof string, body []byte) (string, bool) {
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		return "", false
	}
	stamp, err := strconv.ParseInt(parts[0], 10, 64)
	nonce, e1 := base64.RawURLEncoding.DecodeString(parts[1])
	mac, e2 := base64.RawURLEncoding.DecodeString(parts[2])
	now := time.Now()
	issued := time.Unix(stamp, 0)
	if err != nil || e1 != nil || e2 != nil || len(nonce) != 32 || len(mac) != sha256.Size || issued.Before(now.Add(-ownerProofLifetime)) || issued.After(now.Add(2*time.Second)) {
		return "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := g.refreshLocked(keyNow)
	now = time.Now()
	if issued.Before(now.Add(-ownerProofLifetime)) || issued.After(now.Add(2*time.Second)) {
		return "", false
	}
	if g.closed || key == "" || g.ownerInstance == "" || !hmac.Equal(mac, ownerMAC(key, g.ownerInstance, parts[0]+"."+parts[1], body)) {
		return "", false
	}
	if g.ownerNonces == nil {
		g.ownerNonces = map[[32]byte]time.Time{}
	}
	for n, expiry := range g.ownerNonces {
		if !expiry.After(now) {
			delete(g.ownerNonces, n)
		}
	}
	digest := sha256.Sum256(nonce)
	if _, used := g.ownerNonces[digest]; used || len(g.ownerNonces) >= maxOwnerNonces {
		return "", false
	}
	g.ownerNonces[digest] = issued.Add(ownerProofLifetime)
	return key, true
}

// A server-instance challenge makes captured proofs unusable after a restart,
// even when they are still within the timestamp window and the admin key stayed.
func (g *guestBook) instance() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return "", errors.New("the server is stopping")
	}
	if g.ownerInstance == "" {
		var err error
		g.ownerInstance, err = randomGuestWord()
		if err != nil {
			return "", err
		}
	}
	return g.ownerInstance, nil
}

func (g *guestBook) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, pass := range g.passes {
		pass.cancel()
	}
	g.passes = nil
	g.ownerNonces = nil
	g.ownerInstance = ""
	g.closed = true
}

func randomGuestWord() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func (g *guestBook) create(admin, tv string, duration time.Duration, maxVolume int, binding [32]byte, keyNow func() string) (*guestPass, string, error) {
	token, err := randomGuestWord()
	if err != nil {
		return nil, "", err
	}
	id, err := randomGuestWord()
	if err != nil {
		return nil, "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || !same(admin, g.refreshLocked(keyNow)) {
		return nil, "", errors.New("the administrator key changed")
	}
	if g.passes == nil {
		g.passes = make(map[[32]byte]*guestPass)
	}
	expires := time.Now().Add(duration)
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	pass := &guestPass{ID: id, TV: tv, Expires: expires, MaxVolume: maxVolume, binding: binding, ctx: ctx, cancel: cancel}
	g.passes[sha256.Sum256([]byte(token))] = pass
	return pass, token, nil
}

func (g *guestBook) lookup(token string) *guestPass {
	g.mu.Lock()
	defer g.mu.Unlock()
	pass := g.passes[sha256.Sum256([]byte(token))]
	if pass == nil || pass.ctx.Err() != nil {
		return nil
	}
	return pass
}

func (g *guestBook) list() []*guestPass {
	g.mu.Lock()
	defer g.mu.Unlock()
	passes := []*guestPass{}
	for _, pass := range g.passes {
		if pass.ctx.Err() == nil {
			passes = append(passes, pass)
		}
	}
	slices.SortFunc(passes, func(a, b *guestPass) int { return strings.Compare(a.ID, b.ID) })
	return passes
}

func (g *guestBook) revoke(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for hash, pass := range g.passes {
		if same(pass.ID, id) {
			pass.cancel()
			delete(g.passes, hash)
			return true
		}
	}
	return false
}

func (g *guestBook) lock(ctx context.Context) (func(), bool) {
	g.mu.Lock()
	if g.gate == nil {
		g.gate = make(chan struct{}, 1)
	}
	gate := g.gate
	g.mu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, true
	case <-ctx.Done():
		return nil, false
	}
}

// Read the validated config on every request. In particular, reject a newly
// changed environment override even though the long-lived server's original
// process environment has not changed. A literal unicast IP pins the endpoint.
func guestTV(name string) (device.Config, [32]byte, error) {
	var empty device.Config
	var zero [32]byte
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return empty, zero, errors.New("the TV settings could not be read")
	}
	_, tvs := config.TVs(snapshot.Values)
	tv := tvs[name]
	if tv == nil {
		return empty, zero, errors.New("choose an exact configured TV name")
	}
	kind, host := tv.Value("kind"), tv.Value("host")
	ip, err := netip.ParseAddr(host)
	if err != nil || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || ip.Zone() != "" {
		return empty, zero, errors.New("guest access needs a TV with a fixed IP address")
	}
	override := map[string]string{"lg": "LGTV_HOST", "samsung": "SAMSUNGTV_HOST", "androidtv": "ANDROIDTV_HOST", "chromecast": "CAST_HOST", "dlna": "CAST_HOST"}[kind]
	if override == "" {
		return empty, zero, errors.New("this TV kind has no guest access")
	}
	for _, value := range []string{snapshot.Environment.Value(override), os.Getenv(override)} {
		if value != "" && value != host {
			return empty, zero, errors.New("the TV has a conflicting address override")
		}
	}
	fields := map[string]string{}
	for _, key := range tv.Keys() {
		fields[key] = tv.Value(key)
	}
	cfg := device.Config{Name: name, Kind: kind, Host: host, Fields: fields, FixedHost: true}
	data, err := json.Marshal(cfg)
	if err != nil {
		return empty, zero, err
	}
	identity := sha256.New()
	identity.Write(data)
	// LG and Samsung have a per-TV saved credential. Android uses a shared
	// client identity, while Cast and DLNA have no pairing, so those also need
	// a recorded device MAC. An unpaired or unidentifiable target is refused.
	var keys []string
	switch kind {
	case "lg":
		keys = []string{pair.Path("lg", name, "client-key")}
	case "samsung":
		keys = []string{pair.Path("samsung", name, "token")}
	case "androidtv":
		keys = []string{config.SecretFile("androidtv-cert.pem"), config.SecretFile("androidtv-key.pem")}
	}
	if (kind == "androidtv" || kind == "chromecast" || kind == "dlna") && config.NormMAC(tv.Value("mac")) == "" {
		return empty, zero, errors.New("guest access needs the TV's saved identity; run beam setup first")
	}
	for _, path := range keys {
		key, ok := pair.Load(path)
		if !ok || key == "" {
			return empty, zero, errors.New("guest access needs a saved pairing; pair the TV first")
		}
		digest := sha256.Sum256([]byte(key))
		identity.Write(digest[:])
	}
	return cfg, [32]byte(identity.Sum(nil)), nil
}

func (s *Server) guestTarget(pass *guestPass) (device.Config, bool) {
	s.guests.refresh(s.currentKey)
	if pass.ctx.Err() != nil {
		return device.Config{}, false
	}
	cfg, binding, err := guestTV(pass.TV)
	if err != nil || binding != pass.binding {
		s.guests.revoke(pass.ID)
		return device.Config{}, false
	}
	return cfg, true
}

func (s *Server) currentKey() string {
	if s.keyNow != nil {
		return s.keyNow()
	}
	return s.Token.Get()
}

// Only the actual local peer can manage passes, and only with the administrator
// credential's single-use HMAC proof. Browser origins and cookies cannot manage them.
func (q *request) guestOwner() {
	local, ok := q.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || !localPeer(q.RemoteAddr, local.String()) || q.Header.Get("Origin") != "" || q.Header.Get("Cookie") != "" || q.URL.RawQuery != "" {
		q.refuse(403, "guest passes are managed locally with beam web")
		return
	}
	if q.Method == http.MethodGet {
		instance, err := q.s.guests.instance()
		if err != nil {
			q.refuse(503, "the server is stopping")
			return
		}
		q.answer(answer{ok: true, data: object{"instance": instance}})
		return
	}
	if q.Method != http.MethodPost {
		q.refuse(403, "guest passes are managed locally with beam web")
		return
	}
	body, raw, ok := q.guestBody()
	if !ok {
		return
	}
	admin, ok := q.s.guests.authorizeOwner(q.s.currentKey, q.Header.Get(GuestOwnerProofHeader), raw)
	if !ok {
		q.refuse(403, "guest passes are managed locally with beam web")
		return
	}
	if !same(admin, q.s.guests.refresh(q.s.currentKey)) {
		q.refuse(403, "the administrator key changed")
		return
	}
	switch word(body, "action") {
	case "create":
		if !guestFields(body, "action", "tv", "expires", "max_volume") {
			q.refuse(400, "invalid guest pass options")
			return
		}
		duration, err := time.ParseDuration(word(body, "expires"))
		n, ok := body["max_volume"].(json.Number)
		limit, e := n.Int64()
		if err != nil || duration <= 0 || !ok || e != nil || limit < 0 || limit > 100 {
			q.refuse(400, "give a positive expiry and a maximum volume from 0 to 100")
			return
		}
		if q.s.Beam.TV != "" && q.s.Beam.TV != word(body, "tv") {
			q.refuse(400, "this web server is pinned to another TV")
			return
		}
		_, binding, err := guestTV(word(body, "tv"))
		if err != nil {
			q.refuse(400, err.Error())
			return
		}
		pass, token, err := q.s.guests.create(admin, word(body, "tv"), duration, int(limit), binding, q.s.currentKey)
		if err != nil {
			q.refuse(409, "could not create the guest pass")
			return
		}
		q.answer(answer{ok: true, data: object{"id": pass.ID, "tv": pass.TV, "expires": pass.Expires, "max_volume": pass.MaxVolume, "token": token}})
	case "list":
		if !guestFields(body, "action") {
			q.refuse(400, "invalid guest pass options")
			return
		}
		passes := []*guestPass{}
		for _, pass := range q.s.guests.list() {
			if _, ok := q.s.guestTarget(pass); ok {
				passes = append(passes, pass)
			}
		}
		q.answer(answer{ok: true, data: passes})
	case "revoke":
		if !guestFields(body, "action", "id") {
			q.refuse(400, "invalid guest pass options")
			return
		}
		if !q.s.guests.revoke(word(body, "id")) {
			q.refuse(404, "no such guest pass")
			return
		}
		q.answer(answer{ok: true})
	default:
		q.refuse(400, "unknown guest pass command")
	}
}

func localPeer(remote, local string) bool {
	r, _, e1 := net.SplitHostPort(remote)
	l, _, e2 := net.SplitHostPort(local)
	rp, e3 := netip.ParseAddr(r)
	lp, e4 := netip.ParseAddr(l)
	return e1 == nil && e2 == nil && e3 == nil && e4 == nil && (rp.Unmap() == lp.Unmap() || rp.IsLoopback() && lp.IsLoopback())
}

// Exact schemas prevent a guest from supplying a selector, repeat count, URL,
// speaker, raw key, or any additional field that an administrator route accepts.
func guestFields(body object, fields ...string) bool {
	if len(body) != len(fields) {
		return false
	}
	for _, key := range fields {
		if _, ok := body[key]; !ok {
			return false
		}
	}
	return true
}

func (q *request) guestBody() (object, []byte, bool) {
	ctype, _, _ := strings.Cut(q.Header.Get("Content-Type"), ";")
	if q.URL.RawQuery != "" || strings.TrimSpace(ctype) != "application/json" {
		q.refuse(400, "send JSON in the body")
		return nil, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(q.Body, maxBody+1))
	if err != nil || len(data) > maxBody {
		q.refuse(400, "bad JSON")
		return nil, nil, false
	}
	body, ok := parseBody(data)
	if !ok {
		q.refuse(400, "bad JSON")
	}
	return body, data, ok
}

func (q *request) guest() {
	q.s.guests.refresh(q.s.currentKey)
	if q.path == "/guest/owner" {
		q.guestOwner()
		return
	}
	if q.Method == http.MethodGet && q.path == "/guest" {
		if token := q.URL.Query().Get("t"); token != "" {
			pass := q.s.guests.lookup(token)
			if pass != nil {
				if _, ok := q.s.guestTarget(pass); ok {
					cookie := http.Cookie{Name: guestCookie, Value: token, Path: "/guest", Expires: pass.Expires, HttpOnly: true, SameSite: http.SameSiteStrictMode}
					q.send(303, nil, "text/plain; charset=utf-8", "Location", "/guest", "Set-Cookie", cookie.String())
					return
				}
			}
			q.text(403, "This guest pass has ended.")
			return
		}
	}
	cookie, err := q.Cookie(guestCookie)
	if err != nil {
		q.refuse(403, "this guest pass has ended")
		return
	}
	pass := q.s.guests.lookup(cookie.Value)
	if pass == nil {
		q.refuse(403, "this guest pass has ended")
		return
	}
	cfg, ok := q.s.guestTarget(pass)
	if !ok {
		q.refuse(403, "this guest pass has ended")
		return
	}
	if q.Method == http.MethodGet && q.path == "/guest" {
		q.send(200, guestPage, "text/html; charset=utf-8", "Content-Security-Policy", csp)
		return
	}
	if q.Method != http.MethodPost || (q.Header.Get("Origin") != "" && q.Header.Get("Origin") != "http://"+q.Host) {
		q.refuse(403, "only the guest page can send controls")
		return
	}
	action, ok := strings.CutPrefix(q.path, "/guest/api/")
	if !ok || !slices.Contains([]string{"status", "key", "media", "volume"}, action) {
		q.refuse(403, "this action is not available to guests")
		return
	}
	body, _, ok := q.guestBody()
	if !ok {
		return
	}
	if !guestActionValid(action, body) {
		q.refuse(400, "invalid guest control")
		return
	}
	q.guestCommand(pass, cfg, action, body)
}

var guestKeys = map[string]device.Key{"up": "UP", "down": "DOWN", "left": "LEFT", "right": "RIGHT", "ok": "ENTER", "back": "BACK"}

func guestActionValid(action string, body object) bool {
	switch action {
	case "status":
		return len(body) == 0
	case "key":
		return guestFields(body, "key") && guestKeys[word(body, "key")] != ""
	case "media":
		return guestFields(body, "cmd") && slices.Contains(mediaCmds, word(body, "cmd"))
	case "volume":
		_, mute := body["mute"].(bool)
		return guestFields(body, "mute") && mute || guestFields(body, "step") && slices.Contains([]string{"up", "down"}, word(body, "step"))
	}
	return false
}

// A timed-out request does not end an otherwise valid pass. Only an expired,
// revoked or changed binding returns 403 and ends the open guest page.
func (q *request) guestCanceled(pass *guestPass) {
	if _, ok := q.s.guestTarget(pass); !ok {
		q.refuse(403, "this guest pass has ended")
		return
	}
	q.answer(answer{msg: "the TV did not answer in time"})
}

func (q *request) guestCommand(pass *guestPass, cfg device.Config, action string, body object) {
	ctx, cancel := context.WithTimeout(pass.ctx, usual)
	defer cancel()
	stop := context.AfterFunc(q.Context(), cancel)
	defer stop()
	unlock, ok := q.s.guests.lock(ctx)
	if !ok {
		q.guestCanceled(pass)
		return
	}
	defer unlock()
	if _, ok := q.s.guestTarget(pass); !ok || ctx.Err() != nil {
		q.guestCanceled(pass)
		return
	}
	// A pending connection or retry must stop when its pass ends, including when
	// the admin key or configuration changes while the command is in progress.
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, ok := q.s.guestTarget(pass); !ok {
					cancel()
					return
				}
			}
		}
	}()
	cfg.GuestVolumeLimit = &pass.MaxVolume
	session, err := q.s.openGuest(ctx, cfg)
	if err != nil {
		if errors.Is(err, device.ErrNotPaired) {
			q.s.guests.revoke(pass.ID)
		}
		if _, ok := q.s.guestTarget(pass); !ok {
			q.refuse(403, "this guest pass has ended")
		} else {
			q.answer(answer{msg: "the TV did not answer"})
		}
		return
	}
	defer session.Close()
	check := func() bool { _, ok := q.s.guestTarget(pass); return ok && ctx.Err() == nil }
	if !check() {
		q.guestCanceled(pass)
		return
	}
	result := guestEffect(ctx, session, pass, cfg.Kind, action, body, check)
	if _, ok := q.s.guestTarget(pass); !ok {
		q.refuse(403, "this guest pass has ended")
		return
	}
	if ctx.Err() != nil {
		q.answer(answer{msg: "the TV did not answer in time"})
		return
	}
	q.answer(result)
}

func (s *Server) openGuest(ctx context.Context, cfg device.Config) (device.Session, error) {
	if s.guestConnect != nil {
		return s.guestConnect(ctx, cfg)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return nil, err
	}
	// Drivers with a recorded identity must still see that identity at the pinned
	// address. PairNever also ensures there is no pairing prompt initiated by us.
	session, err := drv.Connect(ctx, device.PairNever)
	if err != nil {
		return nil, err
	}
	if want := config.NormMAC(cfg.Field("mac")); want != "" {
		var got string
		if id, ok := drv.(device.Identifier); ok {
			got = id.Identity(ctx)
		} else {
			// A DLNA session is lazy. Make a read-only unicast request first
			// so the neighbour table can identify the configured endpoint.
			if cfg.Kind == "dlna" {
				_, _ = session.Volume(ctx)
			}
			got = discover.MAC(cfg.Host)
		}
		if config.NormMAC(got) != want {
			session.Close()
			return nil, device.Errorf(device.ErrNotPaired, "the TV's identity changed or could not be verified")
		}
	}
	return session, nil
}

func guestEffect(ctx context.Context, s device.Session, pass *guestPass, kind, action string, body object, check func() bool) answer {
	var err error
	switch action {
	case "key":
		err = s.Key(ctx, guestKeys[word(body, "key")])
	case "media":
		media, ok := s.(device.MediaKeys)
		if !ok {
			return answer{msg: "this TV does not support that control"}
		}
		err = media.Media(ctx, word(body, "cmd"))
	case "status", "volume":
		vol, e := s.Volume(ctx)
		if !check() {
			return answer{msg: "this guest pass has ended"}
		}
		// Cast's ordinary display level rounds fractions and synthesizes a
		// default for an absent level. Until #267's shared exact state is
		// available, that reading cannot prove a guest's cap.
		// The ordinary Samsung DLNA reader also clamps malformed values
		// above 100, so its maximum display value cannot prove a cap.
		ambiguous := kind == "chromecast" || kind == "samsung" && vol.Level == 100
		known := !ambiguous && e == nil && vol.Known && vol.Level >= 0 && vol.Level <= 100
		if action == "status" {
			data := object{"tv": pass.TV, "expires": pass.Expires, "max_volume": pass.MaxVolume, "volume": nil}
			if known {
				data["volume"] = vol.Level
			}
			return answer{ok: true, data: data}
		}
		if !known {
			return answer{msg: "the TV did not report a safe volume"}
		}
		if mute, ok := body["mute"].(bool); ok {
			if !mute && vol.Level > pass.MaxVolume {
				return answer{msg: "the TV's volume is above the guest limit"}
			}
			err = s.Mute(ctx, mute)
		} else {
			up := word(body, "step") == "up"
			if up && vol.Level >= pass.MaxVolume {
				return answer{msg: "the guest volume limit is reached"}
			}
			// Android's absolute level operation sends a sequence of relative keys;
			// an uncertain reply could overshoot. Only a downward key is safe here.
			if kind == "androidtv" {
				if up {
					return answer{msg: "this TV cannot safely raise volume with a guest limit"}
				}
				err = s.SetVolume(ctx, device.VolumeChange{Step: -1})
			} else {
				level := max(0, min(pass.MaxVolume, vol.Level-1))
				if up {
					level = vol.Level + 1
				}
				err = s.SetVolume(ctx, device.VolumeChange{To: level})
			}
		}
	}
	if err != nil {
		return answer{msg: "the TV could not complete that control"}
	}
	return answer{ok: true}
}
