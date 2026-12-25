package device

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// AudioTarget identifies the destination after routing. A TV's linked speaker
// is a speaker target, and an address override identifies its new destination.
type AudioTarget struct {
	Output string // tv or speaker
	Info
	Channel string // MusicCast zone, HEOS player ID or CEC logical address
	// LockHost is the connected endpoint, when a transport already knows
	// the actual address it reached. Host remains the configured identity.
	LockHost string
	// ConfirmedName is set only when the driver verified that a rediscovered
	// address belongs to its configured named TV.
	ConfirmedName bool
	// Settings belongs to the existing remote connection when one
	// exists. A transient malformed config must not discard its rules.
	Settings *AudioPolicySettings
}

// AudioPolicySettings keeps the last valid immutable settings snapshot for
// a live connection. Always try the current file, so a completed edit is
// effective without reconnecting. A failed read cannot erase an active cap,
// nor can a missing or empty file, as some editors leave it while they save.
type AudioPolicySettings struct {
	mu            sync.Mutex
	last          *config.Dict
	warning       io.Writer
	warningPrefix string
	warned        bool
}

// WarnOnInvalidConfig reports a failed refresh on the pipe's stderr, keeping
// the protocol and last valid policy intact. Never print the parse error:
// it may contain user settings. A valid read ends the warning episode.
func (settings *AudioPolicySettings) WarnOnInvalidConfig(w io.Writer, prefix string) {
	settings.mu.Lock()
	defer settings.mu.Unlock()
	settings.warning = w
	settings.warningPrefix = prefix
}

// KeptAudioSettings are the settings of a connection being opened, primed.
func KeptAudioSettings() *AudioPolicySettings {
	settings := &AudioPolicySettings{}
	settings.Prime()
	return settings
}

// Prime takes the initial snapshot while the connection is established.
// On failure the first volume command can refresh or refuse safely.
func (settings *AudioPolicySettings) Prime() {
	_, _ = settings.snapshot()
}

func (settings *AudioPolicySettings) snapshot() (*config.Dict, error) {
	if settings == nil {
		return config.Settings()
	}
	settings.mu.Lock()
	current, err := config.Settings()
	saving := err == nil && current.NoConfig() && settings.last != nil && !settings.last.NoConfig()
	if err == nil && !saving {
		settings.last = current
		settings.warned = false
		settings.mu.Unlock()
		return current, nil
	}
	if settings.last != nil {
		last := settings.last
		w, prefix := settings.warning, settings.warningPrefix
		warn := w != nil && !settings.warned
		if warn {
			settings.warned = true
		}
		settings.mu.Unlock()
		if warn {
			fmt.Fprintf(w, "%s: config.toml could not be read; using last valid volume settings\n", prefix)
		}
		return last, nil
	}
	settings.mu.Unlock()
	return nil, Wrap(ErrCantDo, "volume settings unavailable; fix config.toml", errors.Join(ErrVolumePolicy, err))
}

func (target AudioTarget) SettingsSnapshot() (*config.Dict, error) {
	return target.Settings.snapshot()
}

// keepingSettings is target for one change of its volume: without a connection that keeps settings,
// the change keeps those it begins with, so its later looks at the limits can't lose them.
func (target AudioTarget) keepingSettings() (AudioTarget, error) {
	if target.Settings != nil {
		return target, nil
	}
	settings, err := config.Settings()
	if err != nil {
		return target, err
	}
	target.Settings = &AudioPolicySettings{last: settings}
	return target, nil
}

func canonicalAudioHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if ip, ok := netdial.Literal(host); ok {
		return ip.Unmap().String()
	}
	return host
}

// PolicyLockNames identifies the physical output after routing. Hostname
// candidates are all locked in sorted order so an overlapping alias cannot
// race a write. Known connected endpoints need only their actual address.
func (target AudioTarget) PolicyLockNames(ctx context.Context) []string {
	names, _ := target.policyLockNames(ctx)
	return names
}

