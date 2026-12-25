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

	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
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
	run      *regexp.Regexp // RIMOKON_E2E_RUN: the journeys to run, by name (nil: all)
}

type genericOptions struct {
	netflixMovie  string // public numeric movie ID for the owner-only check
	screenshot    bool
	publicYouTube bool
	devmode       bool
	fourK         bool // RIMOKON_E2E_4K: the heavy converted 4K60 cast, of a public video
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
	if get("RIMOKON_E2E_REAL") != "1" {
		return Intent{}, errors.New("set RIMOKON_E2E_REAL=1 and RIMOKON_E2E_WOL=1 for the LG hardware journeys")
	}
	speaker := strings.TrimSpace(get("RIMOKON_E2E_SPEAKER"))
	generic := get("RIMOKON_E2E_GENERIC")
	wake := get("RIMOKON_E2E_WOL")
	if (generic != "" && generic != "0" && generic != "1") || (wake != "" && wake != "0" && wake != "1") {
		return Intent{}, errors.New("use 1 to opt in to generic LG journeys or wake, or leave the flag unset")
	}
	if speaker == "" && generic != "1" && wake != "1" {
		return Intent{}, errors.New("set RIMOKON_E2E_REAL=1 and RIMOKON_E2E_WOL=1 for the LG hardware journeys, or RIMOKON_E2E_GENERIC=1 for an already-on TV")
	}
	if speaker != "" && (!speakerName.MatchString(speaker) || wake == "1" || generic == "1") {
		return Intent{}, errors.New("the directed Sonos run needs one saved speaker name and no wake or generic LG opt-in")
	}
	optional := genericOptions{}
	for _, flag := range []struct {
		name string
		dest *bool
	}{
		{"RIMOKON_E2E_SCREENSHOT", &optional.screenshot},
		{"RIMOKON_E2E_PUBLIC_YOUTUBE", &optional.publicYouTube},
		{"RIMOKON_E2E_DEVMODE", &optional.devmode},
		{"RIMOKON_E2E_4K", &optional.fourK},
	} {
		switch get(flag.name) {
		case "", "0":
		case "1":
			if generic != "1" {
				return Intent{}, errors.New(flag.name + " requires RIMOKON_E2E_GENERIC=1")
			}
			*flag.dest = true
		default:
			return Intent{}, errors.New(flag.name + " must be 1 to opt in, or left unset")
		}
	}
	if id := get("RIMOKON_E2E_NETFLIX_MOVIE"); id != "" {
		if generic != "1" || get("RIMOKON_E2E_RUN") != "^netflix_movie$" || !regexp.MustCompile(`^[0-9]{1,18}$`).MatchString(id) {
			return Intent{}, errors.New("RIMOKON_E2E_NETFLIX_MOVIE needs just a numeric movie ID, generic mode and RIMOKON_E2E_RUN=^netflix_movie$")
		}
		optional.netflixMovie = id
	}
	if get("RIMOKON_E2E_SKIP_DEVMODE") == "1" {
		optional.devmode = false
	}
	if optional.fourK && !optional.publicYouTube {
		return Intent{}, errors.New("RIMOKON_E2E_4K requires RIMOKON_E2E_PUBLIC_YOUTUBE=1: it casts a public YouTube video")
	}
	if get("RIMOKON_E2E_NETNS") != "" || get("RIMOKON_E2E_SIM") != "" {
		return Intent{}, errors.New("the directed hardware run requires no simulator namespace")
	}
	if get("CI") != "" || get("GITHUB_ACTIONS") == "true" {
		return Intent{}, errors.New("the directed LG hardware runner is for an explicit local run only")
	}
	host := get("RIMOKON_E2E_HOST")
	if speaker != "" || generic == "1" {
		host = strings.TrimSpace(host)
	}
	// Unset, the run tests the first saved LG (firstLG), checked as this is
	// once the saved profiles have been read.
	var address netip.Addr
	if host != "" {
		var err error
		if address, err = netip.ParseAddr(host); err != nil {
			return Intent{}, errors.New("set RIMOKON_E2E_HOST to the selected LG's literal address, or leave it unset for the first LG in the config")
		}
	}
	artifact := get("RIMOKON_E2E_BEAM")
	if !filepath.IsAbs(artifact) || (wake == "1" && host != "" && !address.Is4()) {
		if speaker != "" {
			return Intent{}, errors.New("set an absolute RIMOKON_E2E_BEAM path for the selected LG and Sonos")
		}
		if wake != "1" {
			return Intent{}, errors.New("set an absolute RIMOKON_E2E_BEAM path for the selected LG")
		}
		return Intent{}, errors.New("set the selected LG's IPv4 address and an absolute RIMOKON_E2E_BEAM path")
	}
	if _, ok := literalUnicast(host); host != "" && !ok {
		if wake == "1" {
			return Intent{}, errors.New("the selected LG must have a literal unicast IPv4 address")
		}
		return Intent{}, errors.New("the selected LG must have a literal unicast address")
	}
	lateBoot := time.Minute
	if value := get("RIMOKON_E2E_LATE_BOOT"); value != "" {
		seconds, err := strconv.ParseInt(value, 10, 32)
		if err != nil || seconds <= 0 {
			return Intent{}, errors.New("RIMOKON_E2E_LATE_BOOT must be a positive number of seconds")
		}
		lateBoot = time.Duration(seconds) * time.Second
	}
	run, err := journeyPattern(get("RIMOKON_E2E_RUN"))
	if err != nil {
		return Intent{}, err
	}
	return Intent{host: host, speaker: speaker, artifact: artifact, valid: true, strict: get("RIMOKON_CONTRACT_STRICT") != "",
		wake: wake == "1", generic: generic == "1", optional: optional, lateBoot: lateBoot, run: run}, nil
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
	return Sources{ConfigDir: naming.Path(config), LearnedFile: filepath.Join(naming.Path(state), "learned")}, nil
}

var errNoLG = errors.New("no LG TV in the config")

// firstLG is the address of the first saved LG, in the order beam tvs lists
// them: what a run without RIMOKON_E2E_HOST tests. It is the literal address in
// the saved profile, never one looked for on the network.
func firstLG(profiles acceptance.Profiles, wake bool) (string, error) {
	for _, name := range profiles.TVOrder {
		tv := profiles.TVs[name]
		if tv.Kind != "lg" {
			continue
		}
		address, ok := literalUnicast(tv.Host)
		switch {
		case !ok:
			return "", errors.New("the first LG TV in the config must have a literal unicast address; set RIMOKON_E2E_HOST")
		case wake && !address.Is4():
			return "", errors.New("the first LG TV in the config has no IPv4 address, which Wake-on-LAN needs; set RIMOKON_E2E_HOST")
		}
		return tv.Host, nil
	}
	return "", errNoLG
}

// journeyPattern is RIMOKON_E2E_RUN, a Go regular expression matched against
// the journeys' names, as go test -run is (nil: run them all).
func journeyPattern(text string) (*regexp.Regexp, error) {
	if text == "" {
		return nil, nil
	}
	pattern, err := regexp.Compile(text)
	if err != nil {
		return nil, errors.New("RIMOKON_E2E_RUN must be a Go regular expression matching journey names: " + err.Error())
	}
	return pattern, nil
}
