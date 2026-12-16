package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"

	"github.com/eyadsibai/beam-tv/core/internal/mpris"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// beam mpris: the media keys (internal/mpris), for the TV beam means (-t, BEAM_TV) and the
// speaker linked to it. It needs neither BEAM_NO_CORE unset nor a TV of Go's kind: it's the
// Go beam's alone. It runs the bash beam beside it, and cast beside that, as mpris.py did.
func (b *beam) mpris(args []string) int {
	b.logAs = "beam"
	if goruntime.GOOS != "linux" {
		fmt.Fprintln(b.stderr, "beam: beam mpris needs Linux (MPRIS is a D-Bus interface)")
		b.logErr = "beam mpris needs Linux (MPRIS is a D-Bus interface)"
		return 1
	}
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(b.stdout, mpris.Help)
		return 0
	}
	// The bash beam has sourced the config before it runs this, so its variables are in the
	// environment, as they are for the beam tv this runs. Without it, a config with $ or a
	// backtick can mean another TV or speaker here than there: no guess at it
	if b.script == "" && expands() {
		const why = "the config uses $ or a backtick, which only the shell reads: run it as beam mpris"
		fmt.Fprintln(b.stderr, "beam mpris: "+why)
		b.logErr = why
		return 1
	}
	// What beam runs for the TV is told which: a -t given to beam-core itself goes on to it
	if b.wantTV != "" {
		os.Setenv("BEAM_TV", b.wantTV)
	}
	if b.wantSp != "" {
		os.Setenv("BEAM_SPEAKER", b.wantSp)
		os.Setenv("BEAM_SONOS", b.wantSp)
	}
	kind, speaker := "lg", false // lg with no TV set up, as tvcommon.tv_brand
	// A setting is the config's, else the environment's: through beam, config wins
	setting := os.Getenv
	if s, err := config.Settings(); err == nil {
		setting = func(key string) string {
			if s.Has(key) {
				return s.Value(key)
			}
			return os.Getenv(key)
		}
		tv, err := config.ResolveTV(b.wantTV, s)
		if err == nil && tv != nil && tv.Value("kind") != "" {
			kind = tv.Value("kind")
		}
		if err == nil {
			wantSp := b.wantSp
			if wantSp == "" {
				wantSp = s.Value("BEAM_SPEAKER")
			}
			if wantSp == "" {
				wantSp = s.Value("BEAM_SONOS")
			}
			spk, err := config.ResolveSpeaker(wantSp, tv, s, false)
			speaker = err == nil && spk != nil && spk.Value("host") != ""
		}
	}
	if k, ok := map[string]string{"lgtv": "lg", "samsungtv": "samsung", "other": "dlna"}[kind]; ok {
		kind = k
	}
	beam := b.bashBeam()
	if st, err := os.Stat(beam); beam == "" || err != nil || st.IsDir() {
		beam = lookPath("beam")
	}
	cast := filepath.Join(filepath.Dir(beam), "cast")
	if st, err := os.Stat(cast); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		cast = lookPath("cast")
	}
	calls := mpris.Calls{Off: mpris.CallOff(setting("BEAM_CALL_PAUSE")),
		Apps: mpris.CallWords(setting("BEAM_CALL_APPS")), Ignore: mpris.CallWords(setting("BEAM_CALL_IGNORE"))}
	return mpris.Run(args, mpris.Options{Stdout: b.stdout, Stderr: b.stderr, Beam: beam, Cast: cast, Kind: kind,
		Speaker: speaker, Calls: calls})
}

// lookPath is name's path on the PATH, else name.
func lookPath(name string) string {
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return name
}
