package cli

import (
	"errors"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// scheduleState is a schedule's state, as the list says it, and when it runs next: never, unless it's on
// and still fits the settings.
func scheduleState(settings *config.Dict, r schedule.Record, now time.Time) (state string, next time.Time) {
	switch err := error(nil); {
	case !r.Enabled && r.LastResult == "needs review":
		return "needs review", next
	case !r.Enabled:
		return "disabled", next
	case settings == nil:
		return "settings unavailable", next
	default:
		if err = validateSchedule(settings, r.Plan); errors.Is(err, schedule.ErrUnavailable) {
			return "inputs unavailable", next
		} else if err != nil {
			return "needs review", next
		}
	}
	if now.Before(r.Created) {
		now = r.Created
	}
	return "enabled", r.Rule.Next(now, r.LastClaim)
}

// comingUp is the next thing a schedule does to a device: a scene's name, or one action.
type comingUp struct {
	id, scene string
	at        time.Time
	action    schedule.Action
}

// comingUp is the next one of each TV and speaker that has any. It's for status, so a schedule file that
// can't be read is no schedules: `rimokon schedule list` says why.
func (b *beam) comingUp(settings *config.Dict, now time.Time) map[schedule.Selection]comingUp {
	rows, err := schedule.UserStore().Peek()
	if err != nil {
		return nil
	}
	all := map[schedule.Selection]comingUp{}
	for _, r := range rows {
		_, at := scheduleState(settings, r, now)
		if at.IsZero() {
			continue
		}
		for _, a := range r.Plan.Actions {
			to := schedule.Selection{Type: a.Target.Type, Name: a.Target.Name}
			if first, there := all[to]; !there || at.Before(first.at) {
				all[to] = comingUp{r.ID, r.Plan.Scene, at, a}
			}
		}
	}
	return all
}

// object is it as status --json has it, with the names that schedule list --json uses.
func (n comingUp) object() *py.Object {
	o := py.NewObject().Set("id", n.id).Set("at", n.at.Format(time.RFC3339))
	if n.scene != "" {
		return o.Set("scene", n.scene)
	}
	o.Set("command", n.action.Command)
	switch n.action.Command {
	case "vol", "wait-tv":
		o.Set("level", py.Number(strconv.Itoa(n.action.Level)))
	case "app":
		o.Set("app", n.action.App)
	}
	return o
}

// line is it in status: "vol 20, tomorrow 08:00".
func (n comingUp) line(now time.Time) string {
	what := "scene " + n.scene
	if n.scene == "" {
		what = n.action.Command
		switch what {
		case "vol", "wait-tv":
			what += " " + strconv.Itoa(n.action.Level)
		case "app":
			what += " " + n.action.App
		}
	}
	return what + ", " + whenNext(n.at, now)
}

// whenNext is a time at most a week from now, on this computer's clock.
func whenNext(at, now time.Time) string {
	at = at.In(now.Location())
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	clock := at.Format("15:04")
	switch day(at) {
	case day(now):
		return clock
	case day(now.AddDate(0, 0, 1)):
		return "tomorrow " + clock
	}
	return at.Weekday().String() + " " + clock
}
