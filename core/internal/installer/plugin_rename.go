package installer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/omarchy"
)

const oldPluginRel = pluginsRoot + "/" + omarchy.LegacyID
const newPluginRel = pluginsRoot + "/" + omarchy.ID

// During the bridge, a former installation stays on disk, even if installation
// of the replacement failed. It is removed only by an explicit uninstall.
func (s *session) migratePlugin(ctx context.Context) error {
	if _, err := os.Stat(s.home(oldPluginRel)); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("couldn't check the former plugin: %w", err)
	}
	if !s.pluginOwned(s.home(newPluginRel)) {
		return nil
	}
	path, err := s.Commands.LookPath("omarchy")
	if err != nil {
		return nil
	}
	list := func() omarchy.Plugins {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var output bytes.Buffer
		if err := s.exec(ctx, path, "", []string{"plugin", "list", "--json"}, &output, io.Discard); err != nil {
			return nil
		}
		return omarchy.Parse(output.Bytes())
	}
	plugins := list()
	if plugins == nil {
		return fmt.Errorf("couldn't read the Omarchy plugin list; leaving %s as it was", omarchy.LegacyID)
	}
	if plugins.State(omarchy.LegacyID) != omarchy.Enabled {
		return ctx.Err()
	}
	if plugins.State(omarchy.ID) != omarchy.Enabled {
		if err := s.exec(ctx, path, "", []string{"plugin", "enable", omarchy.ID}, s.Out, s.Err); err != nil {
			return fmt.Errorf("couldn't enable %s; %s is still enabled: %w", omarchy.ID, omarchy.LegacyID, err)
		}
		if list().State(omarchy.ID) != omarchy.Enabled {
			return fmt.Errorf("couldn't confirm %s is enabled; leaving %s enabled", omarchy.ID, omarchy.LegacyID)
		}
	}
	if err := s.exec(ctx, path, "", []string{"plugin", "disable", omarchy.LegacyID}, s.Out, s.Err); err != nil {
		return fmt.Errorf("enabled %s but couldn't disable %s: %w", omarchy.ID, omarchy.LegacyID, err)
	}
	if state := list().State(omarchy.LegacyID); state != omarchy.Disabled && state != omarchy.Missing {
		return fmt.Errorf("enabled %s but could not confirm %s is disabled", omarchy.ID, omarchy.LegacyID)
	}
	return nil
}
