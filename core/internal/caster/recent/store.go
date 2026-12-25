// Package recent stores optional playback-session records for the command palette.
// The caster is responsible for identifying a logical play session and confirming
// actual playback on each named target. The store never contacts a device.
package recent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const (
	retention      = 30 * 24 * time.Hour
	maxEntries     = 128
	maxRecordBytes = 8192
	maxStateBytes  = 24 << 20
)

var (
	ErrTargetMissing = errors.New("saved device is unavailable; choose a device")
	ErrNotFound      = errors.New("recent item is no longer available")
	ErrStorage       = errors.New("cannot read or save recent items")
	ErrInvalidSource = errors.New("invalid recent item source")
	ErrInvalidTarget = errors.New("recent items require an exact named device")
	ErrReplay        = errors.New("could not play the recent item")
)

// Target is the exact saved device name and an identity from the caller's
// configuration snapshot. The identity may hold a private address or device
// identifier; it is never included in list output.
type Target struct {
	Name, Identity string
}

// Source describes what to play, not a resume position. Ref is the original
// file, URL or library item reference, not a temporary stream URL. LibraryServer
// preserves the library's server identity across configuration changes.
type Source struct {
	Kind, Ref, Title, LibraryServer string
	Transcode, Subs                 bool
	Audio                           bool `json:",omitempty"` // only its sound
}

// Item is the display-only representation that may be sent to the palette.
// No source reference, target address or library server is present.
type Item struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Device   string    `json:"device"`
	PlayedAt time.Time `json:"played_at"`
}

type Snapshot struct {
	Enabled bool   `json:"enabled"`
	Items   []Item `json:"items"`
}

type Store struct {
	dir string
	now func() time.Time
}

// New takes the caster's state directory. The separate private subdirectory
// means clearing recent sessions never touches independent resume positions.
func New(stateDir string) *Store {
	return &Store{dir: filepath.Join(stateDir, "recent"), now: time.Now}
}

func (s *Store) path() string     { return filepath.Join(s.dir, "records.json") }
func (s *Store) lockPath() string { return filepath.Join(s.dir, "lock") }

// Session represents one logical play. Create it when a new play is requested
// (including a repeat of the same video) and retain it through all preparation,
// retries and the broadcast's individual members. Creation writes nothing.
type Session struct {
	store     *Store
	source    Source
	mu        sync.Mutex
	confirmed map[string]bool
}

func (s *Store) Session(src Source) (*Session, error) {
	if !validSource(src) {
		return nil, ErrInvalidSource
	}
	src.Title = DisplayTitle(src)
	return &Session{store: s, source: src, confirmed: make(map[string]bool)}, nil
}

// Confirm records only after the caller has evidence of playback on this
// named target. A retry for the same member, even after its entry was removed
// or recording was disabled, does not create another entry.
func (p *Session) Confirm(ctx context.Context, target Target) error {
	if !validTarget(target) {
		return ErrInvalidTarget
	}
	confirmedAt := p.store.now().UTC()
	// Record only at the original confirmation, even if the store is
	// unavailable then. Retrying later could retroactively record a play
	// whose opt-in state could not be established. Keep the session lock
	// separate from storage so another broadcast member can confirm.
	p.mu.Lock()
	already := p.confirmed[target.Name]
	p.confirmed[target.Name] = true
	p.mu.Unlock()
	if already {
		return nil
	}
	return p.store.withState(ctx, false, func(st *state, now time.Time) (bool, error) {
		if !st.Enabled || confirmedAt.Before(st.EnabledAt) || !confirmedAt.After(st.ClearedAt) || !confirmedAt.After(now.Add(-retention)) {
			return false, nil
		}
		row := record{
			Item:   Item{ID: rand.Text(), Title: p.source.Title, Device: target.Name, PlayedAt: confirmedAt},
			Target: target, Source: p.source,
		}
		st.Records = append([]record{row}, st.Records...)
		slices.SortStableFunc(st.Records, func(a, b record) int {
			return b.PlayedAt.Compare(a.PlayedAt)
		})
		if len(st.Records) > maxEntries {
			st.Records = st.Records[:maxEntries]
		}
		return true, nil
	})
}

