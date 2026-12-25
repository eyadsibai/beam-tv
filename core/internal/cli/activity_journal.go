package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The journal is the record of effects, not an executable scene. Never
// run words from it or retry an operation whose answer was lost.
type activityStep struct {
	Field, Before, Wanted, Applied, Outcome string
	Line                                    int
}

type activityLog struct {
	// Checksum detects a partial edit or disk corruption, not malicious edits by the owner.
	Checksum                            string
	Version                             int
	ID, TV, Scene, Revision, Generation string
	Outputs                             []string
	Steps                               []activityStep
}

func (s activityStep) owned() bool { return s.Outcome == "confirmed" }

func (j activityLog) pending() bool {
	for _, s := range j.Steps {
		switch s.Outcome {
		case "intent", "in-flight", "unknown", "restoring":
			return true
		}
	}
	return false
}

func (j activityLog) remaining() bool {
	return j.pending() || slices.ContainsFunc(j.Steps, activityStep.owned)
}

type journalFile struct{ path string }

func activityStore(name string) journalFile {
	return journalFile{filepath.Join(config.StateDir(), "activities", fmt.Sprintf("%x.json", sha256.Sum256([]byte(name))))}
}

func (s journalFile) load() (*activityLog, error) {
	if parent, err := os.Lstat(filepath.Dir(s.path)); err == nil && !parent.IsDir() {
		return nil, errors.New("unsafe activity directory")
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	st, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 1<<20 {
		return nil, errors.New("unsafe activity journal")
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	var j activityLog
	if err := json.Unmarshal(data, &j); err != nil || j.Version != 1 || j.ID == "" || j.TV == "" || len(j.Steps) > 128 || activityStore(j.TV).path != s.path {
		return nil, errors.New("unrecognized activity journal; inspect it before recovery")
	}
	expected := j.Checksum
	j.Checksum = ""
	b, err := json.Marshal(j)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != expected {
		return nil, errors.New("the activity record changed; inspect it before recovery")
	}
	j.Checksum = expected
	return &j, nil
}

// The intent must survive an abrupt exit, including between rename and a
// write to the device. Persist the contents and the directory entry.
func (s journalFile) save(j *activityLog) error {
	j.Version = 1
	if j.ID == "" {
		j.ID = rand.Text()
	}
	j.Checksum = ""
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	j.Checksum = fmt.Sprintf("%x", sha256.Sum256(raw))
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("activity record too large")
	}
	if info, statErr := os.Lstat(filepath.Dir(s.path)); statErr == nil && !info.IsDir() {
		return errors.New("activity directory is a link or file")
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	if err = config.WritePrivate(s.path, data); err != nil {
		return err
	}
	for _, path := range []string{s.path, filepath.Dir(s.path)} {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		err = f.Sync()
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// Each output has its own lock. All callers take the same order so a
// speaker shared by two rooms can never have two owners.
func lockActivity(ctx context.Context, outputs []string) (func(), error) {
	keys := slices.Clone(outputs)
	slices.Sort(keys)
	var unlocks []func()
	release := func() {
		for _, drop := range slices.Backward(unlocks) {
			drop()
		}
	}
	for _, key := range slices.Compact(keys) {
		drop, err := config.LockState(ctx, fmt.Sprintf("activity-%x.lock", sha256.Sum256([]byte(key))))
		if err != nil {
			release()
			return nil, err
		}
		unlocks = append(unlocks, drop)
	}
	return release, nil
}

// The caller holds every output reservation. A competing room with a
// shared speaker cannot pass this scan before our first durable write.
func (s journalFile) reserve(j *activityLog) error {
	entries, err := os.ReadDir(filepath.Dir(s.path))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range entries {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		other, err := (journalFile{filepath.Join(filepath.Dir(s.path), file.Name())}).load()
		if err != nil {
			return err
		}
		if other == nil {
			continue
		}
		for _, key := range other.Outputs {
			if slices.Contains(j.Outputs, key) {
				return fmt.Errorf("another activity uses that output; check -t =%s activity status", other.TV)
			}
		}
	}
	return s.save(j)
}

// compare is present only with a device-side conditional write. A read
// followed by a write cannot prove that the handheld hasn't won the race.
type activityIO struct {
	outputs    []device.AudioTarget
	read       func(context.Context, string) (string, error)
	write      func(context.Context, string, string) error
	generation func() string
	check      func(string, string) error
	compare    func(ctx context.Context, property, seen, prior string) (bool, error)
}

// Use the volume writer lock for one audio step only. An activity still
// reserves the room against another activity, but an arrow, app, input
// or a person changing the volume during a wait must get through.
func (a activityIO) guard(ctx context.Context, field string, run func(context.Context) error) error {
	switch field {
	case "mute", "volume", "tv.mute", "tv.volume":
		if len(a.outputs) > 0 {
			target := a.outputs[0]
			if len(a.outputs) > 1 && !strings.HasPrefix(field, "tv.") {
				target = a.outputs[1]
			}
			return target.WithVolumePolicy(ctx, run)
		}
	}
	return run(ctx)
}

func (s journalFile) apply(ctx context.Context, j *activityLog, a activityIO) error {
	err := s.start(ctx, j, a)
	if err == nil || ctx.Err() != nil {
		return err
	}
	recoverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	return errors.Join(err, s.undo(recoverCtx, j, a, false))
}

func (s journalFile) start(ctx context.Context, j *activityLog, a activityIO) error {
	for i := range j.Steps {
		step := &j.Steps[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		if step.Field == "wait-tv" { // before the first step
			step.Outcome = "waited"
			continue
		}
		if step.Field == "wait" {
			d, err := time.ParseDuration(step.Wanted)
			if err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
			step.Outcome = "waited"
			continue
		}
		if err := a.guard(ctx, step.Field, func(ctx context.Context) error {
			return s.applyStep(ctx, j, step, a)
		}); err != nil {
			return err
		}
	}
	return s.save(j)
}

func (s journalFile) applyStep(ctx context.Context, j *activityLog, step *activityStep, a activityIO) error {
	if j.Generation != a.generation() {
		return errors.New("activity target or settings changed")
	}
	if err := a.check(step.Field, step.Wanted); err != nil {
		return err
	}
	old, err := a.read(ctx, step.Field)
	if err != nil {
		return fmt.Errorf("can't read %s before line %d: %w", step.Field, step.Line, err)
	}
	step.Before = old
	if old == step.Wanted {
		step.Outcome = "unchanged"
		return nil
	}
	step.Outcome = "in-flight"
	if err = s.save(j); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if j.Generation != a.generation() {
		step.Outcome = "changed target"
		return errors.Join(errors.New("activity settings or output changed; left it alone"), s.save(j))
	}
	err = a.write(ctx, step.Field, step.Wanted)
	step.Outcome = "unknown"
	if err == nil && j.Generation != a.generation() {
		err = errors.New("the activity output changed while confirming the write")
	}
	if err == nil {
		observed, e := a.read(ctx, step.Field)
		if e != nil {
			err = e
		} else if observed != step.Wanted {
			err = fmt.Errorf("could not confirm %s", step.Field)
		} else {
			step.Applied = observed
			step.Outcome = "confirmed"
		}
	}
	if e := s.save(j); e != nil {
		return e
	}
	if err != nil {
		return fmt.Errorf("activity line %d: %w", step.Line, err)
	}
	return nil
}

// undo is shared by stop and startup recovery. Irreconcilable changes are
// retired. Unknown outcomes remain visible until explicitly forgotten.
func (s journalFile) undo(ctx context.Context, j *activityLog, a activityIO, requested bool) error {
	var skipped error
	for i := len(j.Steps) - 1; i >= 0; i-- {
		step := &j.Steps[i]
		if !step.owned() {
			continue
		}
		err := a.guard(ctx, step.Field, func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if j.Generation != a.generation() {
				return errors.New("activity settings or output changed; left it alone")
			}
			observed, err := a.read(ctx, step.Field)
			switch {
			case err != nil:
				skipped = errors.Join(skipped, fmt.Errorf("can't recheck %s: %w", step.Field, err))
				return nil
			case observed != step.Applied:
				step.Outcome = "changed by someone else"
			case step.Field == "power" || step.Before == "":
				step.Outcome = "left alone"
			case !requested && a.compare == nil:
				return nil
			default:
				if err := a.check(step.Field, step.Before); err != nil {
					skipped = errors.Join(skipped, fmt.Errorf("%s left as it is: %w", step.Field, err))
					return nil
				}
				step.Outcome = "restoring"
				if err := s.save(j); err != nil {
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if j.Generation != a.generation() {
					step.Outcome = "changed target"
					return errors.Join(errors.New("changed output; skipped restore"), s.save(j))
				}
				ok := true
				if a.compare != nil {
					ok, err = a.compare(ctx, step.Field, step.Applied, step.Before)
				} else {
					// Explicit, user-directed restore is a fresh command. Recheck
					// at the write boundary and never retry an ambiguous result.
					current, readErr := a.read(ctx, step.Field)
					if readErr != nil {
						return readErr
					}
					ok = current == step.Applied
					if ok {
						if j.Generation != a.generation() {
							step.Outcome = "changed target"
							return errors.Join(errors.New("output changed; left it alone"), s.save(j))
						}
						err = a.write(ctx, step.Field, step.Before)
					}
				}
				step.Outcome = "unknown"
				if err == nil && !ok {
					step.Outcome = "changed by someone else"
				}
				if err == nil && ok {
					var after string
					after, err = a.read(ctx, step.Field)
					if err == nil && after == step.Before {
						step.Outcome = "restored"
					} else if err == nil {
						err = errors.New("restore was not confirmed")
					}
				}
				if e := s.save(j); e != nil {
					return e
				}
				if err != nil {
					return fmt.Errorf("restoring %s: %w", step.Field, err)
				}
				return nil
			}
			if err := s.save(j); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return errors.Join(skipped, err)
		}
	}
	return skipped
}
