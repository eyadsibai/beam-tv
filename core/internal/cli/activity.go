package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

const activityHelp = `rimokon [-t =TV] activity NAME [--plan]
rimokon [-t =TV] activity status
rimokon [-t =TV] activity stop [--keep]
rimokon [-t =TV] activity forget ID

Use a saved scene on one named LG TV and its linked audio output.
Supported lines: on first (wakes the TV), wait-tv, app NAME, input ID,
vol N, mute, unmute, wait SECONDS and off last. Use tv vol or tv mute
to choose the TV instead of its linked speaker. Give each property once.
Use --plan to see the steps without changing anything.
activity stop puts back settings that still match. Power stays as it is.
Use stop --keep to leave the room as it is. If a step got no reply, check
activity status. Use forget ID to clear that record without changing anything.
`

func (b *beam) activity(ctx context.Context, r *request) int {
	b.logAs = "-"
	if err := b.runActivity(ctx, r); err != nil {
		return b.die("activity: " + strings.TrimPrefix(err.Error(), "activity: "))
	}
	return 0
}

// runActivity resolves both endpoints once. Status and forget must remain
// available without opening a device or accepting any new pairing.
func (b *beam) runActivity(ctx context.Context, r *request) error {
	if r.tv == nil || r.tv.Value("name") == "" || r.tv.Value("host") == "" {
		return errors.New("pick one saved TV with -t =NAME")
	}
	if b.wantSp != "" {
		return errors.New("use the TV's linked speaker; omit -s")
	}
	args := r.words[1:]
	if len(args) < 1 || len(args) > 2 {
		return errors.New("see: rimokon activity --help")
	}
	verb := args[0]
	flag := ""
	if len(args) == 2 {
		flag = args[1]
	}
	var status, stop, forget bool
	switch verb {
	case "status":
		status = len(args) == 1
	case "stop":
		stop = len(args) == 1 || flag == "--keep"
	case "forget":
		forget = flag != ""
	default:
		if len(args) == 1 || flag == "--plan" {
			break
		}
		return errors.New("see: rimokon activity --help")
	}
	if (verb == "status" || verb == "stop" || verb == "forget") && !status && !stop && !forget {
		return errors.New("see: rimokon activity --help")
	}
	name := r.tv.Value("name")
	store := activityStore(name)
	if forget || status || stop && flag == "--keep" {
		return b.localActivity(ctx, name, store, flag, stop)
	}
	var (
		plan []activityStep
		err  error
	)
	if !stop {
		plan, err = b.selectedActivity(verb)
		if err != nil {
			return err
		}
	}
	if !device.About(r.kind).Activities {
		return errors.New("this driver cannot yet read and confirm activity settings")
	}
	if config.OtherAddress(r.kind) != "" {
		return errors.New("use the saved TV address without an override")
	}
	b.exportFor(r)
	var linked *config.Dict
	if config.LinkedSpeaker(r.tv) != "" {
		linked, err = config.ResolveSpeaker(config.LinkedSpeaker(r.tv), r.tv, r.snapshot.Values, false)
	}
	if err != nil {
		return err
	}

	sp, ok := speakerOf(linked)
	if config.LinkedSpeaker(r.tv) != "" && (!ok || sp.Name != config.LinkedSpeaker(r.tv)) {
		return errors.New("select a named linked speaker")
	}
	if ok && !device.AboutSpeaker(sp.Kind).ActivityAudio {
		return errors.New("this speaker cannot confirm activity levels and mute")
	}
	tv, err := device.Open(tvConfig(name, r.tv))
	if err != nil {
		return err
	}
	if !stop {
		if err := b.reviewActivity(name, sp.Name, plan, flag); err != nil || flag == "--plan" {
			return err
		}
	}
	target := &activityTarget{tv: tv, settings: r.snapshot.Values, name: name, linked: sp.Name}
	outputs := []device.AudioTarget{{Output: "tv", Info: tv.Info()}}
	if ok {
		target.audio, err = device.OpenSpeaker(sp)
		if err != nil {
			return err
		}
		dest := device.AudioTarget{Output: "speaker", Info: target.audio.Info(), Channel: sp.Field("zone")}
		if locate, yes := target.audio.(device.SpeakerAudioOutput); yes {
			dest, target.audio, err = locate.AudioOutput(ctx)
			if err != nil {
				return err
			}
		}
		outputs = append(outputs, dest)
	}
	var keys []string
	for _, output := range outputs {
		ids := output.PolicyLockNames(ctx)
		if len(ids) == 0 {
			return errors.New("cannot identify this physical output")
		}
		keys = append(keys, ids...)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)

	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	release, err := lockActivity(wait, append(slices.Clone(keys), "name/"+name))
	if err != nil {
		return errors.New("an activity is using this TV or speaker")
	}
	defer release()
	current, err := store.load()
	if err != nil {
		return err
	}
	if stop && current == nil {
		fmt.Fprintln(b.stdout, "no activity on", name)
		return nil
	}
	if stop && !slices.ContainsFunc(current.Steps, activityStep.owned) {
		current.print(b.stdout)
		if current.pending() {
			return errors.New("check what happened on the TV or speaker, then use activity stop --keep")
		}
		return os.Remove(store.path)
	}
	if current != nil && !stop {
		current.print(b.stdout)
		return errors.New("already started or interrupted; check activity status before starting another")
	}
	if !stop && plan[0].Field == "power" && plan[0].Wanted == "on" {
		if err := b.wakeForActivity(ctx, name, r.kind, tv, plan); err != nil {
			return err
		}
	}
	gen := target.identity(ctx, r.snapshot.Values, keys)
	if gen == "" {
		return errors.New("cannot confirm the original TV or speaker; left both alone")
	}
	if stop && (current.Generation != gen || current.TV != name || !slices.Equal(current.Outputs, keys)) {
		return errors.New("the TV or linked speaker changed; left both alone")
	}
	if !stop {
		j := activityLog{TV: name, Scene: verb, Generation: gen, Steps: plan, Outputs: keys}
		data, _ := json.Marshal(plan)
		j.Revision = fmt.Sprintf("%x", sha256.Sum256(data))
		current = &j
	}
	work, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	session, err := tv.Connect(work, device.PairNever)
	if err != nil {
		return err
	}
	defer session.Close()
	target.session = session
	if known, ok := session.(interface{ AudioDestination() device.AudioTarget }); ok {
		actual := known.AudioDestination()
		for _, key := range actual.PolicyLockNames(work) {
			if !slices.Contains(keys, key) {
				return errors.New("the TV moved; check it before continuing")
			}
		}
		outputs[0] = actual
	}
	target.outputs = outputs
	ops := target.ops(keys)
	if !stop {
		if err := target.preflight(work, plan); err != nil {
			return err
		}
		if ops.generation() != current.Generation {
			return errors.New("the device or settings changed during preflight")
		}
		if err := store.reserve(current); err != nil {
			return err
		}
	}
	if stop {
		// The owner's stop command asks us to put back matching settings.
		err = store.undo(work, current, ops, true)
	} else {
		err = store.apply(work, current, ops)
	}
	current.print(b.stdout)
	if !current.remaining() && (stop || err != nil) {
		return errors.Join(err, os.Remove(store.path))
	}
	return err
}

