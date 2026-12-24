package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/planning"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Recognize a plan before settings, dispatch and logging. A misplaced plan
// flag must never turn a queue control into a real command.
func (b *beam) castPlanRequest(ctx context.Context, words []string) (int, bool) {
	if len(words) == 0 || !caster.HasPlanFlag(words) {
		return 0, false
	}
	positional := ""
	if !isCommand(words[0]) {
		positional, words = words[0], words[1:]
	}
	if len(words) > 1 && words[0] == "cast" && words[1] == "--plan" &&
		(positional == "" || !strings.HasPrefix(positional, "-")) {
		return b.castPlan(ctx, words[2:], positional), true
	}
	// Unknown words can dispatch scenes, whose extra arguments do not
	// prevent execution. Refuse an ambiguous planning request before any
	// such dispatch, while retaining literal text arguments to commands.
	if len(words) == 0 ||
		positional != "" && (strings.HasPrefix(positional, "-") || safeScene(positional)) ||
		!isCommand(words[0]) ||
		words[0] == "cast" || words[0] == "seek" ||
		len(words) > 1 && words[0] == "tv" && (words[1] == "cast" || caster.HasPlanFlag(words[1:2])) {
		b.logAs = "-"
		fmt.Fprintln(b.stderr, naming.Command()+": use rimokon cast --plan FILE; --plan is only accepted at the start of cast's arguments")
		return 2, true
	}
	return 0, false
}

func (b *beam) castPlan(ctx context.Context, args []string, positional string) int {
	b.logAs = "-"
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	plan, code := b.makeCastPlan(ctx, args, positional)
	if err := plan.Write(b.stdout, asJSON); err != nil {
		return 1
	}
	return code
}

func (b *beam) makeCastPlan(ctx context.Context, args []string, positional string) (planning.Plan, int) {
	p := planning.New("cast")
	if positional != "" && safeScene(positional) {
		p.Refuse("TV selector also names a scene; use -t TV with rimokon cast --plan")
		return p, 2
	}
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		var legacy config.LegacyConfig
		if errors.As(err, &legacy) {
			p.Refuse("settings need migration; run rimokon settings migrate")
			return p, config.LegacyConfigExit
		}
		p.Refuse("settings cannot be read or validated")
		var plain config.NotPlain
		var utf config.NotUTF8
		if errors.As(err, &plain) || errors.As(err, &utf) {
			return p, 2
		}
		return p, 1
	}
	want := b.wantTV
	if positional != "" {
		name, ok := config.TVNamed(positional, snapshot.Values)
		if !ok {
			p.Refuse("TV selection is missing or ambiguous")
			return p, 1
		}
		want = name
	}
	tv, err := config.ResolveTV(want, snapshot.Values)
	if err != nil {
		p.Refuse(selectionError("TV", err))
		return p, 2
	}
	if tv != nil && !knownKind(tv.Value("kind")) {
		p.Refuse("the selected TV has an unknown kind")
		return p, 1
	}
	if _, _, err := planning.SpeakerChoice(b.wantSp, tv, snapshot.Values); err != nil {
		p.Refuse(selectionError("speaker", err))
		return p, 2
	}
	selection := planning.TVSelection(want, tv, snapshot.Values)
	if positional != "" && tv != nil && positional != tv.Value("name") {
		selection = "prefix"
	}
	return caster.OfflinePlan(ctx, snapshot, tv, selection, args)
}