func (target AudioTarget) policyLockNames(ctx context.Context) ([]string, bool) {
	var identities []string
	known := true
	switch target.Kind {
	case "heos":
		id, ok := textfmt.Int(target.Channel)
		if ok {
			identities = []string{"speaker/heos/" + id.String()}
		} else {
			identities = []string{"speaker/heos/unknown"}
			known = false
		}
	case "cec":
		// One for every adapter of this computer: auto may be any of them, and
		// a bus may share an AVR between logical TV addresses.
		identities = []string{"tv/cec"}
	default:
		host := target.Host
		if target.LockHost != "" {
			host = target.LockHost
		}
		resolve, cancel := context.WithTimeout(ctx, 2*time.Second)
		hosts, resolved := audioHosts(resolve, host)
		known = resolved
		cancel()
		if len(hosts) == 0 {
			hosts = []string{"unknown/" + target.Name}
		}
		prefix := target.Output + "/"
		// Network TV protocols (LG, Samsung, Cast and DLNA) can control
		// the same TV. Speakers are separate physical audio outputs.
		if target.Output == "speaker" {
			prefix += target.Kind + "/"
			if target.Kind == "musiccast" {
				zone := target.Channel
				if zone == "" {
					zone = "main"
				}
				prefix += zone + "/"
			}
		}
		for _, host := range hosts {
			identities = append(identities, prefix+host)
		}
	}
	names := make([]string, 0, len(identities))
	for _, identity := range identities {
		id := sha256.Sum256([]byte(identity))
		names = append(names, fmt.Sprintf("volume-policy-%x.lock", id))
	}
	slices.Sort(names)
	return slices.Compact(names), known
}

// cecDevice is what an adapter's path names, whichever way it's written.
func cecDevice(adapter string) string {
	if adapter == "" || adapter == "auto" {
		return "auto"
	}
	if st, err := os.Stat(adapter); err == nil {
		if stat, ok := st.Sys().(*syscall.Stat_t); ok {
			if st.Mode()&os.ModeDevice != 0 {
				return fmt.Sprintf("device-%d", stat.Rdev)
			}
			return fmt.Sprintf("file-%d-%d", stat.Dev, stat.Ino)
		}
	}
	return filepath.Clean(adapter)
}

func (target AudioTarget) records(settings *config.Dict) map[string]*config.Dict {
	if target.Output == "speaker" {
		_, records := config.Speakers(settings)
		return records
	}
	_, records := config.TVs(settings)
	return records
}

// audioHosts resolves only an explicitly configured hostname, never scans for
// devices. Candidate lists include all addresses that the normal dialer may use.
func audioHosts(ctx context.Context, host string) ([]string, bool) {
	host = canonicalAudioHost(host)
	if host == "" {
		return nil, false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return []string{host}, true
	}
	ips, err := netdial.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return []string{host}, false
	}
	result := []string{host}
	for _, ip := range ips {
		result = append(result, canonicalAudioHost(ip.String()))
	}
	return result, true
}

func hostMatch(ctx context.Context, a, b string) (matched, known bool) {
	if canonicalAudioHost(a) == canonicalAudioHost(b) {
		return true, true
	}
	as, aKnown := audioHosts(ctx, a)
	bs, bKnown := audioHosts(ctx, b)
	for _, x := range as {
		for _, y := range bs {
			if x == y {
				return true, true
			}
		}
	}
	return false, aKnown && bKnown
}

