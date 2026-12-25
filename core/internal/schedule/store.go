package schedule

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/message"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const sleepCleanupResult = "off delivered; sleep timer cleanup failed"

// ErrSleepCleanup identifies a completed off action whose matching timer
// could not be safely revoked. It is recorded distinctly and never retried.
var ErrSleepCleanup = errors.New(sleepCleanupResult)

type Record struct {
	ID             string          `json:"id"`
	Rule           Rule            `json:"rule"`
	Plan           Plan            `json:"plan"`
	Created        time.Time       `json:"created"`
	Enabled        bool            `json:"enabled"`
	LastClaim      string          `json:"last_claim,omitempty"`
	LastResult     string          `json:"last_result,omitempty"`
	invalid        json.RawMessage // uninterpreted record retained until the user removes it
	invalidChanged bool            // disarm and mark for review on the next state write
}

type Store struct {
	Dir  string
	warn func(id, result string)
}

func UserStore() Store {
	return Store{Dir: filepath.Join(config.StateDir(), "schedule"), warn: func(id, result string) {
		rimokonlog.LogSafe("schedule", "WARN", "schedule "+id+" "+result, "")
	}}
}

func (s Store) warnResult(id, result string) {
	if s.warn != nil && (result == sleepCleanupResult || result == "failed" || result == "needs review" || result == "missed" || result == "unavailable") {
		s.warn(id, result)
	}
}

type fileState struct {
	Version int               `json:"version"`
	Records []json.RawMessage `json:"records"`
}

