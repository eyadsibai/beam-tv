//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const deadProxy = "http://127.0.0.1:9"

type runner struct {
	root, beam   string
	env          map[string]string
	procs        *processSet
	watcher      *contract.ScratchWatchdog
	selection    acceptance.Selection
	savedTV      *acceptance.SavedTV
	savedSpeaker *acceptance.SpeakerState
	speakerLink  string
	castPortFree bool
	strict       bool
	intent       Intent
	// withholdMAC is a generic run without wake permission: its scratch
	// profile has no MAC, and savedMAC is the one the real profile had.
	withholdMAC bool
	savedMAC    string
	// hostDefaulted: RIMOKON_E2E_HOST was unset, so this is the first saved LG.
	hostDefaulted bool
	// castQuit stands in for beam cast quit after each journey; the tests
	// make it fail.
	castQuit func(context.Context) error
	// identityRefused is errDifferentMAC once seen: no TV command after it.
	identityRefused error
	// starting is held while a command's profile is checked and it starts: a timing journey has
	// two at once.
	starting sync.Mutex
	// ran, for the tests, is told of each command that finished.
	ran func(args []string)
}

func prepare(ctx context.Context, intent Intent, sources Sources, parent string) (r *runner, err error) {
	if !intent.valid || !filepath.IsAbs(intent.artifact) || !filepath.IsAbs(sources.ConfigDir) || !filepath.IsAbs(sources.LearnedFile) {
		return nil, errors.New("the directed LG runner needs validated opt-ins and absolute source paths")
	}
	// Validate the staged file before creating a scratch directory, and
	// especially before opening any saved settings.
	artifact, err := openArtifact(intent.artifact)
	if err != nil {
		return nil, err
	}
	defer artifact.Close()
	root, watcher, err := newScratch(parent)
	if err != nil {
		return nil, err
	}
	r = &runner{root: root, watcher: watcher, procs: newProcessSet(root, watcher), strict: intent.strict, intent: intent}
	ready := false
	defer func() {
		if !ready {
			err = errors.Join(err, r.close())
			r = nil
		}
	}()
	r.beam = filepath.Join(root, "install", "bin", "beam")
	if err = installBeam(artifact, r.beam); err != nil {
		return r, err
	}
	tools := filepath.Join(root, "tools")
	if err = installTools(tools); err != nil {
		return r, err
	}
	// beam peek's viewer is this executable's stand-in, which shows
	// nothing; peek itself takes screenshots, so only with their opt-in.
	if intent.optional.screenshot {
		self, err := os.Executable()
		if err != nil {
			return r, err
		}
		if err = os.Symlink(self, filepath.Join(tools, "mpv")); err != nil {
			return r, err
		}
	}
	r.env, err = scratchEnv(root, filepath.Dir(r.beam)+string(os.PathListSeparator)+tools)
	if err != nil {
		return r, err
	}
	// Parse a scratch copy with the actual staged Beam's config-only
	// commands. The root watchdog covers even the nested scratch profile.
	profiles, err := acceptance.ReadProfileFiles(root, filepath.Join(sources.ConfigDir, "config.toml"), sources.LearnedFile,
		func(path string) error {
			if !inside(root, path) {
				return errors.New("profile copy is outside the registered scratch home")
			}
			return nil
		}, func(path string) (acceptance.Profiles, error) {
			env, err := scratchEnv(path, filepath.Dir(r.beam))
			if err != nil {
				return acceptance.Profiles{}, err
			}
			return r.readProfiles(ctx, r.beam, env)
		})
	if err != nil {
		return r, err
	}
	if intent.host == "" {
		if intent.host, err = firstLG(profiles, intent.wake); err != nil {
			return r, err
		}
		r.intent.host, r.hostDefaulted = intent.host, true
	}
	if err = os.Mkdir(filepath.Join(root, "config"), 0o700); err != nil {
		return r, err
	}
	r.selection, err = acceptance.CopyRealConfig(filepath.Join(root, "config", "beam"), sources.ConfigDir, intent.host, intent.speaker, intent.optional.devmode, profiles)
	if err != nil {
		return r, err
	}
	// Without explicit wake permission, even an application that tries
	// to wake a sleeping television must have no MAC in its profile.
	if intent.generic && !intent.wake {
		r.withholdMAC, r.savedMAC = true, r.selection.TV.MAC
		r.selection.TV.MAC = ""
		if err = r.setSpeakerLink(""); err != nil {
			return r, err
		}
	}
	r.env["DLNA_PORT"] = "8765"
	noProxy := "127.0.0.1,localhost," + intent.host
	if r.selection.Speaker != nil {
		speaker := r.selection.Speaker
		if !speakerLiteralAddress(speaker.Host) {
			return r, errors.New("the selected Sonos must have a saved literal unicast address")
		}
		noProxy += "," + speaker.Host
	}
	r.env["NO_PROXY"], r.env["no_proxy"] = noProxy, noProxy
	// No journey, including Save's initial status, may run before the
	// exact selected MAC and single unlinked profile have been verified.
	if err = r.verifySelection(ctx, r.env); err != nil {
		return r, err
	}
	if r.selection.Speaker == nil {
		if intent.wake && (!intent.generic || r.selection.TV.MAC != "") {
			if _, _, err = acceptance.WakeCommand([]string{r.beam, "on"}, r.env, r.selection.TV,
				func(beam string, env map[string]string) (acceptance.Profiles, error) {
					return r.readProfiles(ctx, beam, env)
				}); err != nil {
				return r, err
			}
		}
		r.castPortFree = portFree(8765)
	}
	ready = true
	return r, nil
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func openArtifact(path string) (*os.File, error) {
	// O_NONBLOCK avoids hanging on a FIFO offered as the executable.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("staged Beam: %w", err)
	}
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 == 0 {
		f.Close()
		return nil, errors.New("RIMOKON_E2E_BEAM must be an executable file")
	}
	var header [4]byte
	if n, err := f.ReadAt(header[:], 0); n != len(header) || err != nil || !nativeHeader(header[:]) {
		f.Close()
		return nil, errors.New("RIMOKON_E2E_BEAM must be the actual Go executable, not a wrapper")
	}
	info, err := buildinfo.Read(f)
	if err != nil || info.Path != "github.com/eyadsibai/rimokon/core/cmd/rimokon" {
		f.Close()
		return nil, errors.New("RIMOKON_E2E_BEAM must contain the standalone Beam Go command")
	}
	return f, nil
}

