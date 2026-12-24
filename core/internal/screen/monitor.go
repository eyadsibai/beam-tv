package screen

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	ruleWord  = regexp.MustCompile(`^[A-Za-z0-9x@.,-]+$`)
	scaleWord = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

// extend makes sure the virtual monitor is there, with the mode, position and scale asked
// for, and returns its name.
func (s *Screen) extend(ctx context.Context, o Options, undo *undoList) (string, error) {
	if err := s.reach(ctx); err != nil {
		return "", err
	}
	out, ok := s.look(ctx)
	if !ok {
		return "", noAnswer(ctx)
	}
	if out != "" {
		was, ok := s.find(ctx, out)
		if !ok {
			return "", noAnswer(ctx)
		}
		undo.add(monitorLimit, named(theMonitors), func(ctx context.Context) { s.resetRule(ctx, was) })
	} else {
		var err error
		if out, err = s.create(ctx, undo); err != nil {
			return "", err
		}
	}
	if err := note(s.outFile(), out); err != nil {
		return "", err
	}
	// hyprmoncfg may set the new monitor up itself: let it, and leave one the user has saved
	// a profile for alone
	if !s.pause(ctx, 350*time.Millisecond) {
		return "", ctx.Err()
	}
	if s.hasProfile(out) {
		return out, nil
	}
	return out, s.setRule(ctx, out, o)
}

// create has Hyprland make the virtual monitor, and finds what it's called: an older
// Hyprland picks a name itself.
func (s *Screen) create(ctx context.Context, undo *undoList) (string, error) {
	was := s.Hypr.Monitors(ctx, true)
	if was == nil { // no answer isn't no monitors: the user's own would look new
		return "", noAnswer(ctx)
	}
	s.strays(was)
	before := names(was)
	if slices.Contains(before, monitor) { // not noted: the user's own, or the note was lost
		return "", failf("there's a monitor called %s already that rimokon screen has no note of making; "+
			"if you don't need it, remove it and try again: hyprctl output remove %s", monitor, monitor)
	}
	// Noted before it's there: killed right after, the next off still finds it (own), or says
	// which it may be (strays)
	pending := strings.Join(append([]string{monitor + "?"}, slices.DeleteFunc(slices.Clone(before), func(n string) bool { return !virtual(n) })...), " ")
	if err := note(s.outFile(), pending); err != nil {
		return "", err
	}
	// added is the one made: TV, or, when that doesn't come, the only other new one. One that
	// another program makes just then isn't taken for it
	added := func(ctx context.Context, look int) (string, bool) {
		now := s.Hypr.Monitors(ctx, true)
		fresh := slices.DeleteFunc(names(now), func(n string) bool { return !virtual(n) || slices.Contains(before, n) })
		switch {
		case slices.Contains(fresh, monitor):
			return monitor, true
		case len(fresh) == 1 && look >= 5:
			return fresh[0], true
		}
		return "", now != nil
	}
	out, done := "", false
	undo.add(monitorLimit, func() string {
		if done { // it never came
			return ""
		}
		return theMonitors
	}, func(ctx context.Context) {
		ok := true
		for i := 0; out == "" && i < 10; i++ { // stopped as it was made: it may be a moment
			if out, ok = added(ctx, i); out != "" || !ok || done {
				break
			}
			s.pause(ctx, 100*time.Millisecond)
		}
		if out != "" {
			s.Hypr.Remove(ctx, out)
			now := s.Hypr.Monitors(ctx, true)
			ok = now != nil && !slices.Contains(names(now), out)
		} else if ok {
			s.strays(s.Hypr.Monitors(ctx, true))
		}
		if !ok {
			s.left = or(out, pending)
			if ctx.Err() == nil {
				s.warn("couldn't remove the monitor %s (rimokon screen off tries again)", or(out, monitor))
			}
		}
	})
	s.Hypr.Create(ctx, monitor)
	for i := range 25 {
		if out, _ = added(ctx, i); out != "" {
			return out, nil
		}
		if !s.pause(ctx, 100*time.Millisecond) {
			return "", ctx.Err()
		}
	}
	done = true
	return "", failure("Hyprland didn't create a headless output")
}

// own is the monitor noted as Beam's, and since when it isn't known what Hyprland called it
// ("TV? HEADLESS-1": it was asked for TV, and HEADLESS-1 was there before) those there were.
func (s *Screen) own() (name string, before []string, pending bool) {
	l := strings.Fields(noted(s.outFile()))
	if len(l) == 0 {
		return "", nil, false
	}
	name, pending = strings.CutSuffix(l[0], "?")
	return name, l[1:], pending
}

// strays tells of the monitors that an older Hyprland, which names them itself, may have made
// for Beam without Beam learning which: none is removed on a guess.
func (s *Screen) strays(mons []Monitor) {
	_, before, pending := s.own()
	if !pending || slices.Contains(names(mons), monitor) {
		return
	}
	for _, n := range names(mons) {
		if virtual(n) && !slices.Contains(before, n) {
			s.warn("the monitor %s may be one that rimokon screen asked Hyprland for; if you don't need it, remove it: "+
				"hyprctl output remove %s", n, n)
		}
	}
}

// hasProfile says whether hyprmoncfg has a layout saved for the monitor.
func (s *Screen) hasProfile(out string) bool {
	profiles, _ := filepath.Glob(filepath.Join(globbed(s.ConfDir), "hyprmoncfg", "profiles", "*.json"))
	for _, p := range profiles {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), `"`+out+`"`) {
			return true
		}
	}
	return false
}

