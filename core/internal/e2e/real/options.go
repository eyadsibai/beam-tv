//go:build linux || darwin

// Package real is the explicitly directed native LG acceptance runner.
// Its executable is a development tool and requires the exact hardware
// opt-ins before it can read a saved profile or run the staged Beam.
package real

import (
	"errors"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Lookup func(string) string

// Intent is the validated invocation. A caller must supply the exact
// affirmative gates, a literal unicast target and an absolute staged artifact.
// Wake-on-LAN also requires an IPv4 target.
type Intent struct {
	host     string
	speaker  string
	artifact string
	valid    bool
	strict   bool
	wake     bool
	generic  bool
	optional genericOptions
	lateBoot time.Duration
}

type genericOptions struct {
	screenshot    bool
	publicYouTube bool
	devmode       bool
}

var speakerName = regexp.MustCompile(`^[a-z0-9_]+$`)

func literalUnicast(host string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(host)
	unmapped := address.Unmap()
	return address, err == nil && !unmapped.IsUnspecified() && !unmapped.IsMulticast() &&
		unmapped.String() != "255.255.255.255"
}

func speakerLiteralAddress(host string) bool {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	_, ok := literalUnicast(host)
	return ok
}

func ParseIntent(get Lookup) (Intent, error) {
	if get("BEAM_E2E_REAL") != "1" {
		return Intent{}, errors.New("set BEAM_E2E_REAL=1 and BEAM_E2E_WOL=1 for the LG hardware journeys")
	}
	speaker := strings.TrimSpace(get("BEAM_E2E_SPEAKER"))
	generic := get("BEAM_E2E_GENERIC")
	wake := get("BEAM_E2E_WOL")
	if (generic != "" && generic != "0" && generic != "1") || (wake != "" && wake != "0" && wake != "1") {
		return Intent{}, errors.New("use 1 to opt in to generic LG journeys or wake, or leave the flag unset")
	}
	if speaker == "" && generic != "1" && wake != "1" {
		return Intent{}, errors.New("set BEAM_E2E_REAL=1 and BEAM_E2E_WOL=1 for the LG hardware journeys, or BEAM_E2E_GENERIC=1 for an already-on TV")
	}
	if speaker != "" && (!speakerName.MatchString(speaker) || wake == "1" || generic == "1") {
		return Intent{}, errors.New("the directed Sonos run needs one saved speaker name and no wake or generic LG opt-in")
	}
	optional := genericOptions{}
	for _, flag := range []struct {
		name string
		dest *bool
	}{
		{"BEAM_E2E_SCREENSHOT", &optional.screenshot},
		{"BEAM_E2E_PUBLIC_YOUTUBE", &optional.publicYouTube},
		{"BEAM_E2E_DEVMODE", &optional.devmode},
	} {
		switch get(flag.name) {
		case "", "0":
		case "1":
			if generic != "1" {
				return Intent{}, errors.New(flag.name + " requires BEAM_E2E_GENERIC=1")
			}
			*flag.dest = true
		default:
			return Intent{}, errors.New(flag.name + " must be 1 to opt in, or left unset")
		}
	}
	if get("BEAM_E2E_SKIP_DEVMODE") == "1" {
		optional.devmode = false
	}
	if get("BEAM_E2E_NETNS") != "" || get("BEAM_E2E_SIM") != "" {
		return Intent{}, errors.New("the directed hardware run requires no simulator namespace")
	}
	if get("CI") != "" || get("GITHUB_ACTIONS") == "true" {
		return Intent{}, errors.New("the directed LG hardware runner is for an explicit local run only")
	}
	host := get("BEAM_E2E_HOST")
	if speaker != "" || generic == "1" {
		host = strings.TrimSpace(host)
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return Intent{}, errors.New("set BEAM_E2E_HOST to the selected LG's literal address")
	}
	artifact := get("BEAM_E2E_BEAM")
	if !filepath.IsAbs(artifact) || (wake == "1" && !address.Is4()) {
		if speaker != "" {
			return Intent{}, errors.New("set an absolute BEAM_E2E_BEAM path for the selected LG and Sonos")
		}
		if wake != "1" {
			return Intent{}, errors.New("set an absolute BEAM_E2E_BEAM path for the selected LG")
		}
		return Intent{}, errors.New("set the selected LG's IPv4 address and an absolute BEAM_E2E_BEAM path")
	}
	if _, ok := literalUnicast(host); !ok {
		if wake == "1" {
			return Intent{}, errors.New("the selected LG must have a literal unicast IPv4 address")
		}
		return Intent{}, errors.New("the selected LG must have a literal unicast address")
	}
	lateBoot := time.Minute
	if value := get("BEAM_E2E_LATE_BOOT"); value != "" {
		seconds, err := strconv.ParseInt(value, 10, 32)
		if err != nil || seconds <= 0 {
			return Intent{}, errors.New("BEAM_E2E_LATE_BOOT must be a positive number of seconds")
		}
		lateBoot = time.Duration(seconds) * time.Second
	}
	return Intent{host: host, speaker: speaker, artifact: artifact, valid: true, strict: get("BEAM_CONTRACT_STRICT") != "",
		wake: wake == "1", generic: generic == "1", optional: optional, lateBoot: lateBoot}, nil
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
