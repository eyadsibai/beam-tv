package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// A guest's link (#266) is a remote for one TV that ends by itself. What it may do is a list of its
// own, guestCan, and nothing else in this server takes its key. The volume limit is kept by the
// drivers (device.WithVolumeCeiling), not by the page.
//
// The passes are in this server's memory only, so none outlives it. The key itself isn't kept, only
// its digest.

//go:embed guest.html
var guestPage []byte

const guestCookie = "rimokon_guest"

// guestCan is all that a guest may ask for, besides the page: each action's fields, and what each
// field may be. A request has exactly one of them, or none where there are none, and nothing else: no
// TV, no speaker, no level, no number of presses.
var guestCan = map[string]map[string][]any{
	"status": nil,
	"key":    {"key": {"up", "down", "left", "right", "ok", "back"}},
	"media":  {"cmd": {"play", "pause", "stop", "ff", "rew"}},
	"volume": {"step": {"up", "down"}, "mute": {true, false}},
}

func guestMay(action string, body object) bool {
	fields, known := guestCan[action]
	if !known || len(body) != min(1, len(fields)) {
		return false
	}
	for name, value := range body {
		if !slices.Contains(fields[name], value) {
			return false
		}
	}
	return true
}

// guestPass is one link. Its ctx ends when it's revoked or expires, and so does what it had running.
type guestPass struct {
	id, tv  string
	expires time.Time
	most    int // the loudest it may make the TV
	target  guestTarget
	ctx     context.Context
	end     context.CancelFunc
	turn    chan struct{} // its presses go one at a time
	seen    guestSeen
}

// guestSeen is the TV's volume as the page last heard it, so that a page left open doesn't keep
// connecting to the TV.
type guestSeen struct {
	mu      sync.Mutex
	when    time.Time
	answers bool // the TV did
	volume  device.Volume
}

const (
	guestLook = 4 * time.Second // how long that holds
	guestWait = 9 * time.Second // for the TV: less than Serve's patience with a request
)

func (p *guestPass) shown() object {
	return object{"id": p.id, "tv": p.tv, "expires": p.expires, "max_volume": p.most}
}

// guestBook has the passes there are, by the digest of their key.
type guestBook struct {
	mu     sync.Mutex
	closed bool
	owner  string // the owner's key they were made under: a new one ends them all
	passes map[[32]byte]*guestPass
	asked  []guestChallenge // for the owner's commands
}

// check ends every pass when the owner's key isn't the one they were made under, and forgets those
// that are over. The key is read with mu held, so that a slow request can't bring an old one back.
func (g *guestBook) check(ownerKey func() string) string {
	now := ownerKey()
	if g.owner != now || g.passes == nil {
		g.endAll()
		g.owner = now
	}
	for digest, p := range g.passes {
		if p.ctx.Err() != nil {
			delete(g.passes, digest)
		}
	}
	return now
}

func (g *guestBook) endAll() {
	for _, p := range g.passes {
		p.end()
	}
	g.passes = map[[32]byte]*guestPass{}
}

func (g *guestBook) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.endAll()
	g.closed, g.asked = true, nil
}

var errPassesOver = errors.New("rimokon web is stopping, or its link was just replaced; try again")

// add makes a pass, and its key, which is only ever told here.
func (g *guestBook) add(p *guestPass, lasts time.Duration, madeUnder string, ownerKey func() string) (key string, err error) {
	key, p.id = randomWord(32), "g"+hex.EncodeToString(randomBytes(4))
	p.turn = make(chan struct{}, 1)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || !same(g.check(ownerKey), madeUnder) {
		return "", errPassesOver
	}
	p.expires = time.Now().Add(lasts)
	p.ctx, p.end = context.WithDeadline(context.Background(), p.expires)
	g.passes[sha256.Sum256([]byte(key))] = p
	return key, nil
}

func (g *guestBook) find(key string, ownerKey func() string) *guestPass {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.check(ownerKey)
	return g.passes[sha256.Sum256([]byte(key))]
}

