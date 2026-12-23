package installer

import (
	"bytes"
	"context"
	"os"

	"github.com/eyadsibai/rimokon/core/internal/shared/omarchy"
)

const oldPluginRel = pluginsRoot + "/" + omarchy.LegacyID
const newPluginRel = pluginsRoot + "/" + omarchy.ID

// During the bridge, a former installation stays on disk, even if installation
// of the replacement failed. It is removed only by an explicit uninstall.
func (s *session) migratePlugin(ctx context.Context) error {
	if _, err := os.Stat(s.home(oldPluginRel)); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if !s.pluginOwned(s.home(newPluginRel)) {
		return nil
	}
	if _, err := s.Commands.LookPath("omarchy"); err != nil {
		return nil
	}
	run := func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		path, err := s.Commands.LookPath(tool)
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		err = s.exec(ctx, path, "", args, &out, &out)
		return out.Bytes(), err
	}
	_, err := omarchy.Migrate(ctx, s.Home, run)
	return err
}
