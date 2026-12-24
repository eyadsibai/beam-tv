package device

import (
	"fmt"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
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
	New       Factory
	PairWords PairWords // why pairing failed, for the causes it can tell
}

var tvs = newRegistry[Kind]("drivers")

// Register makes a kind of TV known. Its driver does, once, from init.
func Register(kind string, k Kind) { tvs.register(kind, k) }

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
