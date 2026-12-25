package cli

import (
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// controlOnlyTargets rejects a selected Roku before handing media to cast. Queue
// controls and help bypass this check. A mixed broadcast is passed to cast,
// which skips Roku in its common target resolver.
func (b *beam) controlOnlyTargets(args []string) int {
	if b.settings == nil {
		return 0
	}
	var to string
	var named, all bool
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--to":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				return 0
			}
			i++
			to = args[i]
			named = true
		case strings.HasPrefix(args[i], "--to="):
			to = strings.TrimPrefix(args[i], "--to=")
			named = true
		case args[i] == "--all":
			all = true
		}
	}
	// The caster diagnoses a conflicting selection.
	if named && all {
		return 0
	}
	if named {
		var first *config.Dict
		for _, name := range strings.Split(to, ",") {
			if name = strings.TrimSpace(name); name == "" {
				continue
			}
			tv, err := config.ResolveTV(name, b.settings)
			if err != nil || tv == nil || !device.About(tv.Value("kind")).ControlOnly {
				return 0 // caster resolves mixed groups and reports invalid names
			}
			if first == nil {
				first = tv
			}
		}
		if first != nil {
			return b.noMedia(first)
		}
		return 0
	}
	if all {
		names, tvs := config.TVs(b.settings)
		if len(names) == 0 {
			return 0
		}
		for _, name := range names {
			if !device.About(tvs[name].Value("kind")).ControlOnly {
				return 0
			}
		}
		return b.noMedia(tvs[names[0]])
	}
	// CAST_HOST is an explicit address override, as it is for HDMI-CEC.
	// It may select a different receiver; a known Roku address still refuses.
	if host := os.Getenv(config.CastAddressVariable); host != "" {
		names, tvs := config.TVs(b.settings)
		for _, name := range names {
			if tv := tvs[name]; device.About(tv.Value("kind")).ControlOnly && tv.Value("host") == host {
				return b.noMedia(tv)
			}
		}
		return 0
	}
	if tv, err := config.ResolveTV(os.Getenv("BEAM_TV"), b.settings); err == nil && tv != nil && device.About(tv.Value("kind")).ControlOnly {
		return b.noMedia(tv)
	}
	return 0
}

func (b *beam) noMedia(tv *config.Dict) int {
	drv, err := device.Open(tvConfig(tv.Value("name"), tv))
	if err != nil {
		return b.failed(err)
	}
	return (&command{beam: b, drv: drv, tv: tv.Value("name"), kind: tv.Value("kind")}).say(device.Unsupported("cast media"))
}
