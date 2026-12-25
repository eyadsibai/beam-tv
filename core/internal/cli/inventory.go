package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

const inventoryTimeout = 3 * time.Second

type inventoryRow struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Speaker   string     `json:"speaker,omitempty"`
	Reachable bool       `json:"reachable"`
	Power     *string    `json:"power"`
	On        *bool      `json:"on"`
	App       *string    `json:"app"`
	Playback  *string    `json:"playback"`
	Volume    *int       `json:"volume"`
	Muted     *bool      `json:"muted"`
	LastSeen  *time.Time `json:"last_seen"`
	key       string
}

type inventoryResult struct {
	TVs      []inventoryRow `json:"tvs"`
	Speakers []inventoryRow `json:"speakers"`
}

func configuredInventoryKey(group string, d *config.Dict) string {
	// A replacement at the same name must not inherit a former device's
	// observation. Hash the configured record without writing its contents.
	keys := d.Keys()
	slices.Sort(keys)
	hash := sha256.New()
	fmt.Fprintln(hash, group)
	for _, k := range keys {
		fmt.Fprintf(hash, "%q=%q\n", k, d.Value(k))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func newInventoryRow(group string, d *config.Dict) inventoryRow {
	kind := d.Value("kind")
	if group == "speaker" {
		kind = or(d.Value("kind"), config.DefaultSpeakerKind)
	}
	return inventoryRow{ID: d.Value("name"), Kind: kind, key: configuredInventoryKey(group, d)}
}

func cleanInventoryText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
}

func knownText(s string) *string {
	s = cleanInventoryText(s)
	if s == "" || s == "?" {
		return nil
	}
	return &s
}

func knownPower(power string) *bool {
	switch strings.ToLower(power) {
	case "active", "on", "power on", "screen off":
		on := true
		return &on
	case "active standby", "standby", "off", "power off", "suspend", "suspended":
		on := false
		return &on
	default:
		return nil
	}
}

func (r *inventoryRow) observe(st device.Inventory) {
	if !st.Reachable {
		return
	}
	r.Reachable = true
	r.Power, r.On = knownText(st.Power), knownPower(st.Power)
	r.App, r.Playback = knownText(st.App), knownText(st.Playback)
	r.Volume, r.Muted = st.Volume, st.Muted
	now := time.Now().UTC()
	r.LastSeen = &now
}

func (r *inventoryRow) askTV(ctx context.Context, d *config.Dict) {
	r.Speaker = config.LinkedSpeaker(d)
	conf := tvConfig(r.ID, d)
	conf.Kind = r.Kind
	if conf.Kind == "" || conf.Host == "" && !device.About(conf.Kind).NoNetwork {
		return // Never fall back to an unspecified device or discovery.
	}
	drv, err := device.Open(conf)
	if err != nil {
		return
	}
	if reader, ok := drv.(device.InventoryReader); ok {
		r.observe(reader.Inventory(ctx, conf))
	}
}

func (r *inventoryRow) askSpeaker(ctx context.Context, d *config.Dict) *device.ReceiverStatus {
	conf, ok := speakerOf(d)
	if !ok {
		return nil
	}
	conf, err := follow.Speaker(ctx, conf, false)
	if err != nil {
		return nil // another speaker's answer isn't this one's
	}
	sp, err := device.OpenSpeaker(conf)
	if err != nil {
		return nil
	}
	st, _ := sp.Status(ctx)
	out := device.Inventory{Reachable: st.Answered.Volume || st.Answered.Mute || st.Answered.Playback}
	if st.Answered.Volume && st.Volume.Known {
		out.Volume = &st.Volume.Level
	}
	if st.Answered.Mute {
		out.Muted = &st.Volume.Muted
	}
	if st.Answered.Playback {
		out.Playback = st.Playback
	}
	r.observe(out)
	return st.Receiver
}

func statusInventory(ctx context.Context, settings *config.Dict) inventoryResult {
	tvNames, tvs := config.TVs(settings)
	spNames, speakers := config.Speakers(settings)
	out := inventoryResult{TVs: make([]inventoryRow, len(tvNames)), Speakers: make([]inventoryRow, len(spNames))}
	var wg sync.WaitGroup
	for i, name := range tvNames {
		row, d := &out.TVs[i], tvs[name]
		*row = newInventoryRow("tv", d)
		wg.Add(1)
		go func() {
			defer wg.Done()
			probe, cancel := context.WithTimeout(ctx, inventoryTimeout)
			defer cancel()
			row.askTV(probe, d)
		}()
	}
	for i, name := range spNames {
		row, d := &out.Speakers[i], speakers[name]
		*row = newInventoryRow("speaker", d)
		wg.Add(1)
		go func() {
			defer wg.Done()
			probe, cancel := context.WithTimeout(ctx, inventoryTimeout)
			defer cancel()
			row.askSpeaker(probe, d)
		}()
	}
	wg.Wait()
	out.lastSeen(ctx)
	return out
}

// lastSeen remembers only timestamps and merges concurrent observations in
// private state. A busy or unwritable cache cannot break status output.
func (out *inventoryResult) lastSeen(ctx context.Context) {
	if len(out.TVs)+len(out.Speakers) == 0 {
		return
	}
	lockCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	unlock, err := config.LockState(lockCtx, "status-inventory.lock")
	locked := err == nil
	if locked {
		defer unlock()
	}
	// Atomic replacement permits a read of the previous snapshot even if
	// another command still owns the write lock.
	path := filepath.Join(config.StateDir(), "status-inventory.json")
	seen := make(map[string]time.Time)
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && st.Size() <= 1<<20 {
		if data, err := os.ReadFile(path); err == nil {
			if json.Unmarshal(data, &seen) != nil || seen == nil {
				seen = make(map[string]time.Time)
			}
		}
	}
	changed := false
	for _, rows := range [][]inventoryRow{out.TVs, out.Speakers} {
		for i := range rows {
			row := &rows[i]
			previous := seen[row.key]
			if row.LastSeen != nil {
				if row.LastSeen.After(previous) {
					seen[row.key], changed = *row.LastSeen, true
				} else {
					row.LastSeen = &previous
				}
			} else if !previous.IsZero() {
				row.LastSeen = &previous
			}
		}
	}
	if locked && changed {
		if data, err := json.Marshal(seen); err == nil {
			_ = config.WritePrivate(path, data)
		}
	}
}

func inventoryForm(words []string) bool {
	return len(words) > 1 && words[0] == "status" && slices.Contains(words[1:], "--all")
}

func (b *beam) inventory(ctx context.Context, words []string, environment *config.Dict) int {
	if b.explicitTVSet || b.explicitSpSet {
		fmt.Fprintln(b.stderr, naming.Command()+": --all is for every device")
		return 2
	}
	jsonMode, all := false, false
	for _, word := range words[1:] {
		switch word {
		case "--json":
			if !jsonMode {
				jsonMode = true
				continue
			}
		case "--all":
			if !all {
				all = true
				continue
			}
		}
		fmt.Fprintln(b.stderr, "usage: "+naming.Command()+" status [--all] [--json]")
		return 2
	}
	// Export the validated environment once, without selecting any device. The
	// inventory probes use explicit configured addresses, never the selection.
	environment = environment.Copy()
	for _, key := range []string{"BEAM_TV", "BEAM_SPEAKER", "BEAM_SONOS", "BEAM_TV_KIND", "BEAM_TV_HOST",
		"LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "CAST_HOST", "CECTV_ADAPTER"} {
		environment.Delete(key)
	}
	exportEnvironment(environment)
	out := statusInventory(ctx, b.settings)
	if jsonMode {
		if err := json.NewEncoder(b.stdout).Encode(out); err != nil {
			return 1
		}
		return 0
	}
	now := time.Now()
	w := tabwriter.NewWriter(b.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "Device\tKind\tPower\tApp / playback\tVolume\tLast seen")
	for _, rows := range [][]inventoryRow{out.TVs, out.Speakers} {
		for _, row := range rows {
			power, activity, volume, seen := "-", "-", "-", "-"
			if !row.Reachable {
				power = "no answer"
			} else if row.On != nil {
				if *row.On {
					power = "on"
				} else {
					power = "off"
				}
			}
			if row.App != nil {
				label, _ := apps.ScreenName(*row.App)
				activity = or(label, *row.App)
			} else if row.Playback != nil {
				activity = inventoryPlayback(*row.Playback)
			}
			if row.Volume != nil {
				volume = strconv.Itoa(*row.Volume)
			}
			if row.Reachable {
				seen = "now"
			} else if row.LastSeen != nil {
				seen = inventorySeen(*row.LastSeen, now)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", cleanInventoryText(row.ID), or(cleanInventoryText(row.Kind), "-"), power, activity, volume, seen)
		}
	}
	if err := w.Flush(); err != nil {
		return 1
	}
	return 0
}

func inventoryPlayback(raw string) string {
	switch strings.ToUpper(raw) {
	case "PLAYING":
		return "playing"
	case "PAUSED", "PAUSED_PLAYBACK":
		return "paused"
	case "STOPPED":
		return "stopped"
	case "NO_MEDIA_PRESENT":
		return "nothing playing"
	case "TRANSITIONING", "LG_TRANSITIONING":
		return "starting"
	default:
		return "-"
	}
}

func inventorySeen(seen, now time.Time) string {
	local := seen.In(now.Location())
	switch local.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return local.Format("15:04")
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return "yesterday " + local.Format("15:04")
	default:
		return local.Format(time.DateOnly)
	}
}