func (g *guestBook) list(ownerKey func() string) []*guestPass {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.check(ownerKey)
	var all []*guestPass
	for _, p := range g.passes {
		all = append(all, p)
	}
	slices.SortFunc(all, func(a, b *guestPass) int { return a.expires.Compare(b.expires) })
	return all
}

func (g *guestBook) revoke(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for digest, p := range g.passes {
		if p.id == id && p.ctx.Err() == nil {
			p.end()
			delete(g.passes, digest)
			return true
		}
	}
	return false
}

func randomWord(size int) string { return base64.RawURLEncoding.EncodeToString(randomBytes(size)) }

func randomBytes(size int) []byte {
	raw := make([]byte, size)
	rand.Read(raw) // never fails (it ends the program instead)
	return raw
}

// guestTarget is a TV as a pass was made for it.
type guestTarget struct {
	device.Config
	digest [32]byte // of its settings and its pairing, but for the MAC address
	mac    string
}

// still says whether now is the TV that the pass was made for. A MAC address that Rimokon has learned
// since is no change.
func (t guestTarget) still(now guestTarget) bool {
	return t.digest == now.digest && (t.mac == "" || t.mac == now.mac)
}

// targetOf is the TV with exactly this name in the settings, read anew each time. It's an error when a
// pass can't be sure to stay with that TV.
func targetOf(name string) (t guestTarget, err error) {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil || snapshot.Values.NoConfig() { // or as some editors leave it while they save
		return t, errUnreadable
	}
	_, tvs := config.TVs(snapshot.Values)
	tv := tvs[name]
	if tv == nil {
		return t, errors.New("no TV has that name; rimokon tvs lists them")
	}
	kind, host := tv.Value("kind"), tv.Value("host")
	about := device.About(kind)
	if about.New == nil || about.NoNetwork {
		return t, errors.New("a guest link needs a TV that's on the network")
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.IsGlobalUnicast() && !ip.IsLoopback() || ip.Zone() != "" {
		return t, errors.New("a guest link needs the TV's IP address in its settings")
	}
	if v := config.AddressVariable(kind); v != "" {
		for _, other := range []string{snapshot.Environment.Value(v), os.Getenv(v)} {
			if other != "" && other != host {
				return t, errors.New(v + " points at another TV; unset it first")
			}
		}
	}
	t.Config = device.Config{Name: name, Kind: kind, Host: host, Fields: map[string]string{}, Pinned: true}
	for _, field := range tv.Keys() {
		t.Fields[field] = tv.Value(field)
	}
	t.mac = config.NormMAC(tv.Value("mac"))
	if about.Key == "" && t.mac == "" { // its pairing, if any, is good for other TVs too
		return t, errors.New("a guest link needs the TV's MAC address in its settings, to know the TV by; rimokon setup saves it")
	}
	settings := map[string]string{"": strings.Join([]string{kind, host}, " ")}
	for field, value := range t.Fields {
		if field != "mac" {
			settings[field] = value
		}
	}
	text, err := json.Marshal(settings)
	if err != nil {
		return t, err
	}
	digest := sha256.New()
	digest.Write(text)
	var files []string
	if about.Key != "" {
		files = append(files, pair.Path(kind, name, about.Key))
	}
	for _, shared := range about.SharedKeys {
		files = append(files, config.SecretFile(shared))
	}
	for _, file := range files {
		key, ok := pair.Load(file)
		if !ok || key == "" {
			return t, errors.New("pair the TV first: rimokon -t " + name + " pair")
		}
		sum := sha256.Sum256([]byte(key))
		digest.Write(sum[:])
	}
	t.digest = [32]byte(digest.Sum(nil))
	return t, nil
}

func (s *Server) ownerKey() string {
	if s.keyNow != nil {
		return s.keyNow()
	}
	return s.Token.Get()
}

var (
	errOver       = errors.New("this guest link has ended")
	errUnreadable = errors.New("the settings can't be read right now; try again")
)

// good is nil while a pass may be used: it hasn't ended, and its TV is as it was. One whose TV has
// changed is over for good (errOver). Settings that can't be read may only be being saved.
func (s *Server) good(p *guestPass) error {
	s.guests.mu.Lock()
	s.guests.check(s.ownerKey)
	s.guests.mu.Unlock()
	if p.ctx.Err() != nil {
		return errOver
	}
	now, err := targetOf(p.tv)
	if err == errUnreadable {
		return err
	}
	if err != nil || !p.target.still(now) {
		p.end()
	}
	if p.ctx.Err() != nil {
		return errOver
	}
	return nil
}

func (q *request) refuseGuest(why error) {
	code := 403
	if why == errUnreadable {
		code = 503
	}
	q.refuse(code, why.Error())
}

// guest answers all there is under /guest.
func (q *request) guest() {
	if q.path == "/guest/owner" {
		q.guestOwner()
		return
	}
	if key := q.URL.Query().Get("t"); q.Method == http.MethodGet && q.path == "/guest" && key != "" {
		p := q.s.guests.find(key, q.s.ownerKey)
		if p == nil || q.s.good(p) != nil {
			q.text(403, "This guest link has ended.")
			return
		}
		// Lax, not Strict: the link is opened from a chat or a mail, and a browser wouldn't send a
		// Strict cookie on from there. It takes no part in what another site sends here: that's a POST
		c := http.Cookie{Name: guestCookie, Value: key, Path: "/guest", Expires: p.expires, HttpOnly: true, SameSite: http.SameSiteLaxMode}
		q.send(303, nil, "text/plain; charset=utf-8", "Location", "/guest", "Set-Cookie", c.String())
		return
	}
	var p *guestPass
	if c, err := q.Cookie(guestCookie); err == nil {
		p = q.s.guests.find(c.Value, q.s.ownerKey)
	}
	why := errOver
	if p != nil {
		why = q.s.good(p)
	}
	if q.Method == http.MethodGet {
		switch {
		case q.path != "/guest":
			q.text(404, "not found")
		case why != nil:
			q.text(403, "This guest link has ended.")
		default:
			q.send(200, guestPage, "text/html; charset=utf-8", "Content-Security-Policy", csp+"; font-src 'self'")
		}
		return
	}
	if why != nil {
		q.refuseGuest(why)
		return
	}
	if from := q.Header.Get("Origin"); from != "" && from != "http://"+q.Host {
		q.refuse(403, "only the guest page can send this")
		return
	}
	action, isAction := strings.CutPrefix(q.path, "/guest/api/")
	if _, known := guestCan[action]; !isAction || !known {
		q.refuse(403, "a guest can't do that")
		return
	}
	body, _, ok := q.guestBody()
	if !ok {
		return
	}
	if !guestMay(action, body) {
		q.refuse(400, "a guest can't do that")
		return
	}
	var a answer
	if action == "status" {
		a = q.s.guestStatus(q.Context(), p)
	} else {
		a = q.s.guestPress(q.Context(), p, action, body)
	}
	if why := q.s.good(p); why != nil {
		q.refuseGuest(why)
		return
	}
	q.answer(a)
}

// guestBody is the JSON object in the request, as post reads it.
func (q *request) guestBody() (object, []byte, bool) {
	ctype, _, _ := strings.Cut(q.Header.Get("Content-Type"), ";")
	if strings.TrimSpace(ctype) != "application/json" || q.URL.RawQuery != "" {
		q.refuse(415, "send JSON")
		return nil, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(q.Body, maxBody+1))
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	if len(data) > maxBody {
		q.refuse(413, "too large")
		return nil, nil, false
	}
	body, ok := parseBody(data)
	if !ok {
		q.refuse(400, "bad JSON")
	}
	return body, data, ok
}

// ---------- on the TV ----------

// What a guest is told went wrong. A driver's own words may have the TV's address in them.
const (
	guestNoTV    = "The TV doesn't answer. It may be off."
	guestTooLoud = "That's louder than this link may go right now, or the TV doesn't say how loud it is."
	guestLate    = "Not sent: the TV is taking too long."
	guestNoLevel = "This TV doesn't say how loud it is, so you can only turn it down."
	guestCant    = "This TV can't do that."
	guestFailed  = "The TV didn't do that."
)

func guestWhy(err error, otherwise string) string {
	switch {
	case errors.Is(err, device.ErrVolumePolicy):
		return guestTooLoud
	case errors.Is(err, keypress.ErrLate):
		return guestLate
	case errors.Is(err, device.ErrUnsupported):
		return guestCant
	case errors.Is(err, device.ErrUnreachable), errors.Is(err, device.ErrNoAnswer), errors.Is(err, context.DeadlineExceeded):
		return guestNoTV
	}
	return otherwise
}

// guestEvery is how often a pass that's waiting for the TV is checked again. (One that's revoked or
// expires ends at once; this is for a TV or an owner's key that has changed.)
var guestEvery = 250 * time.Millisecond

// during is a context for what a pass does on the TV: it ends with the pass, with the request, or
// after guestWait.
func (s *Server) during(request context.Context, p *guestPass) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(p.ctx, guestWait)
	stop := context.AfterFunc(request, cancel)
	go func() {
		tick := time.NewTicker(guestEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if s.good(p) != nil {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { stop(); cancel() }
}

// guestPress does what a guest pressed. As on every remote, a press that has waited too long isn't
// sent, and one whose pass ended meanwhile isn't either.
func (s *Server) guestPress(request context.Context, p *guestPass, action string, body object) answer {
	ctx, cancel := s.during(request, p)
	defer cancel()
	presses := keypress.New(func(string) {})
	defer presses.End()
	press := presses.At(action, time.Now())
	defer press.Done()
	ctx = press.In(device.WithVolumeCeiling(ctx, p.most))

	wait, stop := keypress.Until(ctx)
	defer stop()
	select {
	case p.turn <- struct{}{}:
		defer func() { <-p.turn }()
	case <-wait.Done():
		return answer{msg: guestWhy(context.Cause(wait), guestFailed)}
	}
	opened := keypress.Opening(ctx)
	tv, err := s.guestTV(ctx, p)
	opened()
	if err != nil {
		return answer{msg: guestWhy(err, guestNoTV)}
	}
	defer tv.Close()
	if s.good(p) != nil { // meanwhile; the request is refused
		return answer{}
	}
	switch action {
	case "key":
		err = tv.Key(ctx, device.Key(keys[word(body, "key")]))
	case "media":
		media, ok := tv.(device.MediaKeys)
		if !ok {
			return answer{msg: guestCant}
		}
		err = media.Media(ctx, word(body, "cmd"))
	case "volume":
		if device.About(p.target.Kind).NoLevel && word(body, "step") != "down" {
			return answer{msg: guestNoLevel} // nobody knows how loud it would be, and its mute key may unmute
		}
		err = guestVolume(ctx, tv, body, p.most)
	}
	if err != nil {
		return answer{msg: guestWhy(err, guestFailed)}
	}
	if action != "volume" {
		return answer{ok: true}
	}
	p.seen.look(ctx, tv)
	return answer{ok: true, data: p.seen.shown()}
}

// guestVolume steps the volume, or mutes. Its ceiling is in ctx, and the driver keeps to it.
func guestVolume(ctx context.Context, tv device.Session, body object, most int) error {
	if mute, ok := body["mute"].(bool); ok {
		return tv.Mute(ctx, mute)
	}
	step := 1
	if word(body, "step") == "down" {
		step = -1
	}
	err := tv.SetVolume(ctx, device.VolumeChange{Step: step})
	if !errors.Is(err, device.ErrUnsupported) {
		return err
	}
	// A TV that only takes a level
	now, err := tv.Volume(ctx)
	if err != nil {
		return err
	}
	if !now.Known {
		return device.ErrVolumePolicy
	}
	to := now.Level + step
	if step < 0 {
		to = max(0, min(most, to)) // from above the limit, down to it
	}
	return tv.SetVolume(ctx, device.VolumeChange{To: to})
}

// guestStatus is what the page shows: this TV and this pass, and nothing of the rest of the home.
func (s *Server) guestStatus(request context.Context, p *guestPass) answer {
	ctx, cancel := s.during(request, p)
	defer cancel()
	about := device.About(p.target.Kind)
	data := object{"tv": p.tv, "expires": p.expires, "max_volume": p.most, "can_keys": about.Remote, "can_media": about.MediaKeys, "can_level": !about.NoLevel}
	if p.seen.old() {
		tv, err := s.guestTV(ctx, p)
		if err != nil {
			tv = nil
		}
		p.seen.look(ctx, tv)
		if tv != nil {
			tv.Close()
		}
	}
	maps.Copy(data, p.seen.shown())
	return answer{ok: true, data: data}
}

func (g *guestSeen) old() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Since(g.when) >= guestLook
}

// look asks the TV for its volume; a nil one didn't answer.
func (g *guestSeen) look(ctx context.Context, tv device.Session) {
	var v device.Volume
	if tv != nil {
		v, _ = tv.Volume(ctx)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.when, g.answers, g.volume = time.Now(), tv != nil, v
}

// shown is the volume for the page, null when the TV didn't say.
func (g *guestSeen) shown() object {
	g.mu.Lock()
	defer g.mu.Unlock()
	data := object{"answers": g.answers, "volume": nil, "muted": g.volume.Muted}
	if g.volume.Known {
		data["volume"] = g.volume.Level
	}
	return data
}

// guestTV connects to the pass's TV, and to no other: at the address in its settings, with the pairing
// there is. It never has the TV ask for a new one.
func (s *Server) guestTV(ctx context.Context, p *guestPass) (device.Session, error) {
	if s.connect != nil {
		return s.connect(ctx, p.target.Config)
	}
	drv, err := device.Open(p.target.Config)
	if err != nil {
		return nil, err
	}
	about := device.About(p.target.Kind)
	if about.Key == "" { // any TV would do for its driver
		if id, ok := drv.(device.Identifier); ok && config.NormMAC(id.Identity(ctx)) != p.target.mac {
			return nil, errAnotherTV
		}
	}
	tv, err := drv.Connect(ctx, device.PairNever)
	if errors.Is(err, device.ErrNotPaired) {
		p.end() // the TV has forgotten its pairing
	}
	if err != nil {
		return nil, err
	}
	if _, ok := drv.(device.Identifier); about.Key == "" && !ok {
		if p.target.mac != config.NormMAC(neighbour(p.target.Host)) {
			tv.Volume(ctx) // one without a connection of its own is in the neighbour table once it's asked
		}
		if p.target.mac != config.NormMAC(neighbour(p.target.Host)) {
			tv.Close()
			return nil, errAnotherTV
		}
	}
	if err := ctx.Err(); err != nil {
		tv.Close()
		return nil, err
	}
	return tv, nil
}

// neighbour is the MAC address that this computer's neighbour table has for an address (a test has its own).
var neighbour = func(host string) string { return discover.MACWithin(host, 200*time.Millisecond) }

var errAnotherTV = device.Errorf(device.ErrUnreachable, "what's at the TV's address isn't known to be the TV")

// ---------- the owner's commands ----------

// The owner makes, lists and ends passes with rimokon web --guest..., on this computer only. The
// command proves that it knows the link's key without sending it: this server gives it a word to use
// once, and it answers with an HMAC of that word and of what it asks for.

// GuestProofHeader has the word, and the proof of it: WORD.PROOF.
const GuestProofHeader = "X-Rimokon-Owner-Proof"

type guestChallenge struct {
	word string
	made time.Time
}

const (
	challengeLasts = 30 * time.Second
	challengesMax  = 32
)

// GuestProof is the header for one command: body is what's asked.
func GuestProof(key, challenge string, body []byte) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte("rimokon-web-guest-owner-v1\n" + challenge + "\n"))
	h.Write(body)
	return challenge + "." + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (g *guestBook) challenge() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.asked) >= challengesMax {
		g.asked = g.asked[1:]
	}
	c := guestChallenge{randomWord(32), time.Now()}
	g.asked = append(g.asked, c)
	return c.word
}