// globbed is a path with nothing in it that Glob takes for a pattern.
func globbed(path string) string {
	return regexp.MustCompile(`[*?\[\\]`).ReplaceAllString(path, `\$0`)
}

// setRule sets the monitor's mode, position and scale. A monitor daemon can put back a
// layout of its own just after the monitor appears, so it's looked at and set once more.
func (s *Screen) setRule(ctx context.Context, out string, o Options) error {
	want, _, _ := strings.Cut(o.Mode, "@")
	for range 2 {
		took, err := s.rule(ctx, out, o.Mode, o.Pos, o.Scale)
		if err != nil {
			return err
		}
		if !took {
			if ctx.Err() == nil {
				s.warn("Hyprland refused the mode %s for %s", o.Mode, out)
			}
			return ctx.Err()
		}
		if !s.pause(ctx, 600*time.Millisecond) {
			return ctx.Err()
		}
		if s.sizeOf(ctx, out) == want {
			return nil
		}
	}
	if ctx.Err() == nil {
		s.warn("%s runs at %s, not %s; something else (a monitor profile?) sets it", out, s.sizeOf(ctx, out), want)
	}
	return ctx.Err()
}

// rule gives Hyprland a rule for the virtual monitor, and for no other: as a hyprlang config has it, or, when Hyprland runs
// from a Lua one, as that does (Omarchy's default since Hyprland 0.55).
func (s *Screen) rule(ctx context.Context, out, mode, pos, scale string) (bool, error) {
	if own, _, _ := s.own(); !virtual(out) || out != own {
		return false, failf("won't change the monitor %s: rimokon screen didn't make it", out)
	}
	for _, w := range []string{out, mode, pos} { // these go into a line of Lua, or of hyprlang
		if !ruleWord.MatchString(w) {
			return false, failf("not a valid monitor name, mode or position: '%s'", w)
		}
	}
	if s.Hypr.Rule(ctx, out, mode, pos, scale) == "ok" {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !scaleWord.MatchString(scale) {
		return false, failf("--scale must be a number (like 2 or 1.5) with a Lua Hyprland config, not '%s'", scale)
	}
	return s.Hypr.RuleLua(ctx, out, mode, pos, scale) == "ok", nil
}

// resetRule gives a monitor that was there before the mode, position and scale it had.
func (s *Screen) resetRule(ctx context.Context, was Monitor) {
	mons := s.Hypr.Monitors(ctx, true)
	i := slices.IndexFunc(mons, func(m Monitor) bool { return m.Name == was.Name })
	if i >= 0 {
		now := mons[i]
		now.Focused = was.Focused
		if now == was {
			return
		}
	}
	if i < 0 && mons != nil || was.Scale <= 0 { // it's gone (but no answer isn't that: then it's set all the same)
		return
	}
	num := func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
	mode, pos := was.size(), strconv.Itoa(was.X)+"x"+strconv.Itoa(was.Y)
	if was.Refresh > 0 {
		mode += "@" + num(was.Refresh)
	}
	if took, _ := s.rule(ctx, was.Name, mode, pos, num(was.Scale)); !took && ctx.Err() == nil {
		s.warn("couldn't give the monitor %s its mode from before again (%s)", was.Name, mode)
	}
}

// mirrored is the monitor to mirror: the one in use, else the first. Never the virtual one.
func (s *Screen) mirrored(ctx context.Context) (string, error) {
	if err := s.reach(ctx); err != nil {
		return "", err
	}
	own, first := "", ""
	if name, _, _ := s.own(); virtual(name) { // by its note: a look that fails mustn't have it mirrored
		own = name
	}
	mons := s.Hypr.Monitors(ctx, false)
	if mons == nil {
		return "", noAnswer(ctx)
	}
	for _, m := range mons {
		switch {
		case m.Name == monitor || m.Name == own:
		case m.Focused:
			return m.Name, nil
		case first == "":
			first = m.Name
		}
	}
	if first == "" {
		return "", failure("no monitor to mirror")
	}
	return first, nil
}

// dropMonitor removes the virtual monitor.
func (s *Screen) dropMonitor(ctx context.Context) {
	out, ok := s.look(ctx)
	if out != "" {
		s.Hypr.Remove(ctx, out)
		out, ok = s.look(ctx)
	} else if _, _, pending := s.own(); ok && pending {
		mons := s.Hypr.Monitors(ctx, true)
		s.strays(mons)
		ok = mons != nil
	}
	if out == "" && ok { // else it may still be there: off can try again
		os.Remove(s.outFile())
	} else if own, _, _ := s.own(); ctx.Err() == nil && exists(s.outFile()) {
		s.warn("couldn't remove the monitor %s (rimokon screen off tries again)", own)
	}
}

// headless adds or removes the virtual monitor alone.
func (s *Screen) headless(ctx context.Context, args []string) error {
	o, action, err := parse(args, s.Defaults, true)
	if err != nil {
		return err
	}
	return s.locked(ctx, func(func()) error {
		if action == "off" || action == "toggle" && s.output(ctx) != "" {
			return s.off(ctx)
		}
		var undo undoList
		undo.add(filesLimit, named(""), s.keepNotes(s.outFile()))
		out, err := s.extend(ctx, o, &undo)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			s.tell(ctx, err)
			s.undo(ctx, "couldn't add the virtual screen", &undo)
			return errSaid
		}
		s.say("virtual screen %s active (%s, scale %s) — run 'rimokon headless' again or 'rimokon screen off' to remove it",
			out, o.Mode, o.Scale)
		return nil
	})
}