// wakeForActivity turns the TV on as the plain scene would, and waits for it as its wait-tv says. The
// record leaves that out: stopping leaves the power as it is.
func (b *beam) wakeForActivity(ctx context.Context, name, kind string, tv device.Driver, plan []activityStep) error {
	if (&command{beam: b, drv: tv, tv: name, kind: kind}).on(ctx) != 0 {
		return errors.New("the TV didn't turn on; nothing else ran")
	}
	var wait []string
	if len(plan) > 1 && plan[1].Field == "wait-tv" {
		wait = []string{plan[1].Wanted}
	}
	if b.waitTV(ctx, name, wait) != 0 {
		return errors.New("the TV didn't answer; nothing else ran")
	}
	return nil
}

// localActivity works even when a speaker was unlinked, the TV is asleep,
// or the device won't answer after a command with an uncertain result.
func (b *beam) localActivity(ctx context.Context, name string, store journalFile, id string, keep bool) error {
	if id != "" {
		wait, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		release, err := lockActivity(wait, []string{"name/" + name})
		if err != nil {
			return err
		}
		defer release()
		j, err := store.load()
		if err != nil {
			return err
		}
		if j == nil && keep {
			fmt.Fprintln(b.stdout, "no activity on", name)
			return nil
		}
		if j == nil || (!keep && j.ID != id) {
			return errors.New("check the exact ID with activity status")
		}
		if err := os.Remove(store.path); err != nil {
			return err
		}
		if keep {
			fmt.Fprintln(b.stdout, "kept the room as it is")
		} else {
			fmt.Fprintln(b.stdout, "forgot the record; no device was changed")
		}
		return nil
	}
	j, err := store.load()
	if err != nil {
		return err
	}
	if j == nil {
		fmt.Fprintln(b.stdout, "no activity on", name)
		return nil
	}
	j.print(b.stdout)
	return nil
}