func nativeHeader(b []byte) bool {
	for _, magic := range [][]byte{
		{0x7f, 'E', 'L', 'F'}, {0xfe, 0xed, 0xfa, 0xce}, {0xce, 0xfa, 0xed, 0xfe},
		{0xfe, 0xed, 0xfa, 0xcf}, {0xcf, 0xfa, 0xed, 0xfe}, {0xca, 0xfe, 0xba, 0xbe},
		{0xbe, 0xba, 0xfe, 0xca}, {0xca, 0xfe, 0xba, 0xbf}, {0xbf, 0xba, 0xfe, 0xca},
	} {
		if bytes.Equal(b, magic) {
			return true
		}
	}
	return false
}

func installBeam(source *os.File, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, source)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Chmod(dest, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"cast", "dlna", "tv-screen"} {
		if err = os.Symlink("beam", filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	// Tripwire for the removed Python LG tool.
	return os.WriteFile(filepath.Join(dir, "lgtv"), []byte("#!/bin/sh\ntouch \"$HOME/legacy-lgtv-ran\"\nexit 127\n"), 0o700)
}

var toolNames = []string{"bash", "sh", "env", "jq", "sed", "head", "tail", "mktemp", "cat", "rm", "readlink", "dirname", "basename",
	"tr", "grep", "ls", "sleep", "mkdir", "sort", "column", "awk", "cut", "wc", "date", "id", "stat", "touch", "mv", "cp", "chmod",
	"uname", "timeout", "kill", "ps", "ffmpeg", "ffprobe", "yt-dlp", "realpath"}

func installTools(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	for _, tool := range toolNames {
		path, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return err
		}
		if err = os.Symlink(path, filepath.Join(dir, tool)); err != nil {
			return err
		}
	}
	// No discovery through avahi, other TV tools, host timers or SoCo.
	if err := os.WriteFile(filepath.Join(dir, "avahi-resolve"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		return err
	}
	for _, name := range []string{"androidtv", "cectv", "chromecast", "systemd-run", "sonos"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func scratchEnv(root, path string) (map[string]string, error) {
	env := map[string]string{
		"HOME": root, "PATH": path, "LANG": "C.UTF-8", "TERM": "xterm",
		"XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_STATE_HOME": filepath.Join(root, "state"),
		"XDG_DATA_HOME": filepath.Join(root, "share"), "XDG_CACHE_HOME": filepath.Join(root, "cache"),
		"XDG_RUNTIME_DIR": filepath.Join(root, "run"), "XDG_PICTURES_DIR": filepath.Join(root, "Pictures"),
		"TMPDIR":                   filepath.Join(root, "tmp"),
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=" + filepath.Join(root, "run", "bus"),
		"DBUS_SYSTEM_BUS_ADDRESS":  "unix:path=" + filepath.Join(root, "run", "bus"),
		"BEAM_NO_DISCOVERY":        "1", "HTTP_PROXY": deadProxy, "HTTPS_PROXY": deadProxy,
		"http_proxy": deadProxy, "https_proxy": deadProxy, "NO_PROXY": "", "no_proxy": "",
	}
	for _, key := range []string{"XDG_RUNTIME_DIR", "TMPDIR", "XDG_PICTURES_DIR"} {
		if err := os.MkdirAll(env[key], 0o700); err != nil {
			return nil, err
		}
	}
	return env, nil
}

func (r *runner) readProfiles(ctx context.Context, beam string, env map[string]string) (acceptance.Profiles, error) {
	safe := maps.Clone(env)
	safe["BEAM_NO_DISCOVERY"] = "1"
	safe["NO_PROXY"], safe["no_proxy"] = "", ""
	safe["HTTP_PROXY"], safe["HTTPS_PROXY"], safe["http_proxy"], safe["https_proxy"] = deadProxy, deadProxy, deadProxy, deadProxy
	delete(safe, "BEAM_TV")
	delete(safe, "LGTV_HOST")
	profiles := acceptance.Profiles{}
	for _, entry := range []struct {
		command string
		dest    *map[string]acceptance.Profile
	}{{"tvs", &profiles.TVs}, {"speakers", &profiles.Speakers}} {
		argv := []string{beam, entry.command, "--json"}
		if beam == "" {
			// An artifact-free dry-run uses the config-only child of this
			// test executable, never a Beam or other program from PATH.
			self, err := os.Executable()
			if err != nil {
				return acceptance.Profiles{}, err
			}
			token, err := os.ReadFile(filepath.Join(r.root, ownerMarker))
			if err != nil {
				return acceptance.Profiles{}, err
			}
			safe[dryProfileRoot], safe[watchdogToken] = r.root, string(token)
			argv = []string{self, dryProfileArg, entry.command}
		}
		deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
		p, err := r.procs.start(deadline, argv, environment(safe), childIO{})
		if err != nil {
			cancel()
			return acceptance.Profiles{}, err
		}
		res, err := p.wait(deadline)
		cancel()
		if err != nil {
			return acceptance.Profiles{}, err
		}
		if res.Code != 0 {
			return acceptance.Profiles{}, fmt.Errorf("beam %s --json failed with exit %d", entry.command, res.Code)
		}
		var rows []acceptance.Profile
		if err = json.Unmarshal([]byte(res.Out), &rows); err != nil {
			return acceptance.Profiles{}, fmt.Errorf("beam %s --json did not return profiles", entry.command)
		}
		byName := map[string]acceptance.Profile{}
		for _, row := range rows {
			if row.Name == "" {
				return acceptance.Profiles{}, errors.New("saved profile has no name")
			}
			if _, exists := byName[row.Name]; exists {
				return acceptance.Profiles{}, errors.New("saved profiles returned duplicate names")
			}
			byName[row.Name] = row
			if entry.command == "tvs" {
				profiles.TVOrder = append(profiles.TVOrder, row.Name)
			}
		}
		*entry.dest = byName
	}
	return profiles, nil
}

func (r *runner) verifySelection(ctx context.Context, env map[string]string) error {
	if _, err := r.privateProfilePath(false); err != nil {
		return err
	}
	if env["BEAM_NO_DISCOVERY"] != "1" {
		return errors.New("the real LG runner must keep discovery disabled")
	}
	profiles, err := r.readProfiles(ctx, r.beam, env)
	if err != nil {
		return err
	}
	if profiles, err = r.withholdLearnedMAC(ctx, env, profiles); err != nil {
		return err
	}
	tv := r.selection.TV
	got, ok := profiles.TVs[tv.Name]
	tvMatches := ok && len(profiles.TVs) == 1 && got.Kind == "lg" && got.Host == tv.Host &&
		strings.EqualFold(got.MAC, tv.MAC)
	if r.selection.Speaker == nil {
		if !tvMatches || len(profiles.Speakers) != 0 || got.Speaker != "" || got.Sonos != "" {
			return errors.New("scratch config must point directly at the selected LG alone, with its unchanged MAC and no speaker")
		}
		return nil
	}
	speaker := r.selection.Speaker
	selected, ok := profiles.Speakers[speaker.Name]
	link := got.Speaker
	if link == "" {
		link = got.Sonos
	}
	if !tvMatches || !ok || len(profiles.Speakers) != 1 || selected.Kind != "sonos" || selected.Host != speaker.Host ||
		link != r.speakerLink || (got.Sonos != "" && got.Sonos != r.speakerLink) {
		return errors.New("scratch config must identify only the authorized Sonos and LG at their unchanged addresses and expected speaker link")
	}
	return nil
}

// withholdLearnedMAC keeps a generic run without wake permission free of a
// MAC. After each connection Beam saves the MAC it finds in this computer's
// neighbour table for the TV's address into the profile it used, here the
// scratch one. When that is the only change, write the profile without it
// again and read it back. A MAC that isn't the saved one means another
// device answers at the selected address: refuse that.
func (r *runner) withholdLearnedMAC(ctx context.Context, env map[string]string, profiles acceptance.Profiles) (acceptance.Profiles, error) {
	learned, other := r.learnedMAC(profiles)
	if other {
		r.identityRefused = errDifferentMAC
		return profiles, errDifferentMAC
	}
	if !learned {
		return profiles, nil
	}
	if err := r.writeSpeakerLink(r.speakerLink); err != nil {
		return profiles, err
	}
	return r.readProfiles(ctx, r.beam, env)
}

// learnedMAC: whether Beam saved a MAC into the scratch profile of a
// generic run without wake permission, and whether it is another one.
func (r *runner) learnedMAC(profiles acceptance.Profiles) (learned, other bool) {
	tv := r.selection.TV
	got, ok := profiles.TVs[tv.Name]
	if !r.withholdMAC || tv.MAC != "" || !ok || got.MAC == "" || len(profiles.TVs) != 1 || got.Kind != "lg" || got.Host != tv.Host {
		return false, false
	}
	return true, r.savedMAC != "" && config.NormMAC(got.MAC) != config.NormMAC(r.savedMAC)
}

// refuseLearnedMAC reads the scratch profile for another device's MAC, which
// the last command may have saved, before the profile is written again. A
// profile that can't be read refuses too: the rewrite would lose what it
// holds, which may be that MAC.
func (r *runner) refuseLearnedMAC(ctx context.Context) error {
	if r.identityRefused != nil || !r.withholdMAC || r.savedMAC == "" {
		return r.identityRefused
	}
	profiles, err := r.readProfiles(ctx, r.beam, r.env)
	if err != nil {
		return fmt.Errorf("reading the scratch profile for a MAC Beam learned: %w", err)
	}
	if _, other := r.learnedMAC(profiles); other {
		r.identityRefused = errDifferentMAC
	}
	return r.identityRefused
}

// errDifferentMAC ends the run: another device may now have the selected
// LG's address. It is kept in identityRefused, as the clean-up rewrites the
// scratch profile that showed it, and no command goes to the TV after it, a
// restoration's included. Only cast quit is still sent, to the run's own
// caster, which would otherwise go on driving that address.
var errDifferentMAC = errors.New("the selected LG's address answered with a different MAC from the saved one: stopping, as it may be another device")

// start is the only path for a journey or restore command. Its allowlist
// prevents a new test from accidentally running an unrelated command. The
// selected exact profile is read back before each device command. Only an
// explicit on command can receive WakeCommand's separate wake environment.
func (r *runner) start(ctx context.Context, args []string, overrides map[string]string, streams childIO) (*child, error) {
	r.starting.Lock()
	defer r.starting.Unlock()
	if r.identityRefused != nil {
		if !slices.Equal(args, []string{"cast", "quit"}) {
			return nil, r.identityRefused
		}
		// The one message after a refusal, on purpose: the run's own
		// caster, reached through the scratch's runtime directory, is told
		// to quit. As it quits it stops its video on the device at that
		// address (player.go's halt), as it was already driving it. Left
		// running, the caster would go on driving that device after the
		// run, and on a Mac nothing would stop it.
		return r.procs.start(ctx, []string{r.beam, "cast", "quit"}, environment(r.env), streams)
	}
	if !allowedArgs(r, args) {
		return nil, fmt.Errorf("command outside the directed LG journey allowlist: %s", commandLabel(args))
	}
	env := maps.Clone(r.env)
	for name, value := range overrides {
		if !(name == "BEAM_TV" && value == r.selection.TV.Name) &&
			!(name == "BEAM_SPEAKER" && r.selection.Speaker != nil && value == r.selection.Speaker.Name && r.speakerLink == value) {
			return nil, errors.New("unsafe directed journey environment override")
		}
		env[name] = value
	}
	argv := append([]string{r.beam}, args...)
	if slices.Equal(args, []string{"on"}) || slices.Equal(args, []string{"tv", "on"}) {
		if _, err := r.privateProfilePath(false); err != nil {
			return nil, err
		}
		var err error
		argv, env, err = acceptance.WakeCommand(argv, env, r.selection.TV,
			func(beam string, env map[string]string) (acceptance.Profiles, error) {
				return r.readProfiles(ctx, beam, env)
			})
		if err != nil {
			return nil, err
		}
	} else if err := r.verifySelection(ctx, env); err != nil {
		return nil, err
	}
	// Do not let repeated relative-volume commands accumulate beyond the
	// authorized saved and adjacent values, even though each step is two.
	if r.selection.Speaker != nil && len(args) == 3 && slices.Equal(args[:2], []string{"sonos", "relative_volume"}) {
		if step, err := strconv.Atoi(args[2]); err == nil {
			current, err := r.speakerSound(ctx)
			if err != nil {
				return nil, err
			}
			if !speakerJourneyVolume(r, strconv.Itoa(current.Volume+step)) {
				return nil, errors.New("relative volume would leave the authorized Sonos sound range")
			}
		}
	}
	// These two commands are the only optional public service calls.
	// Keep proxy exceptions out of the ordinary scratch environment.
	if domain := optionalPublicDomain(r, args); domain != "" {
		env["NO_PROXY"] += "," + domain
		env["no_proxy"] = env["NO_PROXY"]
	}
	return r.procs.start(ctx, argv, environment(env), streams)
}

func commandLabel(args []string) string {
	// Do not print arbitrary argument content from a device or config.
	if len(args) == 0 {
		return "(empty)"
	}
	switch args[0] {
	case "tv", "youtube", "cast", "web", "vol", "volume", "mute", "unmute", "status", "wait-tv", "on", "off", "apps", "tvs", "use", "-t", "sonos", "-s", "devmode":
		return args[0]
	default:
		return "selected TV command"
	}
}

func (r *runner) beamResult(ctx context.Context, limit time.Duration, env map[string]string, args ...string) (Result, error) {
	deadline, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	p, err := r.start(deadline, args, env, childIO{})
	if err != nil {
		return Result{}, err
	}
	result, err := p.wait(deadline)
	if r.ran != nil {
		r.ran(args)
	}
	return result, err
}

func (r *runner) ok(ctx context.Context, args ...string) (Result, error) {
	return r.okWithin(ctx, 90*time.Second, args...)
}

func (r *runner) okWithin(ctx context.Context, limit time.Duration, args ...string) (Result, error) {
	result, err := r.beamResult(ctx, limit, nil, args...)
	if err != nil {
		return result, err
	}
	if result.Code != 0 {
		return result, fmt.Errorf("beam %s exited %d: %s", commandLabel(args), result.Code, r.diagnostic(result))
	}
	return result, nil
}

type statusSnapshot struct {
	acceptance.TV
	On            bool
	SleepIn       *int
	reportedPower string
}

func (r *runner) status(ctx context.Context) (statusSnapshot, error) {
	result, err := r.ok(ctx, "status", "--json")
	if err != nil {
		return statusSnapshot{}, err
	}
	return decodeStatus(result.Out, r.selection.TV.Name)
}

// decodeStatus insists on the selected LG's explicit, internally consistent
// power state. A missing or unknown value must not become the zero/off state
// that tells the restorer to wake a TV or eventually turn it off.
func decodeStatus(text, selected string) (statusSnapshot, error) {
	var response struct {
		TV *struct {
			ID        string  `json:"id"`
			Backend   string  `json:"backend"`
			Reachable *bool   `json:"reachable"`
			Power     *string `json:"power"`
			On        *bool   `json:"on"`
			Volume    *int    `json:"volume"`
			Muted     *bool   `json:"muted"`
			App       string  `json:"app"`
			SleepIn   *int    `json:"sleep_in"`
		} `json:"tv"`
	}
	if err := json.Unmarshal([]byte(text), &response); err != nil {
		return statusSnapshot{}, errors.New("beam status --json did not return a TV")
	}
	tv := response.TV
	if tv == nil || tv.ID != selected || tv.Backend != "lg" || tv.Reachable == nil || tv.Power == nil || tv.On == nil {
		return statusSnapshot{}, errors.New("beam status --json did not identify the selected LG and its power")
	}
	power := *tv.Power
	var on bool
	switch strings.ToLower(power) {
	case "active":
		on, power = true, "Active"
	case "screen off":
		on, power = true, "Screen Off"
	case "screen saver": // on, and gone at the first command; nothing of it is put back
		on, power = true, "Screen Saver"
	case "":
		if *tv.Reachable {
			return statusSnapshot{}, errors.New("the reachable LG did not report its power")
		}
	default:
		if !standbyPower(power) {
			return statusSnapshot{}, errors.New("the selected LG reported an unknown power state")
		}
		if strings.EqualFold(power, "Power Off") {
			// The shared restorer recognizes off, standby and suspend. Keep
			// the raw phrase separately for the status text comparison.
			power = "off"
		}
	}
	if (on && !*tv.Reachable) || on != *tv.On {
		return statusSnapshot{}, errors.New("the selected LG's reachability and power disagree")
	}
	// An LG in Active Standby has no app on screen, which beam status says
	// as "?" (#628). Off, that's no app; on, it still can't be put back.
	if !on && tv.App == "?" {
		tv.App = ""
	}
	if (tv.Volume != nil && (*tv.Volume < 0 || *tv.Volume > 100)) || (tv.App != "" && !restorableApp(tv.App)) ||
		(on && (tv.Volume == nil || tv.Muted == nil || tv.App == "")) {
		return statusSnapshot{}, errors.New("the selected LG did not report a safely restorable volume, mute and app")
	}
	return statusSnapshot{
		TV: acceptance.TV{Reachable: *tv.Reachable, Power: power, Volume: tv.Volume, Muted: tv.Muted, App: tv.App},
		On: *tv.On, SleepIn: tv.SleepIn, reportedPower: *tv.Power,
	}, nil
}

func (r *runner) diagnostic(result Result) string {
	text := result.Err
	if text == "" {
		text = result.Out
	}
	if r.selection.Speaker != nil {
		text = strings.ReplaceAll(text, r.selection.Speaker.Host, "<selected Sonos>")
	}
	for _, value := range []string{r.selection.TV.Host, r.selection.TV.MAC} {
		if value != "" {
			text = strings.ReplaceAll(text, value, "<selected LG>")
		}
	}
	text = strings.TrimSpace(strings.Map(func(ch rune) rune {
		if unicode.IsControl(ch) && ch != '\n' && ch != '\t' {
			return -1
		}
		return ch
	}, text))
	chars := []rune(text)
	if len(chars) > 300 {
		text = string(chars[len(chars)-300:])
	}
	return text
}

func (r *runner) Status(ctx context.Context) (acceptance.TV, error) {
	snapshot, err := r.status(ctx)
	return snapshot.TV, err
}

func (r *runner) Run(ctx context.Context, args ...string) error {
	_, err := r.ok(ctx, args...)
	return err
}

// Speaker is the saved Sonos's separate, explicitly addressed read/restore
// path. A journey can change its main scratch profile, so never use that
// profile when reading or putting back the saved speaker's audio state.
func (r *runner) Speaker(ctx context.Context, args ...string) (string, error) {
	speaker := r.selection.Speaker
	if speaker == nil {
		return "", errors.New("the directed LG runner does not control a speaker")
	}
	allowed := slices.Equal(args, []string{"volume"}) || slices.Equal(args, []string{"mute"})
	if r.savedSpeaker != nil {
		mute := "off"
		if r.savedSpeaker.Muted {
			mute = "on"
		}
		allowed = allowed || slices.Equal(args, []string{"volume", strconv.Itoa(r.savedSpeaker.Volume)}) ||
			slices.Equal(args, []string{"mute", mute})
	}
	if !allowed {
		return "", errors.New("command outside the directed Sonos restoration allowlist")
	}
	status, err := os.Lstat(r.root)
	if err != nil || !status.IsDir() || status.Mode().Perm() != 0o700 || !owned(status) {
		return "", errors.New("the directed scratch root is not private and owned")
	}
	root, err := os.MkdirTemp(r.root, "speaker-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(root)
	env, err := scratchEnv(root, filepath.Dir(r.beam))
	if err != nil {
		return "", err
	}
	env["NO_PROXY"], env["no_proxy"] = speaker.Host, speaker.Host
	dir := filepath.Join(root, "config", "beam")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	settings := config.NewDict()
	record := config.NewDict()
	record.Set("kind", "sonos")
	record.Set("host", speaker.Host)
	settings.SetRecord(config.SpeakerPrefix+speaker.Name, record)
	text, err := config.EncodeSettings(settings)
	if err != nil {
		return "", err
	}
	if err := config.WritePrivate(filepath.Join(dir, "config.toml"), []byte(text)); err != nil {
		return "", err
	}
	profiles, err := r.readProfiles(ctx, r.beam, env)
	if err != nil {
		return "", err
	}
	found, ok := profiles.Speakers[speaker.Name]
	if !ok || len(profiles.TVs) != 0 || len(profiles.Speakers) != 1 || found.Kind != "sonos" || found.Host != speaker.Host {
		return "", errors.New("the separate speaker profile does not identify only the authorized Sonos")
	}
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	argv := append([]string{r.beam, "-s", speaker.Name, "sonos"}, args...)
	p, err := r.procs.start(deadline, argv, environment(env), childIO{})
	if err != nil {
		return "", err
	}
	result, err := p.wait(deadline)
	if err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", fmt.Errorf("speaker command exited %d: %s", result.Code, r.diagnostic(result))
	}
	return strings.TrimSpace(result.Out), nil
}

// privateProfilePath rejects a substituted file or ancestor before a command
// reads settings or a reset writes them. The private scratch is owned by this
// run; all journey groups are stopped before resetting the selected profile.
func (r *runner) privateProfilePath(allowMissing bool) (string, error) {
	for _, path := range []string{r.root, filepath.Join(r.root, "config"), filepath.Join(r.root, "config", "beam")} {
		stat, err := os.Lstat(path)
		if err != nil || !stat.IsDir() || stat.Mode().Perm() != 0o700 || !owned(stat) {
			return "", errors.New("the directed scratch profile directory is not private and owned")
		}
	}
	path := filepath.Join(r.root, "config", "beam", "config.toml")
	stat, err := os.Lstat(path)
	if allowMissing && os.IsNotExist(err) {
		return path, nil
	}
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm() != 0o600 || !owned(stat) {
		return "", errors.New("the directed scratch profile is not a private regular file")
	}
	if sys, ok := stat.Sys().(*syscall.Stat_t); !ok || sys.Nlink != 1 {
		return "", errors.New("the directed scratch profile is linked outside its own file")
	}
	return path, nil
}

// setSpeakerLink writes the scratch profile again, after reading it for a
// MAC the last command learned, which the rewrite would lose.
func (r *runner) setSpeakerLink(link string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.refuseLearnedMAC(ctx); err != nil {
		return err
	}
	return r.writeSpeakerLink(link)
}

func (r *runner) writeSpeakerLink(link string) error {
	path, err := r.privateProfilePath(true)
	if err != nil {
		return err
	}
	text, err := r.selection.ConfigText(link)
	if err != nil {
		return err
	}
	if err := config.WritePrivate(path, []byte(text)); err != nil {
		return err
	}
	r.speakerLink = link
	return nil
}

func (r *runner) UnlinkSpeaker() error { return r.setSpeakerLink("") }

func (r *runner) resetForRestore(ctx context.Context) error {
	if err := r.StopRuns(); err != nil {
		return err
	}
	if err := r.UnlinkSpeaker(); err != nil {
		return err
	}
	return r.verifySelection(ctx, r.env)
}

func (r *runner) StopRuns() error { return r.procs.stopAll() }

func (r *runner) assertNoLegacy() error {
	if _, err := os.Stat(filepath.Join(r.root, "legacy-lgtv-ran")); !os.IsNotExist(err) {
		return errors.New("the removed lgtv tool ran during a journey")
	}
	return nil
}

func (r *runner) close() error {
	return errors.Join(r.StopRuns(), r.watcher.Finish())
}

func portFree(port int) bool {
	l, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// quitCaster ends the caster a journey may have left running. It runs in
// a session of its own, out of StopRuns' reach, and would go on driving the
// TV, with its proxy exceptions.
func (r *runner) quitCaster(ctx context.Context) error {
	if r.castQuit != nil {
		return r.castQuit(ctx)
	}
	return r.Run(ctx, "cast", "quit")
}
