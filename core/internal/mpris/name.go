package mpris

import (
	"fmt"
	"sync"
	"time"
)

// ownedName holds a bus name while there's something to control. When another program holds
// it, it says so once, and asks again only after a wait that backs off, not on every update.
// Its work is one at a time, each on the latest wish, so a release that comes while a request
// is waiting for its answer is carried out once it's answered.
type ownedName struct {
	name     string
	request  func() (bool, error)
	release  func() error
	log      func(string)
	backoff  *backoff
	clock    func() time.Time
	schedule func(time.Duration, func()) (stop func()) // time.AfterFunc
	abort    func()                                    // ends a request or a release that's out (nil: none to end)

	wmu    sync.Mutex
	wanted bool
	closed bool

	mu      sync.Mutex // one at a time
	owned   bool
	unsure  bool // a request failed (timed out, say): the bus may have granted it all the same
	retryAt time.Time
	retry   func() // stops the retry that's pending
	gen     int    // the pending retry's: one stopped as it fired does nothing
	warned  bool
}

func afterFunc(d time.Duration, f func()) func() {
	t := time.AfterFunc(d, f)
	return func() { t.Stop() }
}

// want says whether the name is wanted now; it's asked for, or given up, soon after.
func (n *ownedName) want(w bool) {
	n.set(w)
	go n.settleNow()
}

func (n *ownedName) set(w bool) {
	n.wmu.Lock()
	n.wanted = w
	n.wmu.Unlock()
}

func (n *ownedName) wish() (wanted, closed bool) {
	n.wmu.Lock()
	defer n.wmu.Unlock()
	return n.wanted, n.closed
}

func (n *ownedName) isClosed() bool {
	_, closed := n.wish()
	return closed
}

func (n *ownedName) settleNow() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.settle()
}

// close drops a pending retry (at the end), and doesn't wait for the bus to answer a request
// or a release that's out: it's ended, and nothing is said of it.
func (n *ownedName) close() {
	n.wmu.Lock()
	n.closed = true
	n.wmu.Unlock()
	if n.abort != nil {
		n.abort()
	}
	n.mu.Lock()
	n.stopRetry()
	n.mu.Unlock()
}

func (n *ownedName) stopRetry() {
	n.gen++
	if n.retry != nil {
		n.retry()
		n.retry = nil
	}
}

// settle acts on the latest wish. With mu held.
func (n *ownedName) settle() {
	want, closed := n.wish()
	if closed || want == n.owned && (want || !n.unsure) { // (given up, an unsure request is released)
		return
	}
	if !want {
		n.owned, n.unsure = false, false
		if err := n.release(); err != nil && !n.isClosed() { // the bus went away, say
			n.log(fmt.Sprintf("couldn't release %s: %v", n.name, err))
		}
		return
	}
	if !n.retryAt.IsZero() && n.clock().Before(n.retryAt) {
		return
	}
	ok, err := n.request()
	if n.isClosed() { // ended while it was out
		return
	}
	why := "is taken by something else"
	n.unsure = err != nil
	if err != nil {
		ok, why = false, fmt.Sprintf("couldn't be requested (%v)", err)
	}
	if ok {
		n.owned, n.retryAt, n.warned = true, time.Time{}, false
		n.backoff.reset()
		n.stopRetry()
		if w, _ := n.wish(); !w { // given up while the answer was on its way
			n.settle()
		}
		return
	}
	wait := time.Duration(n.backoff.next() * float64(time.Second))
	n.retryAt = n.clock().Add(wait)
	n.stopRetry()
	gen := n.gen
	n.retry = n.schedule(wait, func() { // asked again then, even if nothing else changes by then
		n.mu.Lock()
		defer n.mu.Unlock()
		if gen != n.gen {
			return
		}
		n.retry, n.retryAt = nil, time.Time{}
		n.settle()
	})
	if !n.warned {
		n.warned = true
		n.log(fmt.Sprintf("%s %s; trying again now and then", n.name, why))
	}
}