func (b *beam) reviewActivity(name, speaker string, plan []activityStep, flag string) error {
	if speaker == "" {
		used := map[string]bool{}
		for _, step := range plan {
			field := strings.TrimPrefix(step.Field, "tv.")
			if used[field] && field != "wait" {
				return fmt.Errorf("the TV is the only output; set %s once", field)
			}
			used[field] = true
		}
	}
	if !slices.ContainsFunc(plan, func(st activityStep) bool {
		return !(st.Field == "power" && st.Wanted == "on") && st.Field != "wait" && st.Field != "wait-tv"
	}) {
		return errors.New("a lone wake cannot be undone; use on directly")
	}
	if flag == "--plan" {
		fmt.Fprintf(b.stdout, "plan for %s", name)
		if speaker != "" {
			fmt.Fprintf(b.stdout, " with %s", speaker)
		}
		fmt.Fprintln(b.stdout)
		for _, st := range plan {
			fmt.Fprintf(b.stdout, "  line %d  %s %s\n", st.Line, st.Field, st.Wanted)
		}
		fmt.Fprintln(b.stdout, "Use activity stop to put back settings that still match. Power stays as it is.")
	}

	return nil
}

func (j activityLog) print(out io.Writer) {
	fmt.Fprintf(out, "%s on %s (ID %s)\n", j.Scene, j.TV, j.ID)
	for _, step := range j.Steps {
		fmt.Fprintf(out, "  line %d  %s %s -> %s: %s\n", step.Line, step.Field, step.Before, step.Wanted, step.Outcome)
	}
	if j.pending() {
		fmt.Fprintln(out, "A step got no clear answer. Check the TV and speaker. Rimokon leaves that step alone.")
		fmt.Fprintf(out, "To leave everything as it is and clear the record: %s -t =%s activity forget %s\n", naming.Command(), j.TV, j.ID)
	}
	if slices.ContainsFunc(j.Steps, activityStep.owned) {
		fmt.Fprintln(out, "Put back what still matches: "+naming.Command()+" -t ="+j.TV+" activity stop")
	}
}

func outputGeneration(name string, settings *config.Dict, keys []string) string {
	_, tvs := config.TVs(settings)
	tv := tvs[name]
	if tv == nil {
		return ""
	}
	_, sp := config.Speakers(settings)
	h := sha256.New()
	linked := config.LinkedSpeaker(tv)
	for index, d := range []*config.Dict{tv, sp[linked]} {
		fmt.Fprintf(h, "output:%d\n", index)
		if d == nil {
			continue
		}
		fields := d.Keys()
		slices.Sort(fields)
		for _, key := range fields {
			fmt.Fprintf(h, "%q=%q\n", key, d.Value(key))
		}
	}
	for _, k := range keys {
		fmt.Fprintf(h, "%q\n", k)
	}
	// A replacement at the same address can get a fresh pairing. Only
	// its digest enters this fingerprint, never a credential in the record.
	kind := tv.Value("kind")
	file := pair.Path(kind, name, device.About(kind).Key)
	key, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return ""
	}
	h.Write(key)
	return fmt.Sprintf("%x", h.Sum(nil))
}
