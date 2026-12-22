package cli

import (
	"context"
	"errors"
	"slices"

	"github.com/eyadsibai/beam-tv/core/internal/caster"
	"github.com/eyadsibai/beam-tv/core/internal/planning"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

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
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		var legacy config.LegacyConfig
		if errors.As(err, &legacy) {
			p.Refuse("settings need migration; run beam settings migrate")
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
	if tv != nil && !tvKinds[tv.Value("kind")] {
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
