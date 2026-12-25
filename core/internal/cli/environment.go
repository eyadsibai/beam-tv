package cli

import (
	"os"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
)

// export sets what the bash beam exports to the programs it runs: every setting in the
// learned file and then the config (set -a), the speaker picked, and the TV picked.
func (b *beam) export(tv *config.Dict) error {
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		return err
	}
	b.exportSnapshot(snapshot.Environment, tv)
	return nil
}

func (b *beam) exportSnapshot(environment *config.Dict, tv *config.Dict) {
	exportEnvironment(environment)
	b.exportSelection(tv)
}

func exportEnvironment(environment *config.Dict) {
	for _, key := range environment.Keys() {
		if key == "BEAM_NO_DISCOVERY" && os.Getenv(key) != "" && os.Getenv(key) != "0" {
			continue
		}
		os.Setenv(key, environment.Value(key))
	}
}

// exportFor is exportSnapshot, for what r is for.
func (b *beam) exportFor(r *request) { b.exportSnapshot(r.snapshot.Environment, r.tv) }

func (b *beam) exportSelection(tv *config.Dict) {
	// The selected driver's helpers and child processes receive the same
	// exact target. Do not change the owner's discovery switch.
	os.Unsetenv(route.Selected)
	os.Unsetenv(route.Local)
	if tv != nil {
		switch tv.Value("remote") {
		case "1":
			os.Setenv(route.Selected, tv.Value("host"))
		case "0":
			os.Setenv(route.Local, tv.Value("host"))
		}
	}
	if b.wantSp != "" {
		os.Setenv("BEAM_SPEAKER", b.wantSp)
		os.Setenv("BEAM_SONOS", b.wantSp)
	}
	if tv == nil {
		tv = config.NewDict()
	}
	os.Setenv("BEAM_TV", tv.Value("name"))
	os.Setenv("BEAM_TV_KIND", tv.Value("kind"))
	os.Setenv("BEAM_TV_HOST", tv.Value("host"))
}
