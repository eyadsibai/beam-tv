//go:build linux || darwin

// Package e2e contains directed selection and restoration logic exercised
// by the native simulator acceptance drills. The helpers take their profile
// reader and command runner from the caller and contact no hardware themselves.
package e2e

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	beamruntime "github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// Profile is the relevant part of a row returned by beam tvs/speakers --json.
type Profile struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Host    string `json:"host"`
	MAC     string `json:"mac"`
	Speaker string `json:"speaker"`
	Sonos   string `json:"sonos"`
}

type Profiles struct {
	TVs      map[string]Profile
	Speakers map[string]Profile
	TVOrder  []string // order reported by beam tvs --json (dry-run's first LG)
}

type ReadProfiles func(beam string, env map[string]string) (Profiles, error)

var profileName = regexp.MustCompile(`^[a-z0-9_]+$`)
var colonMAC = regexp.MustCompile(`(?i)^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)

// WakeCommand is the one exception to the hardware runner's discovery guard.
// It is a direct, explicit wake of the selected saved LG's MAC alone. The
// reader must run the staged beam's config-only commands from scratch.
func WakeCommand(argv []string, env map[string]string, info Profile, read ReadProfiles) ([]string, map[string]string, error) {
	if len(argv) < 2 || !(slices.Equal(argv[1:], []string{"on"}) || slices.Equal(argv[1:], []string{"tv", "on"})) || env["BEAM_NO_DISCOVERY"] != "1" {
		return nil, nil, errors.New("only an explicit LG wake can enable the WOL broadcast")
	}
	ip, err := netip.ParseAddr(info.Host)
	if err != nil || !ip.Is4() || !colonMAC.MatchString(info.MAC) {
		return nil, nil, errors.New("real LG wake needs a literal IPv4 address and a saved MAC")
	}
	mac, err := net.ParseMAC(info.MAC)
	if err != nil || mac[0]&1 != 0 || slices.Equal([]byte(mac), make([]byte, 6)) {
		return nil, nil, errors.New("real LG wake needs a unicast MAC address")
	}
	profiles, err := read(argv[0], maps.Clone(env))
	if err != nil {
		return nil, nil, err
	}
	tv, ok := profiles.TVs[info.Name]
	if !ok || len(profiles.TVs) != 1 || len(profiles.Speakers) != 0 || tv.Kind != "lg" || tv.Host != info.Host ||
		!strings.EqualFold(tv.MAC, info.MAC) || tv.Speaker != "" || tv.Sonos != "" || !profileName.MatchString(info.Name) {
		return nil, nil, errors.New("real LG wake requires only the selected LG's unchanged address and MAC, no speaker")
	}
	childEnv := maps.Clone(env)
	childEnv["LGTV_HOST"] = info.Host
	childEnv["BEAM_NO_DISCOVERY"] = "0"
	return append([]string{argv[0], "-t", info.Name}, argv[1:]...), childEnv, nil
}

// Selection contains only the one selected TV and optional named Sonos.
type Selection struct {
	TV      Profile
	Speaker *Profile
	Files   []string
}

// selectProfiles validates the chosen literal IP and distinct saved LG before
// any scratch state is written. A chosen speaker must be a Sonos and the
// selected TV's linked speaker, if it has one.
func selectProfiles(profiles Profiles, host, wantSpeaker string) (Selection, error) {
	if _, err := netip.ParseAddr(host); err != nil {
		return Selection{}, errors.New("real LG mode needs the TV's literal IP address, not a host name")
	}
	var selected []Profile
	for _, tv := range profiles.TVs {
		if tv.Kind == "lg" && tv.Host == host {
			selected = append(selected, tv)
		}
	}
	if len(selected) == 0 {
		return Selection{}, errors.New("no LG TV at the selected address")
	}
	if len(selected) != 1 {
		return Selection{}, errors.New("real LG mode needs one saved LG profile for the selected address")
	}
	tv := selected[0]
	if !profileName.MatchString(tv.Name) {
		return Selection{}, errors.New("unsafe device name in the selected profile")
	}
	result := Selection{TV: tv}
	if wantSpeaker == "" {
		return result, nil
	}
	if !profileName.MatchString(wantSpeaker) {
		return Selection{}, errors.New("unsafe device name in the selected profile")
	}
	speaker, ok := profiles.Speakers[wantSpeaker]
	if !ok {
		return Selection{}, fmt.Errorf("no speaker called %q in the saved settings", wantSpeaker)
	}
	if speaker.Kind != "sonos" {
		return Selection{}, fmt.Errorf("%s is a %s speaker; real-Sonos mode needs a Sonos", wantSpeaker, speaker.Kind)
	}
	linked := tv.Speaker
	if linked == "" {
		linked = tv.Sonos
	}
	if linked != "" && linked != wantSpeaker {
		return Selection{}, fmt.Errorf("%s sends its volume to %s, not %s: name that one in RIMOKON_E2E_SPEAKER", tv.Name, linked, wantSpeaker)
	}
	if speaker.Host == "" {
		return Selection{}, fmt.Errorf("%s has no address in the saved settings", wantSpeaker)
	}
	speaker.Name = wantSpeaker
	result.Speaker = &speaker
	return result, nil
}

// ConfigText is the selected scratch profile only. Its explicit speaker
// link can be added for a speaker journey and removed before restoring the TV.
func (s Selection) ConfigText(link string) (string, error) {
	tv := s.TV
	if link != "" && (s.Speaker == nil || link != s.Speaker.Name) {
		return "", errors.New("on a real TV the only speaker is the selected one")
	}
	settings := config.NewDict()
	settings.Set("BEAM_TV", tv.Name)
	record := config.NewDict()
	record.Set("kind", "lg")
	record.Set("host", tv.Host)
	if tv.MAC != "" {
		record.Set("mac", tv.MAC)
	}
	if link != "" {
		record.Set("speaker", link)
	}
	settings.SetRecord(config.TVPrefix+tv.Name, record)
	if s.Speaker != nil {
		speaker := config.NewDict()
		speaker.Set("kind", "sonos")
		speaker.Set("host", s.Speaker.Host)
		settings.SetRecord(config.SpeakerPrefix+s.Speaker.Name, speaker)
	}
	return config.EncodeSettings(settings)
}

// CopyRealConfig writes the selected LG's profile and nonempty pairing key,
// optionally its Developer Mode token, into the caller's fresh private
// configuration directory. Source keys' modification times are retained.
func CopyRealConfig(dest, confDir, host, speaker string, includeDevmode bool, profiles Profiles) (Selection, error) {
	selection, err := selectProfiles(profiles, host, speaker)
	if err != nil {
		return Selection{}, err
	}
	name := selection.TV.Name
	key := filepath.Join(confDir, "keys", name+".lg-client-key")
	data, stat, err := readRegular(key)
	if err != nil || len(strings.TrimSpace(string(data))) == 0 {
		return Selection{}, fmt.Errorf("%s has no pairing key (%s); pair it with beam first", name, key)
	}
	text, err := selection.ConfigText("")
	if err != nil {
		return Selection{}, err
	}
	// The caller supplies a fresh scratch directory, never the source
	// configuration. Reject even a second spelling of the source directory.
	from, err := os.Stat(confDir)
	if err != nil {
		return Selection{}, err
	}
	if existing, statErr := os.Stat(dest); statErr == nil && os.SameFile(from, existing) {
		return Selection{}, errors.New("the acceptance scratch directory is the source configuration")
	}
	if _, err = beamruntime.PrivateDir(dest); err != nil {
		return Selection{}, err
	}
	if _, err = beamruntime.PrivateDir(filepath.Join(dest, "keys")); err != nil {
		return Selection{}, err
	}
	configPath := filepath.Join(dest, "config.toml")
	if err = writePrivate(configPath, []byte(text)); err != nil {
		return Selection{}, err
	}
	selection.Files = append(selection.Files, configPath)
	complete := false
	defer func() {
		if !complete {
			for _, path := range selection.Files {
				os.Remove(path)
			}
		}
	}()
	out := filepath.Join(dest, "keys", filepath.Base(key))
	if err = copyKey(out, data, stat); err != nil {
		return Selection{}, err
	}
	selection.Files = append(selection.Files, out)
	if includeDevmode {
		token := filepath.Join(confDir, "keys", name+".lg-devmode-token")
		data, stat, err = readRegular(token)
		if err == nil {
			out = filepath.Join(dest, "keys", filepath.Base(token))
			if err = copyKey(out, data, stat); err != nil {
				return Selection{}, err
			}
			selection.Files = append(selection.Files, out)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Selection{}, err
		}
	}
	complete = true
	return selection, nil
}

func readRegular(path string) ([]byte, fs.FileInfo, error) {
	// Inspect the open file: a source path swapped for a FIFO must not
	// block the harness before it can refuse it.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(f)
	return data, stat, err
}

func writePrivate(path string, data []byte) error {
	// A scratch profile is built once. Do not replace a file that was
	// already there; use Beam's private atomic write for the new file.
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("scratch profile already contains %s", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return config.WritePrivate(path, data)
}

func copyKey(path string, data []byte, stat fs.FileInfo) error {
	if err := writePrivate(path, data); err != nil {
		return err
	}
	if err := os.Chtimes(path, stat.ModTime(), stat.ModTime()); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// ReadProfileFiles creates and registers the private scratch directory before
// it reads either source settings file. The callback reads profile copies
// only, never running the program in the actual home. It is removed on return.
func ReadProfileFiles(parent, userConfig, learned string, register func(string) error, read func(string) (Profiles, error)) (result Profiles, err error) {
	root, err := os.MkdirTemp(parent, "beam-e2e-profile-")
	if err != nil {
		return Profiles{}, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	if err = register(root); err != nil {
		return Profiles{}, err
	}
	if userConfig != "" {
		if err := config.LegacyPendingAt(userConfig); err != nil {
			return Profiles{}, err
		}
	}
	for _, file := range []struct{ src, dst string }{{userConfig, "config/beam/config.toml"}, {learned, "state/beam/learned"}} {
		if file.src == "" {
			continue
		}
		data, _, readErr := readRegular(file.src)
		if errors.Is(readErr, fs.ErrNotExist) {
			// A present but dangling source link is unreadable, not an
			// empty profile. If the active config disappeared, check the
			// conversion boundary again before using learned settings alone.
			if _, statErr := os.Lstat(file.src); statErr == nil {
				return Profiles{}, readErr
			} else if !errors.Is(statErr, fs.ErrNotExist) {
				return Profiles{}, statErr
			}
			if file.src == userConfig {
				if err := config.LegacyPendingAt(userConfig); err != nil {
					return Profiles{}, err
				}
			}
			continue
		}
		if readErr != nil {
			return Profiles{}, readErr
		}
		dest := filepath.Join(root, file.dst)
		if err = os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return Profiles{}, err
		}
		if err = writePrivate(dest, data); err != nil {
			return Profiles{}, err
		}
	}
	return read(root)
}
