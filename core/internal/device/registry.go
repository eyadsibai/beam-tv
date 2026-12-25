package device

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
)

// Factory makes a kind's driver for a TV as set up.
type Factory func(Config) Driver

// registry is the drivers of one sort (TVs' or speakers'), by kind. Each driver registers
// itself once, from init; what is how its panic names a second one for the same kind.
type registry[F any] struct {
	mu     sync.RWMutex
	what   string
	byKind map[string]F
}

func newRegistry[F any](what string) *registry[F] {
	return &registry[F]{what: what, byKind: map[string]F{}}
}

func (r *registry[F]) register(kind string, f F) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.byKind[kind]; dup {
		panic("device: two " + r.what + " for " + kind)
	}
	r.byKind[kind] = f
}

func (r *registry[F]) lookup(kind string) (F, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.byKind[kind]
	return f, ok
}

func (r *registry[F]) kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var k []string
	for kind := range r.byKind {
		k = append(k, kind)
	}
	sort.Strings(k)
	return k
}

// forget is for tests: kind's driver is no longer known.
func (r *registry[F]) forget(kind string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.byKind, kind)
}

// Kind is what Rimokon knows of a kind of TV without opening one. They're facts, the same for each TV
// of the kind: what takes the open TV, or its settings, is an interface that its driver has.
type Kind struct {
	// GenericRenderer is inferred solely from generic playback support. A confirmed speaker identity takes priority.
	GenericRenderer bool
	// ExplicitTarget resolves a local adapter and logical address for coordinated power.
	ExplicitTarget func(host, addr string) (string, int, error)
	New            Factory
	PairWords      PairWords // why pairing failed, for the causes it can tell

	// ControlOnly means this endpoint accepts control requests but not cast media.
	ControlOnly bool

	// MissingAppList explains why a favourite cannot be offered without a verified installed list.
	MissingAppList string

	// NoNetwork is a TV reached by a cable (HDMI-CEC): it has no address, takes no cast, and no
	// firewall or route is in its way. Its host is an adapter.
	NoNetwork bool

	// ConfirmEndpoint: discovery identifies only the default port, and a confirmed replacement loses the previous identity.
	ConfirmEndpoint bool
	// Searched is a TV that its driver looks for when no address is set.
	Searched bool
	// WakeOnLAN is a TV that's woken by its MAC address (its driver is a Waker).
	WakeOnLAN bool
	// DirectedWake first asks the TV over its existing control channel, before any LAN fallback.
	DirectedWake bool
	// Activities covers app, input and audio readback in the reversible scene runner.
	Activities bool

	// Ports are those it's controlled on, the main one first: one that takes a connection is a TV
	// that's on. With none, whether it answers is only seen when it's cast to.
	Ports []int
	// PortFields are the settings that say other ports; the first one's is instead of Ports.
	PortFields []string
	// InfoPort is one of Ports that says what the TV is, and answers when the main one doesn't: 0
	// for a TV without such a port.
	InfoPort int

	// Name is what people call it. SetupWords say what Rimokon can do with one, in setup's list: ""
	// for casting only.
	Name, SetupWords string
	// ScreenLabels names built-in screens not included in the list of apps.
	ScreenLabels map[string]string

	// Key is what pair.Path calls the file with a TV's own pairing key. SharedKeys are the files in
	// config.toml's folder (config.SecretFile) that pair with every TV of the kind. A kind without
	// either has nothing to pair.
	Key        string
	SharedKeys []string
	// Identity is what pair.Path calls the file that says which TV was paired, for a kind whose key is
	// the same for each of its TVs.
	Identity string

	// Moonlight is the ID of its Moonlight app, for a TV that can be the wireless screen: "" for one
	// that can't.
	Moonlight string
	// Players are the IDs of the apps that show what's cast to it, for a TV that says which app is on
	// its screen (SaysApp).
	Players []string
	// HDMIApps are the IDs that the app on its screen has while an HDMI input shows, for a TV that
	// says so and can list its inputs.
	HDMIApps []string

	// What it can do. Its driver, or the session, has the interface named, or doesn't refuse the call.
	Remote           bool                   // its keys (Session.Key): it's more than something to cast to
	MediaKeys        bool                   // MediaKeys
	TitleLink        func(shows.Title) bool // A saved title this TV can ask the app to open, besides YouTube.
	OpensApps        bool                   // Session.Launch
	AppID            *regexp.Regexp         // what the ID of an app there looks like, for OpensApps: anything else isn't one
	ListsApps        bool                   // Session.Apps: it's asked which apps it has, not taken to have those Rimokon knows
	SaysApp          bool                   // Session.Foreground
	TypesText        bool                   // TextTyper or Typer
	QuickPipe        bool                   // Piper or PowerPoller: a pipe that stays open, so that keys are quick
	YouTube          bool                   // YouTubePlayer
	YouTubeSearch    bool                   // YouTubeSearcher
	Messages         bool                   // Notifier
	Alerts           bool                   // Alerter
	DevMode          bool                   // DevModer
	NetworkDebugging bool                   // Android's, which its adb field turns on

	// NoLevel is a TV that only takes steps, up and down, and says a level only when a soundbar or a
	// receiver has the sound (HDMI-CEC), or never does (Roku).
	NoLevel bool

	// Cast is how it's sent a video.
	Cast CastBy
	// LatePlayer is a TV whose own DLNA player comes up some time after it's asked for, and speaks of
	// the video before until then (LG).
	LatePlayer bool
}