// matches reports if the target and configured record identify the same
// audio output, or if the address comparison could not be completed. TV
// network protocols can share a physical host (e.g. webOS and DLNA). Speaker
// kinds and explicit zones/player IDs name different physical outputs.
func (target AudioTarget) matches(ctx context.Context, record *config.Dict) (matched, known bool) {
	kind := record.Value("kind")
	if target.Output == "speaker" && kind == "" {
		kind = config.DefaultSpeakerKind
	}
	if target.Output == "speaker" && target.Kind != kind {
		return false, true
	}
	if target.Kind == "cec" || kind == "cec" {
		configured := record.Value("host")
		// auto can designate the same adapter as an explicit path. Keep
		// the more restrictive rule where its physical identity is unknown.
		return target.Kind == kind && sameCECAdapter(target.Host, configured), true
	}
	switch target.Kind {
	case "musiccast":
		zone := record.Value("zone")
		if zone == "" {
			zone = "main"
		}
		if zone != target.Channel {
			return false, true
		}
	case "heos":
		// HEOS controllers address a player by its unique numeric PID,
		// including players whose own address differs from the controller.
		// An implicit configured PID cannot rule out a match even when the
		// controller addresses differ. Keep its rule conservatively.
		pid, pidKnown := textfmt.Int(record.Value("pid"))
		actual, actualKnown := textfmt.Int(target.Channel)
		if !pidKnown || !actualKnown {
			return false, false
		}
		return pid.Cmp(actual) == 0, true
	}
	if target.ConfirmedName && target.Kind == kind && target.Name == record.Value("name") {
		return true, true
	}
	configured := record.Value("host")
	match, known := hostMatch(ctx, target.Host, configured)
	if match || target.LockHost == "" || target.LockHost == target.Host {
		return match, known
	}
	actualMatch, actualKnown := hostMatch(ctx, target.LockHost, configured)
	return actualMatch, known && actualKnown
}

func sameCECAdapter(a, b string) bool {
	if a == b || a == "auto" || b == "auto" || a == "" || b == "" {
		return true
	}
	// Two explicit adapter paths may be aliases to the same device node.
	return cecDevice(a) == cecDevice(b)
}