var idPattern = regexp.MustCompile(`^[a-f0-9]{24}$`)
var revisionPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var scenePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func SceneName(name string) bool { return scenePattern.MatchString(name) }
func (p Plan) valid() bool {
	if len(p.Actions) == 0 || len(p.Actions) > 64 || len(p.Revisions) > 64 {
		return false
	}
	if p.Scene != "" && (!SceneName(p.Scene) || !revisionPattern.MatchString(p.Revisions[p.Scene])) {
		return false
	}
	for name, rev := range p.Revisions {
		if !SceneName(name) || !revisionPattern.MatchString(rev) {
			return false
		}
	}
	waits := 0
	for _, a := range p.Actions {
		if (a.Target.Type != "tv" && a.Target.Type != "speaker") || !config.IsName(a.Target.Name) || !revisionPattern.MatchString(a.Target.Revision) ||
			a.Target.MACRevision != "" && !revisionPattern.MatchString(a.Target.MACRevision) {
			return false
		}
		if a.Text != "" && a.Command != "message" {
			return false
		}
		switch a.Command {
		case "message":
			if a.Target.Type != "tv" || a.Level != 0 || a.App != "" || message.Check(message.Options{Text: a.Text}) != nil {
				return false
			}
		case "on", "off", "mute", "unmute", "play", "pause", "stop":
			if a.Level != 0 || a.App != "" {
				return false
			}
		case "vol":
			if a.Level < 0 || a.Level > 100 || a.App != "" {
				return false
			}
		case "wait-tv":
			waits += a.Level
			if waits > 120 || a.Level < 1 || a.Level > 60 || a.App != "" {
				return false
			}
		case "app":
			app := apps.Find(a.App)
			if app == nil || app.Label != a.App || a.Level != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (s Store) read() ([]Record, error) {
	path := filepath.Join(s.Dir, "schedules.json")
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("can't read Rimokon's schedules safely")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var saved fileState
	if json.Unmarshal(data, &saved) != nil || saved.Version != 1 {
		return nil, errors.New("Rimokon's schedule file is invalid")
	}
	seen := map[string]bool{}
	rows := make([]Record, 0, len(saved.Records))
	for _, raw := range saved.Records {
		// A valid unique ID is required even for an unsupported record: it
		// is the only safe handle with which the user can remove it.
		var id struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &id) != nil || !idPattern.MatchString(id.ID) || seen[id.ID] {
			return nil, errors.New("Rimokon's schedule file is invalid")
		}
		seen[id.ID] = true
		var r Record
		decodeErr := json.Unmarshal(raw, &r)
		if decodeErr != nil || !r.valid() {
			// Do not expose or execute rejected actions. Preserve their raw
			// records on unrelated writes, so they can still be inspected or
			// removed by ID; a bad record never blocks a valid neighbour.
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, errors.New("Rimokon's schedule file is invalid")
			}
			dirty := string(fields["enabled"]) != "false" || string(fields["last_result"]) != `"needs review"`
			fields["enabled"] = json.RawMessage("false")
			fields["last_result"] = json.RawMessage(`"needs review"`)
			disarmed, err := json.Marshal(fields)
			if err != nil {
				return nil, err
			}
			safe := Record{ID: id.ID, LastResult: "needs review", invalid: disarmed, invalidChanged: dirty}
			if _, err := ParseRule(r.Rule.Days, r.Rule.Clock, r.Rule.Zone); err == nil {
				safe.Rule = r.Rule
			}
			r = safe
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func (r Record) valid() bool {
	_, err := ParseRule(r.Rule.Days, r.Rule.Clock, r.Rule.Zone)
	if err != nil || !r.Plan.valid() || r.Created.IsZero() {
		return false
	}
	if r.LastClaim != "" {
		if _, err := time.Parse("2006-01-02", r.LastClaim); err != nil {
			return false
		}
	}
	switch r.LastResult {
	case "", "claimed", "succeeded", "failed", sleepCleanupResult, "needs review", "missed", "unavailable", tvOffResult:
		return true
	default:
		return false
	}
}

// write publishes a synced record before the caller can send an action. Both
// data and the directory entry are synced so a power loss cannot rewind a claim.
func (s Store) write(records []Record) error {
	saved := fileState{Version: 1, Records: make([]json.RawMessage, 0, len(records))}
	for _, r := range records {
		if r.invalid != nil {
			saved.Records = append(saved.Records, r.invalid)
			continue
		}
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		saved.Records = append(saved.Records, data)
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, ".schedule-")
	if err != nil {
		return err
	}
	path := f.Name()
	defer os.Remove(path)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(path, filepath.Join(s.Dir, "schedules.json")); err != nil {
		return err
	}
	dir, err := os.Open(s.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s Store) locked(ctx context.Context, fn func([]Record) error) error {
	if _, err := runtime.PrivateDir(s.Dir); err != nil {
		return err
	}
	unlock, err := runtime.LockContext(ctx, filepath.Join(s.Dir, ".lock"), 45*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	records, err := s.read()
	if err != nil {
		return err
	}
	return fn(records)
}
func (s Store) List(ctx context.Context) ([]Record, error) {
	if _, err := os.Lstat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var result []Record
	err := s.locked(ctx, func(rows []Record) error { result = rows; return nil })
	return result, err
}

// Peek is List for a status, which is asked for every few seconds: it takes no lock. The file is replaced in
// one go, so what it reads is whole.
func (s Store) Peek() ([]Record, error) { return s.read() }

func (s Store) Add(ctx context.Context, rule Rule, plan Plan, now time.Time, install func() error) (Record, error) {
	if _, err := ParseRule(rule.Days, rule.Clock, rule.Zone); err != nil {
		return Record{}, err
	}
	if !plan.valid() {
		return Record{}, errors.New("invalid scheduled action")
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Record{}, err
	}
	r := Record{ID: hex.EncodeToString(id[:]), Rule: rule, Plan: plan, Created: now, Enabled: true}
	err := s.locked(ctx, func(rows []Record) error {
		if install != nil {
			if err := install(); err != nil {
				return err
			}
		}
		return s.write(append(rows, r))
	})
	return r, err
}
func active(rows []Record) bool {
	return slices.ContainsFunc(rows, func(r Record) bool { return r.Enabled })
}
func (s Store) Change(ctx context.Context, id string, remove bool, stop func(removeUnits bool) error) error {
	if !idPattern.MatchString(id) {
		return errors.New("no schedule with that ID")
	}
	return s.locked(ctx, func(rows []Record) error {
		idx := slices.IndexFunc(rows, func(r Record) bool { return r.ID == id })
		if idx < 0 {
			return errors.New("no schedule with that ID")
		}
		if remove {
			rows = slices.Delete(rows, idx, idx+1)
		} else {
			rows[idx].Enabled = false
		}
		if err := s.write(rows); err != nil {
			return err
		}
		if !active(rows) && stop != nil {
			return stop(remove && len(rows) == 0)
		}
		return nil
	})
}
func (s Store) StopIfIdle(ctx context.Context, stop func() error) error {
	return s.locked(ctx, func(rows []Record) error {
		if !active(rows) {
			return stop()
		}
		return nil
	})
}

// RunDue is invoked by the per-user timer. Its worker lock prevents overlapping
// execution. A claim survives a crash and remains consumed even if delivery
// failed or was ambiguous. Future dates remain independent occurrences.
func (s Store) RunDue(ctx context.Context, now func() time.Time, run func(context.Context, Plan) error) error {
	return Worker{Store: s, Now: now, Run: run}.Tick(ctx)
}

// Worker holds a single lock across review, claim, action and idle cleanup.
// Review and Stop are optional for callers without a managed timer.
type Worker struct {
	Store  Store
	Now    func() time.Time
	Run    func(context.Context, Plan) error
	Review func(Plan) (Plan, error)
	Stop   func() error
}

func (w Worker) Tick(ctx context.Context) error {
	unlock, err := runtime.LockExistingDir(w.Store.Dir)
	if errors.Is(err, runtime.ErrBusy) || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	if w.Review != nil {
		if err := w.Store.Review(ctx, w.Review); err != nil {
			return errors.New("couldn't check scheduled settings")
		}
	}
	if err := w.Store.runDue(ctx, w.Now, w.Run); err != nil {
		return err
	}
	if w.Stop != nil {
		if err := w.Store.StopIfIdle(ctx, w.Stop); err != nil {
			return errors.New("couldn't stop the idle schedule timer")
		}
	}
	return nil
}

func (s Store) runDue(ctx context.Context, now func() time.Time, run func(context.Context, Plan) error) error {
	// Remember occurrences this worker saw while another action was waiting.
	// If their grace expires in the queue, durably consume them as missed.
	pending := map[string]string{}
	for ctx.Err() == nil {
		var claimed Record
		err := s.locked(ctx, func(rows []Record) error {
			at := now()
			changed := false
			var missed []string
			for i, r := range rows {
				if !r.Enabled {
					delete(pending, r.ID)
					continue
				}
				if date := pending[r.ID]; date != "" && r.Rule.expired(date, at) {
					if r.LastClaim != date {
						rows[i].LastClaim = date
						rows[i].LastResult = "missed"
						missed = append(missed, r.ID)
						changed = true
					}
					delete(pending, r.ID)
				}
				if date := r.Rule.Due(at, r.Created, rows[i].LastClaim); date != "" {
					if claimed.ID == "" {
						rows[i].LastClaim = date
						rows[i].LastResult = "claimed"
						claimed = rows[i]
						delete(pending, r.ID)
						changed = true
					} else {
						pending[r.ID] = date
					}
				}
			}
			if !changed {
				return nil
			}
			if err := s.write(rows); err != nil {
				return err
			}
			for _, id := range missed {
				s.warnResult(id, "missed")
			}
			return nil
		})
		if err != nil {
			return err
		}
		if claimed.ID == "" {
			return nil
		}
		// No state lock is held while a device answers. List/remove remain
		// usable; a removed record is never resurrected when the action ends.
		call, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err = run(call, claimed.Plan)
		cancel()
		result := "succeeded"
		if errors.Is(err, ErrChanged) {
			result = "needs review"
		} else if errors.Is(err, ErrSleepCleanup) {
			result = sleepCleanupResult
		} else if errors.Is(err, ErrTVOff) {
			result = tvOffResult
		} else if errors.Is(err, ErrUnavailable) {
			result = "unavailable"
		} else if err != nil {
			result = "failed"
		}
		if err := s.locked(ctx, func(rows []Record) error {
			idx := slices.IndexFunc(rows, func(r Record) bool { return r.ID == claimed.ID && r.LastClaim == claimed.LastClaim })
			if idx < 0 || rows[idx].LastResult == "needs review" {
				return nil // removal or review during an in-flight action wins
			}
			rows[idx].LastResult = result
			if result == "needs review" {
				rows[idx].Enabled = false
			}
			if err := s.write(rows); err != nil {
				return err
			}
			s.warnResult(claimed.ID, result)
			return nil
		}); err != nil {
			return fmt.Errorf("recording schedule result: %w", err)
		}
	}
	return ctx.Err()
}

// Review disables any plan whose exact saved inputs have changed, even before
// it is due. Verification is local and has no device effects.
func (s Store) Review(ctx context.Context, verify func(Plan) (Plan, error)) error {
	return s.locked(ctx, func(rows []Record) error {
		var stopped []string
		changed := false
		for i := range rows {
			if rows[i].invalidChanged {
				stopped = append(stopped, rows[i].ID)
				changed = true
				continue
			}
			if !rows[i].Enabled {
				continue
			}
			fresh, err := verify(rows[i].Plan)
			if errors.Is(err, ErrChanged) {
				rows[i].Enabled = false
				rows[i].LastResult = "needs review"
				stopped = append(stopped, rows[i].ID)
				changed = true
			} else if err == nil && !slices.Equal(rows[i].Plan.Actions, fresh.Actions) {
				rows[i].Plan = fresh
				changed = true
			}
		}
		if !changed {
			return nil
		}
		if err := s.write(rows); err != nil {
			return err
		}
		for _, id := range stopped {
			s.warnResult(id, "needs review")
		}
		return nil
	})
}

// DisableAll is the uninstall boundary. Attempt to stop the owned timer even
// if its saved schedules cannot be read. Disarm readable schedules even if
// systemd is unavailable, so a later install cannot reactivate them. An active
// timer known to belong to a different store must be left entirely alone.
func (s Store) DisableAll(ctx context.Context, stop func() error) error {
	if _, err := os.Lstat(s.Dir); errors.Is(err, os.ErrNotExist) {
		// The systemd timer name is shared by stores. Even when this store
		// has never existed, uninstall must check for a timer elsewhere.
		return stop()
	}
	if _, err := runtime.PrivateDir(s.Dir); err != nil {
		return err
	}
	unlock, err := runtime.LockContext(ctx, filepath.Join(s.Dir, ".lock"), 45*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	rows, readErr := s.read()
	stopErr := stop()
	if errors.Is(stopErr, ErrForeignTimer) {
		return stopErr
	}
	if readErr != nil {
		return errors.Join(readErr, stopErr)
	}
	if !active(rows) && !slices.ContainsFunc(rows, func(r Record) bool { return r.invalidChanged }) {
		return stopErr
	}
	for i := range rows {
		rows[i].Enabled = false
	}
	return errors.Join(stopErr, s.write(rows))
}
