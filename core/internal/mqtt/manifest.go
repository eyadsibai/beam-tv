package mqtt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

type authorization struct {
	ID       string
	Revision string
	Fields   []Field `json:",omitempty"`
}
type manifest struct {
	Installation string
	Broker       string
	Approved     map[string]authorization
	Topics       []string
}

func put(path string, m manifest) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("MQTT discovery inventory is too large")
	}
	if err := config.WritePrivate(path, data); err != nil {
		return err
	}
	for _, p := range []string{path, filepath.Dir(path)} {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		err = f.Sync()
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func readManifest(path, broker string) (manifest, error) {
	var m manifest
	err := readPrivate(path, &m)
	if errors.Is(err, os.ErrNotExist) {
		return manifest{Installation: strings.ToLower(rand.Text()), Broker: broker}, nil
	}
	if err != nil { // not mqtt.json, which the same words are about
		return manifest{}, fmt.Errorf("%s, the record of the last review: %w. If it's damaged, delete it and run rimokon mqtt review", filepath.Base(path), err)
	}
	if m.Broker != broker {
		if len(m.Topics) != 0 {
			return manifest{}, errors.New("withdraw discovery at the previous broker first")
		}
		// Nothing retained. Never transfer approval or device IDs between brokers.
		return manifest{Installation: strings.ToLower(rand.Text()), Broker: broker}, nil
	}
	if !token(m.Installation) {
		return manifest{}, errors.New("invalid MQTT installation ID")
	}
	for _, t := range m.Approved {
		if !token(t.ID) {
			return manifest{}, errors.New("invalid MQTT device ID")
		}
	}
	for _, name := range m.Topics {
		if !ownedTopic(m.Installation, name) {
			return manifest{}, errors.New("unrecognized discovery manifest; no topics removed")
		}
	}
	return m, nil
}

func token(s string) bool {
	return len(s) == 26 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz234567") == ""
}

func ownedTopic(installation, topic string) bool {
	parts := strings.Split(topic, "/")
	if !token(installation) {
		return false
	}
	if len(parts) == 3 {
		return parts[0] == root && parts[1] == installation && parts[2] == "available"
	}
	if len(parts) == 5 {
		return parts[0] == root && parts[1] == installation && token(parts[2]) && safeSegment(parts[3]) && (parts[4] == "available" || parts[4] == "state")
	}
	if len(parts) != 4 {
		return false
	}
	switch parts[0] {
	case "homeassistant":
		return platform(parts[1]) && strings.HasPrefix(parts[2], installation+"_") && safeSegment(parts[2]) && parts[3] == "config"

	}
	return false
}

func safeSegment(s string) bool {
	return s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

func fingerprint(t Target) string {
	version := t.Device.Revision()
	d, err := json.Marshal(struct {
		Export     Export
		Fields     []Field
		Generation string
	}{t.Export, t.Fields, version})
	if err != nil || version == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(d))
}

// Review is the only operation allowed to authorize a new endpoint. A
// restart and an HA birth can only reopen what the owner already reviewed.
func Review(p Profile, path string, targets []Target) (*Bridge, error) {
	return prepare(p, path, targets, true)
}

func Open(p Profile, path string, targets []Target) (*Bridge, error) {
	return prepare(p, path, targets, false)
}

func prepare(p Profile, path string, targets []Target, review bool) (*Bridge, error) {
	m, err := readManifest(path, p.Broker)
	if err != nil {
		return nil, err
	}
	if len(targets) != len(p.Export) {
		return nil, errors.New("an allowed target is missing")
	}
	// Keep the caller's full inventory for the next explicit review.
	targets = slices.Clone(targets)
	var pending []string
	current := map[string]authorization{}
	for i, t := range targets {
		if !reflect.DeepEqual(p.Export[i], t.Export) || t.Device == nil || len(t.Fields) == 0 {
			return nil, errors.New("invalid MQTT target selection")
		}
		key := t.Kind + "/" + t.Name
		if _, dup := current[key]; dup {
			return nil, errors.New("duplicate MQTT target")
		}
		seen := map[string]bool{}
		for _, f := range t.Fields {
			if !f.valid() || seen[f.Key] {
				return nil, errors.New("invalid MQTT capability")
			}
			seen[f.Key] = true
		}
		entry := m.Approved[key]
		digest := fingerprint(t)
		if digest == "" {
			return nil, errors.New("MQTT target identity unavailable")
		}
		// An upgrade can add, remove or change field definitions. Identify
		// the device with the original list, then intersect the two lists.
		// Never silently grant a wider range, added option or changed type.
		if entry.Fields == nil && entry.Revision == digest {
			entry.Fields = t.Fields // exact match with an older manifest
		}
		was := t
		was.Fields = entry.Fields
		if len(entry.Fields) == 0 || entry.Revision != fingerprint(was) {
			if !review {
				return nil, errors.New("target changed; review the MQTT exports before reconnecting")
			}
			entry.ID = strings.ToLower(rand.Text())
		} else if !review {
			var allowed []Field
			for _, f := range t.Fields {
				if slices.ContainsFunc(entry.Fields, func(old Field) bool { return reflect.DeepEqual(old, f) }) {
					allowed = append(allowed, f)
				} else {
					pending = append(pending, t.Name+" "+f.Key)
				}
			}
			targets[i].Fields = allowed
		}
		if review {
			entry.Fields = t.Fields
			entry.Revision = digest
		}
		current[key] = entry
	}
	if !review && len(current) != len(m.Approved) {
		return nil, errors.New("MQTT exports changed; review the list")
	}
	m.Approved = current
	if review {
		if err := put(path, m); err != nil {
			return nil, err
		}
	}
	x := &Bridge{path: path, manifest: m, targets: targets, pending: pending}
	x.Availability = root + "/" + m.Installation + "/available"
	return x, nil
}

// A failed clear keeps the full inventory, including topics acknowledged
// before the connection broke. Empty retained publishes are idempotent.
func Withdraw(ctx context.Context, b Bus, path, broker string) error {
	m, err := readManifest(path, broker)
	if err != nil {
		return err
	}
	for _, topic := range m.Topics {
		if err := b.Publish(ctx, topic, "", true); err != nil {
			return err
		}
	}
	m.Topics = nil
	m.Approved = nil
	return put(path, m)
}

func (x *Bridge) track(ctx context.Context, b Bus, want []string) error {
	old := x.manifest.Topics
	// Record possible new topics before publishing any of them.
	union := append(slices.Clone(old), want...)
	slices.Sort(union)
	union = slices.Compact(union)
	if !slices.Equal(union, old) {
		x.manifest.Topics = union
		if err := put(x.path, x.manifest); err != nil {
			return err
		}
	}
	for _, oldTopic := range old {
		if !slices.Contains(want, oldTopic) {
			if err := b.Publish(ctx, oldTopic, "", true); err != nil {
				return err
			}
		}
	}
	slices.Sort(want)
	if !slices.Equal(union, want) {
		x.manifest.Topics = want
		return put(x.path, x.manifest)
	}
	return nil
}
