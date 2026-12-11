package device

import (
	"fmt"
	"sort"
	"sync"
)

// Factory makes a kind's driver for a TV as set up.
type Factory func(Config) Driver

var (
	regMu    sync.RWMutex
	registry = map[string]Factory{}
)

// Register makes kind's driver known. Each driver registers itself once, from init.
func Register(kind string, f Factory) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := registry[kind]; dup {
		panic("device: two drivers for " + kind)
	}
	registry[kind] = f
}

// Has says whether kind has a driver.
func Has(kind string) bool {
	regMu.RLock()
	defer regMu.RUnlock()
	_, ok := registry[kind]
	return ok
}

// Kinds are the kinds that have a driver, sorted.
func Kinds() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	var k []string
	for kind := range registry {
		k = append(k, kind)
	}
	sort.Strings(k)
	return k
}

// Open is the driver for a TV as set up, an Error of kind ErrCantDo when its kind has none.
func Open(c Config) (Driver, error) {
	regMu.RLock()
	f, ok := registry[c.Kind]
	regMu.RUnlock()
	if !ok {
		return nil, Errorf(ErrCantDo, fmt.Sprintf("no driver for %s TVs (%s)", c.Kind, c.Name))
	}
	return f(c), nil
}