// Casts says whether a video can be sent to it: over a network, to more than its remote control.
func (k Kind) Casts() bool { return !k.NoNetwork && !k.ControlOnly }

// CastBy is how a kind of TV is sent a video.
type CastBy int

const (
	ByDLNA       CastBy = iota
	ByGoogleCast        // a Google Cast device
	ByCastField         // over Google Cast when its cast field asks for it, else over DLNA
)

// UsesGoogleCast says whether a TV of this kind, with this cast field, is sent a video over Google
// Cast.
func UsesGoogleCast(kind, castField string) bool {
	by := About(kind).Cast
	return by == ByGoogleCast || by == ByCastField && config.CastOn(castField)
}

// Paired says whether what pairing left for a kind of TV, called tv in the settings, is on this
// computer: its files, which aren't read, so the TV may still refuse them. known is false for a kind
// that has nothing to pair.
func Paired(kind, tv string) (is, known bool) {
	about := About(kind)
	var files []string
	if about.Key != "" {
		files = append(files, pair.Path(kind, tv, about.Key))
	}
	for _, name := range about.SharedKeys {
		files = append(files, config.SecretFile(name))
	}
	for _, path := range files {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return false, true
		}
	}
	return len(files) > 0, len(files) > 0
}

var tvs = newRegistry[Kind]("drivers")

// Register makes a kind of TV known. Its driver does, once, from init.
func Register(kind string, k Kind) { tvs.register(kind, k) }

// TVSetup describes how to recognise an existing, controllable TV at setup.
func TVSetup() config.TVSetup {
	return config.TVSetup{
		NetworkRemote: func(kind string) bool {
			k := About(kind)
			return k.Remote && !k.NoNetwork
		},
		EndpointPort: func(kind string) int {
			k := About(kind)
			if k.ConfirmEndpoint && len(k.Ports) != 0 {
				return k.Ports[0]
			}
			return 0
		},
	}
}

// Has says whether kind has a driver.
func Has(kind string) bool {
	_, ok := tvs.lookup(kind)
	if !ok {
		notLinked(kind, config.OwnKinds)
	}
	return ok
}

// About is what's known of a kind of TV: nothing, for one that has no driver.
func About(kind string) Kind {
	k, ok := tvs.lookup(kind)
	if !ok {
		notLinked(kind, config.OwnKinds)
	}
	return k
}

// notLinked stops a test that asks about one of Rimokon's own kinds in a package without its driver:
// it would pass or fail on "can't do anything", which is nothing that Rimokon says of that kind.
func notLinked(kind string, own []string) {
	if testing.Testing() && slices.Contains(own, kind) {
		panic("device: this test needs the " + kind + " driver: import it for its init")
	}
}

// Kinds are the kinds that have a driver, sorted.
func Kinds() []string { return tvs.kinds() }

// Open is the driver for a TV as set up, an Error of kind ErrCantDo when its kind has none.
func Open(c Config) (Driver, error) {
	k, ok := tvs.lookup(c.Kind)
	if !ok {
		return nil, Errorf(ErrCantDo, fmt.Sprintf("no driver for %s TVs (%s)", c.Kind, c.Name))
	}
	return k.New(c), nil
}