// proven says whether header proves the owner's key for this body, and which key that was. The word is
// used up either way.
func (g *guestBook) proven(ownerKey func() string, header string, body []byte) (key string, ok bool) {
	word, _, _ := strings.Cut(header, ".")
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.IndexFunc(g.asked, func(c guestChallenge) bool { return same(c.word, word) })
	if g.closed || i < 0 {
		return "", false
	}
	made := g.asked[i].made
	g.asked = slices.Delete(g.asked, i, i+1)
	key = g.check(ownerKey)
	return key, key != "" && time.Since(made) < challengeLasts && same(header, GuestProof(key, word, body))
}

// here says whether the request comes from this computer: from the address it was sent to, or
// loopback to loopback.
func (q *request) here() bool {
	to, ok := q.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	from, err1 := netip.ParseAddrPort(q.RemoteAddr)
	at, err2 := netip.ParseAddrPort(to.String())
	a, b := from.Addr().Unmap(), at.Addr().Unmap()
	return err1 == nil && err2 == nil && (a == b || a.IsLoopback() && b.IsLoopback())
}

func (q *request) guestOwner() {
	// No browser has any business here, whoever it's signed in as
	if !q.here() || q.Header.Get("Origin") != "" || q.Header.Get("Cookie") != "" {
		q.refuse(403, "guest links are managed with rimokon web, on this computer")
		return
	}
	if q.Method == http.MethodGet {
		q.answer(answer{ok: true, data: object{"challenge": q.s.guests.challenge()}})
		return
	}
	body, data, ok := q.guestBody()
	if !ok {
		return
	}
	owner, ok := q.s.guests.proven(q.s.ownerKey, q.Header.Get(GuestProofHeader), data)
	if !ok {
		q.refuse(403, "guest links are managed with rimokon web, on this computer")
		return
	}
	switch word(body, "action") {
	case "create":
		q.guestCreate(owner, body)
	case "list":
		shown := []object{}
		for _, p := range q.s.guests.list(q.s.ownerKey) {
			if q.s.good(p) != errOver { // settings that can't be read end none
				shown = append(shown, p.shown())
			}
		}
		q.answer(answer{ok: true, data: shown})
	case "revoke":
		if !q.s.guests.revoke(word(body, "id")) {
			q.refuse(404, "no guest link has that ID; rimokon web --guest-list shows them")
			return
		}
		q.answer(answer{ok: true})
	default:
		q.refuse(400, "unknown action")
	}
}

func (q *request) guestCreate(owner string, body object) {
	lasts, err := time.ParseDuration(word(body, "expires"))
	n, _ := body["max_volume"].(json.Number)
	most, notWhole := n.Int64()
	switch {
	case err != nil || lasts <= 0:
		q.refuse(400, "a guest link needs a time after which it ends")
		return
	case notWhole != nil || most < 0 || most > 100:
		q.refuse(400, "the volume limit must be 0 to 100")
		return
	case q.s.Beam.TV != "" && q.s.Beam.TV != word(body, "tv"):
		q.refuse(400, "this rimokon web is only for "+q.s.Beam.TV)
		return
	}
	target, err := targetOf(word(body, "tv"))
	if err != nil {
		q.refuse(400, err.Error())
		return
	}
	p := &guestPass{tv: target.Name, most: int(most), target: target}
	key, err := q.s.guests.add(p, lasts, owner, q.s.ownerKey)
	if err != nil {
		q.refuse(409, err.Error())
		return
	}
	made := p.shown()
	made["key"] = key
	q.answer(answer{ok: true, data: made})
}
