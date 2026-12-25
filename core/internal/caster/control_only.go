package caster

import (
	"github.com/eyadsibai/rimokon/core/internal/device"
	"os"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// controlOnlyTarget also guards direct invocation of the cast alias. The ordinary
// Rimokon CLI refuses earlier. CAST_HOST can select a different receiver, but an
// address set up as a Roku is not a media target.
func controlOnlyTarget() string {
	if host := os.Getenv(config.CastAddressVariable); host != "" {
		s, err := config.Settings()
		if err != nil {
			return ""
		}
		names, tvs := config.TVs(s)
		for _, name := range names {
			if tv := tvs[name]; device.About(tv.Value("kind")).ControlOnly && tv.Value("host") == host {
				return name
			}
		}
		return ""
	}
	if tv := tvLine(""); tv != nil && device.About(tv.Value("kind")).ControlOnly {
		return tv.Value("name")
	}
	return ""
}