// HasQuietHours identifies any rule that can govern this physical output,
// including a rule whose window has not yet started. Unknown aliases are
// treated conservatively, as in cap. A caller's ceiling is such a rule for every output.
func (target AudioTarget) HasQuietHours(ctx context.Context) (bool, error) {
	if _, ceiling := volumeCeiling(ctx); ceiling {
		return true, ctx.Err()
	}
	settings, err := target.SettingsSnapshot()
	if err != nil {
		return false, err
	}
	limits := settings.VolumeLimits()
	if limits == nil {
		return false, nil
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for name, record := range target.records(settings) {
		if !limits.HasQuietHours(target.Output, name) {
			continue
		}
		matched, known := target.matches(resolveCtx, record)
		if matched || !known {
			return true, ctx.Err()
		}
	}
	return false, ctx.Err()
}

func (target AudioTarget) cap(ctx context.Context, settings *config.Dict, now time.Time) (int, bool) {
	limits := settings.VolumeLimits()
	cap, active := 0, false
	for name, record := range target.records(settings) {
		maximum, ok := limits.Cap(target.Output, name, now)
		if !ok || active && maximum >= cap {
			continue
		}
		matched, known := target.matches(ctx, record)
		// If a saved policy name cannot be resolved, conservatively keep
		// its cap: an unresolved alias must not allow an unsafe raise.
		if matched || !known {
			cap, active = maximum, true
		}
	}
	return cap, active
}

// A bounded wait protects every potentially louder or ambiguous operation.
// Direct reductions can use a shorter wait and proceed without the advisory
// lock. The request's own cancellation still takes precedence.
const (
	volumePolicyWait     = 2 * time.Second
	safeVolumePolicyWait = 250 * time.Millisecond
)

// Its context is the one that holds the lock.
type volumeMutation func(ctx context.Context, cap int, active bool) error
type policyFallback func(cap int, active bool, lockErr error) error

func (target AudioTarget) guarded(ctx context.Context, mutate volumeMutation, fallback policyFallback) error {
	settings, err := target.SettingsSnapshot()
	if err != nil {
		return err
	}
	if !Limited(ctx, settings) {
		return mutate(ctx, 0, false)
	}
	apply := func(ctx context.Context) error {
		// Read again under the lock; rules may have changed while waiting.
		cap, active, err := target.currentCap(ctx)
		if err != nil {
			return err
		}
		return mutate(ctx, cap, active)
	}
	var onUnavailable func(error) error
	if fallback != nil {
		onUnavailable = func(lockErr error) error {
			cap, active, err := target.currentCap(ctx)
			if err != nil {
				return err
			}
			return fallback(cap, active, lockErr)
		}
	}
	return target.withVolumePolicy(ctx, apply, onUnavailable)
}

type volumePolicyLockKey struct{}

// WithVolumePolicy holds the same audio lock across a multi-stage operation
// such as setting a startup volume and launching its app. The callback passes
// its context to nested guarded writes so they do not take the lock twice.
func (target AudioTarget) WithVolumePolicy(ctx context.Context, run func(context.Context) error) error {
	return target.withVolumePolicy(ctx, run, nil)
}

func (target AudioTarget) withVolumePolicy(ctx context.Context, run func(context.Context) error, fallback func(error) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	held, _ := ctx.Value(volumePolicyLockKey{}).(map[string]bool)
	names, known := target.policyLockNames(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !known {
		refusal := volumePolicyError("can't identify the audio output for its volume policy lock")
		if fallback != nil {
			return fallback(refusal)
		}
		return refusal
	}
	var missing []string
	for _, name := range names {
		if !held[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return run(ctx)
	}
	interval := volumePolicyWait
	if fallback != nil {
		interval = safeVolumePolicyWait
	}
	wait, cancel := context.WithTimeout(ctx, interval)
	defer cancel()
	var unlocks []func()
	release := func() {
		for _, unlock := range unlocks {
			unlock()
		}
	}
	for _, name := range missing {
		unlock, err := config.LockState(wait, name)
		if err != nil {
			release()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			refusal := Wrap(ErrCantDo, "volume policy lock unavailable; try again", errors.Join(ErrVolumePolicy, err))
			if fallback != nil {
				return fallback(refusal)
			}
			return refusal
		}
		unlocks = append(unlocks, unlock)
	}
	defer release()
	cancel()
	all := make(map[string]bool, len(held)+len(missing))
	for name := range held {
		all[name] = true
	}
	for _, name := range missing {
		all[name] = true
	}
	return run(context.WithValue(ctx, volumePolicyLockKey{}, all))
}

// CheckRequestedLevel uses the same output, alias checks and time window as
// a direct command. A restore must never bypass a newer or quieter limit.
func (target AudioTarget) CheckRequestedLevel(ctx context.Context, level int) error {
	cap, has, err := target.currentCap(ctx)
	if err != nil {
		return err
	}
	if has && level > cap {
		return fmt.Errorf("activity level exceeds the current volume limit of %d", cap)
	}
	return nil
}

func (target AudioTarget) currentCap(ctx context.Context) (int, bool, error) {
	settings, err := target.SettingsSnapshot()
	if err != nil {
		return 0, false, err
	}
	ceiling, limited := volumeCeiling(ctx)
	if settings.VolumeLimits() == nil {
		return ceiling, limited, ctx.Err()
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cap, active := target.cap(resolveCtx, settings, time.Now())
	if limited && (!active || ceiling < cap) {
		cap, active = ceiling, true
	}
	return cap, active, ctx.Err()
}

type volumeReader func(context.Context) (Volume, error)

// ErrVolumePolicy identifies a refusal that does not mean the device connection failed.
var ErrVolumePolicy = errors.New("volume policy refused the operation")

func volumePolicyError(message string) error {
	return Wrap(ErrCantDo, message, ErrVolumePolicy)
}

func capRefusal(cap int) error {
	return volumePolicyError(fmt.Sprintf("volume limit is %d right now", cap))
}

func unknownVolume(cap int) error {
	return volumePolicyError(fmt.Sprintf("volume limit is %d right now; can't safely increase or unmute without a known level", cap))
}

// knownLevel is the level, or why it isn't made louder: a TV that can't be reached is said to be
// that (ErrUnreachable, as its driver says it), and whatever else kept the level from being
// read is the limits' refusal. Nothing is sent either way.
func knownLevel(ctx context.Context, read volumeReader, cap int) (int, error) {
	vol, err := read(ctx)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if errors.Is(err, ErrUnreachable) {
		return 0, err
	}
	if err != nil || !vol.Known || vol.Level < 0 || vol.Level > 100 {
		return 0, unknownVolume(cap)
	}
	return vol.Level, nil
}

// ChangeVolume serialises the check and write for the actual output. points
// maps a positive relative change to an exact absolute change. Zero means
// that the driver's volume can only be stepped and no upward bound is known.
func (target AudioTarget) ChangeVolume(ctx context.Context, change VolumeChange, points int, read volumeReader, send func(VolumeChange, int, bool) error) error {
	return target.changeVolume(ctx, change, points, read, nil, send, true)
}

// ChangeVolumeViaAbsolute is for a driver whose decrement reads the current
// level and sends an absolute write. It cannot safely bypass a busy lock.
func (target AudioTarget) ChangeVolumeViaAbsolute(ctx context.Context, change VolumeChange, points int, read volumeReader, send func(VolumeChange, int, bool) error) error {
	return target.changeVolume(ctx, change, points, read, nil, send, false)
}

func (target AudioTarget) changeVolume(ctx context.Context, change VolumeChange, points int, read volumeReader, raise func(context.Context) error, send func(VolumeChange, int, bool) error, directDown bool) error {
	target, err := target.keepingSettings()
	if err != nil {
		return err
	}
	var fallback policyFallback
	if directDown && change.Step < 0 {
		fallback = func(cap int, active bool, _ error) error { return send(change, cap, active) }
	}
	return target.guarded(ctx, func(ctx context.Context, cap int, active bool) error {
		if !active || change.Step < 0 {
			return send(change, cap, active)
		}
		to := max(0, min(100, change.To))
		if change.Step == 0 && to > cap {
			return capRefusal(cap)
		}
		if change.Step == 0 && points > 0 {
			return send(change, cap, active)
		}
		level, err := knownLevel(ctx, read, cap)
		if err != nil {
			return err
		}
		cap, active, err = target.currentCap(ctx)
		if err != nil {
			return err
		}
		if !active {
			return send(change, cap, active)
		}
		if change.Step == 0 && to > cap {
			return capRefusal(cap)
		}
		if points == 0 {
			if change.Step != 0 || to > level {
				if raise != nil && level < cap {
					if level+firstPressRoom > cap {
						return firstPressRefusal(cap, level)
					}
					return raise(ctx)
				}
				return volumePolicyError(fmt.Sprintf("volume limit is %d right now; this output has no safely bounded volume increase", cap))
			}
			return send(change, cap, active)
		}
		// Avoid overflow even for direct callers with unbounded step values.
		if change.Step > (cap-level)/points || level > cap {
			return capRefusal(cap)
		}
		return send(VolumeChange{To: level + change.Step*points}, cap, active)
	}, fallback)
}

// MuteVolume allows explicit muting regardless of the current cap. Unmuting
// requires a known level at or below an active cap.
func (target AudioTarget) MuteVolume(ctx context.Context, on bool, read volumeReader, send func(int, bool) error) error {
	return target.MuteVolumeWithFallback(ctx, on, read, send, func(cap int, active bool, _ error) error {
		return send(cap, active)
	})
}

// MuteVolumeWithFallback lets toggle-based drivers handle an unavailable lock
// without claiming their mute toggle is always a safe reduction. A nil
// fallback requires the lock. Unmute always requires it.
func (target AudioTarget) MuteVolumeWithFallback(ctx context.Context, on bool, read volumeReader, send func(int, bool) error, fallback func(int, bool, error) error) error {
	target, err := target.keepingSettings()
	if err != nil {
		return err
	}
	if !on {
		fallback = nil
	}
	return target.guarded(ctx, func(ctx context.Context, cap int, active bool) error {
		if !active || on {
			return send(cap, active)
		}
		level, err := knownLevel(ctx, read, cap)
		if err != nil {
			return err
		}
		cap, active, err = target.currentCap(ctx)
		if err != nil {
			return err
		}
		if active && level > cap {
			return capRefusal(cap)
		}
		return send(cap, active)
	}, fallback)
}

// CheckVolumeRetry rechecks the current cap immediately before resending
// an explicit refusal. The caller retains its audio lock. A raw upward step
// is unsafe if a limit took effect while the retry was waiting.
func (target AudioTarget) CheckVolumeRetry(ctx context.Context, change VolumeChange) error {
	cap, active, err := target.currentCap(ctx)
	if err != nil || !active || change.Step < 0 {
		return err
	}
	if change.Step > 0 || change.To > cap {
		return capRefusal(cap)
	}
	return nil
}

// CheckUnmuteRetry reads the level again when a device previously refused
// unmute and the current cap may have changed.
func (target AudioTarget) CheckUnmuteRetry(ctx context.Context, read volumeReader) error {
	cap, active, err := target.currentCap(ctx)
	if err != nil || !active {
		return err
	}
	level, err := knownLevel(ctx, read, cap)
	if err != nil {
		return err
	}
	cap, active, err = target.currentCap(ctx)
	if err != nil {
		return err
	}
	if active && level > cap {
		return capRefusal(cap)
	}
	return nil
}

// ToggleMute preserves a safe toggle and can replace it with an explicit mute
// when the driver's reply includes a known mute state. An unknown toggle might
// unmute, so it requires a known level under the cap.
func (target AudioTarget) ToggleMute(ctx context.Context, read func(context.Context) (Volume, bool, error), send func(on, explicit bool) error) error {
	target, err := target.keepingSettings()
	if err != nil {
		return err
	}
	return target.guarded(ctx, func(ctx context.Context, cap int, active bool) error {
		if !active {
			return send(false, false)
		}
		vol, muteKnown, err := read(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cap, active, capErr := target.currentCap(ctx)
		if capErr != nil {
			return capErr
		}
		if !active {
			return send(false, false)
		}
		if err == nil && muteKnown && !vol.Muted {
			return send(true, true)
		}
		if errors.Is(err, ErrUnreachable) {
			return err
		}
		if err != nil || !vol.Known || vol.Level < 0 || vol.Level > 100 {
			return unknownVolume(cap)
		}
		if vol.Level > cap {
			return capRefusal(cap)
		}
		return send(!vol.Muted, muteKnown)
	}, nil)
}

// AppStartup finds the rule for the actual TV, including addressed aliases.
// The lowest requested startup level wins if aliases specify different ones.
func (target AudioTarget) AppStartup(ctx context.Context, settings *config.Dict, app string) (level int, speaker string, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	names, records := config.TVs(settings)
	for _, name := range names {
		record := records[name]
		start, ok := settings.VolumeLimits().Startup(name, app)
		if !ok {
			continue
		}
		matched, known := target.matches(ctx, record)
		if !known {
			return 0, "", false, volumePolicyError("can't confirm the output for this app's startup volume")
		}
		if matched && (!found || start < level) {
			level, speaker, found = start, config.LinkedSpeaker(record), true
		}
	}
	// When the caller selected a matching named TV, use its configured link.
	if found && records[target.Name] != nil {
		if matched, _ := target.matches(ctx, records[target.Name]); matched {
			speaker = config.LinkedSpeaker(records[target.Name])
		}
	}
	return
}

type volumeCeilingKey struct{}

// WithVolumeCeiling is ctx for changes that mustn't make an output louder than most, whatever the
// settings allow (a guest's). It's a limit like theirs, and the lowest counts: it's kept where they
// are, at each write and each retry, in every driver.
func WithVolumeCeiling(ctx context.Context, most int) context.Context {
	if outer, set := volumeCeiling(ctx); set {
		most = min(most, outer)
	}
	return context.WithValue(ctx, volumeCeilingKey{}, most)
}

func volumeCeiling(ctx context.Context) (most int, set bool) {
	most, set = ctx.Value(volumeCeilingKey{}).(int)
	return most, set
}

// Limited says whether anything may limit the volume, now or later: the settings, or ctx's ceiling.
func Limited(ctx context.Context, settings *config.Dict) bool {
	_, ceiling := volumeCeiling(ctx)
	return ceiling || settings.VolumeLimits() != nil
}
