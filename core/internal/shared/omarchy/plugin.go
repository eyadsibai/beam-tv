// Package omarchy identifies the working bar plugin during the rename bridge.
package omarchy

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

const (
	LegacyID = "eyad.beam"
	ID       = "eyad.rimokon"
	Repo     = "https://github.com/eyadsibai/omarchy-rimokon-plugin"
)

type State uint8

const (
	Unknown State = iota
	Missing
	Disabled
	Enabled
)

type Plugins map[string]State

// Parse accepts Omarchy's enabled and state representations. A malformed list
// cannot establish that enabling or disabling a plugin is safe.
func Parse(data []byte) Plugins {
	var entries []struct{ ID, Enabled, State any }
	if json.Unmarshal(data, &entries) != nil || entries == nil {
		return nil
	}
	plugins := make(Plugins)
	for _, p := range entries {
		id, ok := p.ID.(string)
		if !ok || (id != ID && id != LegacyID) {
			continue
		}
		if p.Enabled == true || p.State == "enabled" {
			plugins[id] = Enabled
		} else if plugins[id] != Enabled {
			plugins[id] = Disabled
		}
	}
	return plugins
}

func (p Plugins) State(id string) State {
	if p == nil {
		return Unknown
	}
	if state, ok := p[id]; ok {
		return state
	}
	return Missing
}

// Preferred chooses the enabled replacement ahead of the old plugin. The old
// plugin remains the route while it's the enabled one. Switched off, it counts as
// missing: it's archived, so nothing may offer to turn it on again.
func (p Plugins) Preferred() (string, State) {
	if p.State(ID) != Enabled && p.State(LegacyID) == Enabled {
		return LegacyID, Enabled
	}
	if p == nil {
		return LegacyID, Unknown
	}
	return ID, p.State(ID)
}

func Read(ctx context.Context) Plugins {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "omarchy", "plugin", "list", "--json")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return Parse(out)
}

func PreferredID(ctx context.Context) string {
	id, _ := Read(ctx).Preferred()
	return id
}
