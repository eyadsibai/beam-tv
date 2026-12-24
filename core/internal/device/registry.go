package device

import (
	"fmt"
	"sort"
	"sync"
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

var tvs = newRegistry[Factory]("drivers")

// Register makes kind's driver known. Each driver registers itself once, from init.
func Register(kind string, f Factory) { tvs.register(kind, f) }

// Has says whether kind has a driver.
func Has(kind string) bool {
	_, ok := tvs.lookup(kind)
	return ok
}

// Kinds are the kinds that have a driver, sorted.
func Kinds() []string { return tvs.kinds() }

// Open is the driver for a TV as set up, an Error of kind ErrCantDo when its kind has none.
func Open(c Config) (Driver, error) {
	f, ok := tvs.lookup(c.Kind)
	if !ok {
		return nil, Errorf(ErrCantDo, fmt.Sprintf("no driver for %s TVs (%s)", c.Kind, c.Name))
	}
	return f(c), nil
}
