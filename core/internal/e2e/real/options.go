//go:build linux || darwin

// Package real is the explicitly directed native LG acceptance runner.
// Its executable is a development tool and requires the exact hardware
// opt-ins before it can read a saved profile or run the staged Beam.
package real

import (
	"errors"
	"net/netip"
	"path/filepath"
)

type Lookup func(string) string

// Intent is the validated invocation. A caller must supply the exact
// affirmative gates, a literal IPv4 target and an absolute staged artifact.
type Intent struct {
	host     string
	artifact string
	valid    bool
	strict   bool
}

func ParseIntent(get Lookup) (Intent, error) {
	if get("BEAM_E2E_REAL") != "1" || get("BEAM_E2E_WOL") != "1" {
		return Intent{}, errors.New("set BEAM_E2E_REAL=1 and BEAM_E2E_WOL=1 for the LG hardware journeys")
	}
	if get("BEAM_E2E_SPEAKER") != "" || get("BEAM_E2E_NETNS") != "" || get("BEAM_E2E_SIM") != "" {
		return Intent{}, errors.New("the directed LG run requires no speaker or simulator namespace")
	}
	if get("CI") != "" || get("GITHUB_ACTIONS") == "true" {
		return Intent{}, errors.New("the directed LG hardware runner is for an explicit local run only")
	}
	host := get("BEAM_E2E_HOST")
	address, err := netip.ParseAddr(host)
	if err != nil {
		return Intent{}, errors.New("set BEAM_E2E_HOST to the selected LG's literal address")
	}
	artifact := get("BEAM_E2E_BEAM")
	if !address.Is4() || !filepath.IsAbs(artifact) {
		return Intent{}, errors.New("set the selected LG's IPv4 address and an absolute BEAM_E2E_BEAM path")
	}
	if address.IsUnspecified() || address.IsMulticast() || address.String() == "255.255.255.255" {
		return Intent{}, errors.New("the selected LG must have a literal unicast IPv4 address")
	}
	return Intent{host: host, artifact: artifact, valid: true, strict: get("BEAM_CONTRACT_STRICT") != ""}, nil
}

// Sources are explicit paths to the saved configuration and learned file.
// Tests supply only synthetic sources. SourcePaths computes paths without
// opening them, after the command's opt-ins have been checked.
type Sources struct {
	ConfigDir   string
	LearnedFile string
}

func SourcePaths(get Lookup) (Sources, error) {
	home := get("HOME")
	config, state := get("XDG_CONFIG_HOME"), get("XDG_STATE_HOME")
	if config == "" {
		if !filepath.IsAbs(home) {
			return Sources{}, errors.New("an absolute HOME or XDG_CONFIG_HOME is required")
		}
		config = filepath.Join(home, ".config")
	}
	if state == "" {
		if !filepath.IsAbs(home) {
			return Sources{}, errors.New("an absolute HOME or XDG_STATE_HOME is required")
		}
		state = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(config) || !filepath.IsAbs(state) {
		return Sources{}, errors.New("the saved settings directories must be absolute")
	}
	return Sources{ConfigDir: filepath.Join(config, "beam"), LearnedFile: filepath.Join(state, "beam", "learned")}, nil
}