func (s *Store) List(ctx context.Context) (Snapshot, error) {
	out := Snapshot{Items: []Item{}}
	err := s.withState(ctx, false, func(st *state, _ time.Time) (bool, error) {
		out.Enabled = st.Enabled
		for _, r := range st.Records {
			out.Items = append(out.Items, r.Item)
		}
		return false, nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	return out, nil
}

// SetEnabled changes recording for future confirmations. A disable may
// explicitly keep or purge prior records; keeping them still allows replay.
func (s *Store) SetEnabled(ctx context.Context, enabled, purge bool) error {
	return s.withState(ctx, enabled, func(st *state, now time.Time) (bool, error) {
		changed := st.Enabled != enabled || purge
		if enabled && !st.Enabled {
			st.EnabledAt = now
		} else if !enabled {
			st.EnabledAt = time.Time{}
		}
		st.Enabled = enabled
		if purge {
			st.clear(now)
		}
		return changed, nil
	})
}

func (s *Store) Remove(ctx context.Context, id string) error {
	return s.withState(ctx, false, func(st *state, _ time.Time) (bool, error) {
		i := slices.IndexFunc(st.Records, func(r record) bool { return r.ID == id })
		if i < 0 {
			return false, ErrNotFound
		}
		st.Records = slices.Delete(st.Records, i, i+1)
		return true, nil
	})
}

func (s *Store) Clear(ctx context.Context) error {
	return s.withState(ctx, false, func(st *state, now time.Time) (bool, error) {
		st.clear(now)
		// Even an empty existing history might have a pending confirmation.
		// Persist the clear boundary before releasing the store lock.
		return true, nil
	})
}

// Replay resolves a selected opaque ID against the caller's current saved
// targets. Both the canonical name and its identity must still match exactly;
// a renamed, removed, replaced or ambiguous target requires a new user
// choice. The callback gets the source privately and must dispatch to this
// exact device, with no fallback or new target resolution. No lock is held
// during playback. It uses the existing positions store as an ordinary play.
func (s *Store) Replay(ctx context.Context, id string, targets []Target, play func(context.Context, Target, Source) error) error {
	var selected record
	var found bool
	err := s.withState(ctx, false, func(st *state, _ time.Time) (bool, error) {
		for _, r := range st.Records {
			if r.ID == id {
				selected, found = r, true
				break
			}
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	matches := 0
	for _, t := range targets {
		if t.Name == selected.Target.Name {
			matches++
			if t != selected.Target {
				return ErrTargetMissing
			}
		}
	}
	if matches != 1 {
		return ErrTargetMissing
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A driver error may contain a private source URL. Do not expose it through
	// the recent-items API, even if the caller later logs the error.
	if play(ctx, selected.Target, selected.Source) != nil {
		return ErrReplay
	}
	return nil
}

type record struct {
	Item
	Target Target `json:"target"`
	Source Source `json:"source"`
}

type state struct {
	EnabledAt time.Time `json:"enabled_at"`
	ClearedAt time.Time `json:"cleared_at"`
	Enabled   bool      `json:"enabled"`
	Records   []record  `json:"records"`
	Version   int       `json:"version"`
}

// clear advances the deletion watermark even when there are no rows. A
// clock adjustment must not move it back and admit previously cleared events.
func (st *state) clear(now time.Time) {
	if now.After(st.ClearedAt) {
		st.ClearedAt = now
	}
	st.Records = nil
}

func privateFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !ok || int(sys.Uid) != os.Getuid() || sys.Nlink != 1 {
		return ErrStorage
	}
	return nil
}

func (s *Store) read() (state, error) {
	st := state{Version: 1}
	if err := privateFile(s.path()); err != nil {
		return st, ErrStorage
	}
	f, err := os.OpenFile(s.path(), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, ErrStorage
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxStateBytes+1))
	if err != nil || len(data) > maxStateBytes || json.Unmarshal(data, &st) != nil || !st.valid() {
		return state{}, ErrStorage
	}
	return st, nil
}

func (st state) valid() bool {
	if st.Version != 1 || st.Enabled == st.EnabledAt.IsZero() || len(st.Records) > maxEntries {
		return false
	}
	seen := make(map[string]bool, len(st.Records))
	for _, r := range st.Records {
		if !validID(r.ID) || seen[r.ID] || !r.PlayedAt.After(st.ClearedAt) ||
			!validTarget(r.Target) || r.Device != r.Target.Name || !validSource(r.Source) ||
			r.Title != r.Source.Title || r.Title != DisplayTitle(r.Source) {
			return false
		}
		seen[r.ID] = true
	}
	return true
}

func (s *Store) write(st state) error {
	data, err := json.Marshal(st)
	if err != nil || len(data) > maxStateBytes {
		return ErrStorage
	}
	if err := config.WritePrivate(s.path(), data); err != nil {
		return ErrStorage
	}
	return nil
}

// withState serializes every read, change and expiry pass across Beam
// processes. A never-enabled store stays absent. The lock is independent of
// positions, queue and configuration writes.
func (s *Store) withState(ctx context.Context, create bool, use func(*state, time.Time) (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := os.Lstat(s.dir)
	if errors.Is(err, os.ErrNotExist) && !create {
		_, err := use(&state{Version: 1}, s.now().UTC())
		return err
	}
	if _, err := runtime.PrivateDir(s.dir); err != nil {
		return ErrStorage
	}
	if err := privateFile(s.lockPath()); err != nil {
		return ErrStorage
	}
	unlock, err := runtime.LockContext(ctx, s.lockPath(), 2*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrStorage
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// An interrupted atomic write can leave a private temporary file. Clean it
	// under the same lock, including on deletion/disable, before keeping state.
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return ErrStorage
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".records.json.") {
			if err := os.Remove(filepath.Join(s.dir, f.Name())); err != nil {
				return ErrStorage
			}
		}
	}
	st, err := s.read()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	before := len(st.Records)
	st.Records = slices.DeleteFunc(st.Records, func(r record) bool {
		return !r.PlayedAt.After(now.Add(-retention))
	})
	pruned := len(st.Records) != before
	changed, actionErr := use(&st, now)
	if changed || pruned {
		if err := s.write(st); err != nil {
			return err
		}
	}
	return actionErr
}

func validTarget(t Target) bool {
	return len(t.Name) <= 128 && config.IsTVKey(config.TVPrefix+t.Name) &&
		t.Identity != "" && len(t.Identity) <= maxRecordBytes && utf8.ValidString(t.Identity)
}

// IDs are the RFC 4648 base32 text emitted by crypto/rand.Text. Reject a
// malformed file that substitutes a source reference for an opaque ID.
func validID(id string) bool {
	if len(id) < 26 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}
