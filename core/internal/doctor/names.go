package doctor

import (
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
)

// checkNames is about what still has Beam's old name: each thing works for now, and is said with
// what to change. Nothing is said of what has the new name. (checkOldUnits has the systemd units.)
func checkNames(r *Report, used naming.Used) {
	const group = "old names"
	if used.Command {
		r.add(group, Warn, "it was run as beam", "beam is now rimokon", "run rimokon")
	}
	for _, said := range config.OldFolders() {
		r.add(group, Warn, said[0], "", said[1])
	}
	var old, now []string
	for _, name := range used.Variables {
		if config.IsUsersVariable(name) {
			old, now = append(old, name), append(now, naming.NewVariable(name))
		}
	}
	if len(old) > 0 {
		r.add(group, Warn, "variables", strings.Join(old, ", ")+": set by the old name", "set "+strings.Join(now, ", "))
	}
}
