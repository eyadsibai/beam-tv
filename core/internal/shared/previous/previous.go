// Package previous remembers what was on a TV's screen before Beam opened an app on it,
// so closing that app can go back there. The records are per TV, in
// ~/.local/state/beam/<kind>-previous.json, readable only by you:
//
//	{"<tv>": {"<app opened>": {"prev": "<app or input>", "at": <unix time>}}}
package previous

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// For is how long a record counts: an app closed later goes Home.
const For = 12 * 3600

// keep is how many records a TV keeps, the newest.
const keep = 20

// Store is one TV's records.
type Store struct {
	Kind  string       // the driver's: "lg" keeps lg-previous.json
	Key   string       // which TV: its name, or "@<address>" for one given by address
	Debug func(string) // says what went wrong saving them (they're only a convenience)
}

func (s Store) file() string { return filepath.Join(config.StateDir(), s.Kind+"-previous.json") }

func (s Store) debug(msg string) {
	if s.Debug != nil {
		s.Debug(msg)
	}
}

// locked holds <kind>-previous.lock while fn reads, changes and writes the records.
// Without the lock it goes ahead unlocked: the records are only a convenience.
func (s Store) locked(fn func()) {
	d := filepath.Dir(s.file())
	var lock *os.File
	err := os.MkdirAll(d, 0o777)
	if err == nil {
		lock, err = os.OpenFile(filepath.Join(d, s.Kind+"-previous.lock"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666)
	}
	if err == nil {
		for {
			if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
				break
			}
		}
	}
	if err != nil {
		s.debug(fmt.Sprintf("couldn't lock %s: %v", s.file(), err))
	}
	if lock != nil {
		defer lock.Close()
	}
	fn()
}

type record struct {
	prev string
	at   py.Number
}

// records is one TV's records in order, as a dict keeps them.
type records struct {
	keys []string
	recs map[string]record
}

func (r *records) pop(app string) (record, bool) {
	rec, ok := r.recs[app]
	if !ok {
		return rec, false
	}
	delete(r.recs, app)
	for i, k := range r.keys {
		if k == app {
			r.keys = append(r.keys[:i], r.keys[i+1:]...)
			break
		}
	}
	return rec, true
}

func (r *records) set(app string, rec record) {
	if _, ok := r.recs[app]; !ok {
		r.keys = append(r.keys, app)
	}
	r.recs[app] = rec
}

// load is (every TV's records, this TV's), tolerating a missing or mangled file.
func (s Store) load() (*py.Object, *records) {
	all := py.NewObject()
	if data, err := os.ReadFile(s.file()); err == nil {
		if v, err := py.Load(data); err == nil && py.AsObject(v) != nil {
			all = py.AsObject(v)
		}
	}
	mine := &records{recs: map[string]record{}}
	if o := py.AsObject(all.Get(s.Key)); o != nil {
		for _, app := range o.Keys {
			r := py.AsObject(o.Vals[app])
			prev, ok := r.Get("prev").(string)
			at, isNum := r.Get("at").(py.Number)
			if r != nil && ok && isNum {
				mine.set(app, record{prev, at})
			}
		}
	}
	return all, mine
}

func (s Store) save(all *py.Object, mine *records) {
	keys := mine.keys
	if len(keys) > keep {
		keys = keys[len(keys)-keep:]
	}
	if len(keys) == 0 {
		if all.Has(s.Key) {
			delete(all.Vals, s.Key)
			for i, k := range all.Keys {
				if k == s.Key {
					all.Keys = append(all.Keys[:i], all.Keys[i+1:]...)
					break
				}
			}
		}
	} else {
		o := py.NewObject()
		for _, app := range keys {
			r := mine.recs[app]
			o.Set(app, py.NewObject().Set("prev", r.prev).Set("at", r.at))
		}
		all.Set(s.Key, o)
	}
	if err := config.WritePrivate(s.file(), []byte(py.Dumps(all, true))); err != nil {
		s.debug(fmt.Sprintf("couldn't save %s: %v", s.file(), err))
	}
}

func now() py.Number { return py.Number(fmt.Sprint(time.Now().Unix())) }

// Note remembers that before was on screen when app was opened. Opening the app already
// on screen keeps its record; with before unknown (""), an older record for app is
// dropped, so a later close goes Home rather than somewhere stale.
func (s Store) Note(app, before string) {
	if app == "" || before == app {
		return
	}
	s.locked(func() {
		all, mine := s.load()
		if _, had := mine.pop(app); !had && before == "" {
			return
		}
		if before != "" {
			mine.set(app, record{before, now()})
		}
		s.save(all, mine)
	})
}

// Take forgets what was on before app (it has closed) and returns it, or "" when there's
// no record or it's over For old. Apps opened over app now go back to that.
func (s Store) Take(app string) string {
	prev := ""
	s.locked(func() {
		all, mine := s.load()
		if len(mine.keys) == 0 {
			return
		}
		if rec, ok := mine.pop(app); ok {
			age := float64(time.Now().UnixNano())/1e9 - rec.at.Float()
			if age >= 0 && age < For {
				prev = rec.prev
			}
		}
		for _, other := range append([]string(nil), mine.keys...) {
			r := mine.recs[other]
			if r.prev == app {
				if prev != "" && prev != other {
					r.prev = prev
					mine.recs[other] = r
				} else {
					mine.pop(other)
				}
			}
		}
		s.save(all, mine)
	})
	return prev
}
