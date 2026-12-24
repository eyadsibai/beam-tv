package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/mpris"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

var runMpris = mpris.Run

// beam mpris: the media keys (internal/mpris), for the TV beam means (-t, BEAM_TV) and the
// speaker linked to it. It runs beam and the sibling caster executable.
func (b *beam) mpris(args []string) int {
	b.logAs = "beam"
	if goruntime.GOOS != "linux" {
		fmt.Fprintln(b.stderr, naming.Command()+": rimokon mpris needs Linux (MPRIS is a D-Bus interface)")
		b.logErr = "rimokon mpris needs Linux (MPRIS is a D-Bus interface)"
		return 1
	}
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(b.stdout, mpris.Help)
		return 0
	}
	// Settings that aren't plain values: said, as by every command (never run as shell)
	var notPlain config.NotPlain
	snapshot, err := config.ReadDispatchSettings()
	if err != nil {
		if errors.As(err, &notPlain) {
			fmt.Fprintln(b.stderr, naming.Command()+" mpris: "+err.Error())
			b.logErr = notPlain.ForLog()
			return 2
		}
		return b.failed(err)
	}
	// What beam runs for the TV is told which: a -t given to beam goes on to it
	if b.wantTV != "" {
		os.Setenv("BEAM_TV", b.wantTV)
	}
	if b.wantSp != "" {
		os.Setenv("BEAM_SPEAKER", b.wantSp)
		os.Setenv("BEAM_SONOS", b.wantSp)
	}
	kind, speaker := config.DefaultKind, false // lg with no TV set up, as tvcommon.tv_brand
	s := snapshot.Values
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
	beam := b.beamNow()
	if st, err := os.Stat(beam); beam == "" || err != nil || st.IsDir() {
		beam = lookPath("beam")
	}
	cast := filepath.Join(filepath.Dir(beam), "cast")
	if st, err := os.Stat(cast); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		cast = lookPath("cast")
	}
	about := device.About(kind)
	return runMpris(args, mpris.Options{Stdout: b.stdout, Stderr: b.stderr, Beam: beam, Cast: cast, Speaker: speaker,
		Remote: about.Remote, Asked: about.Remote && !about.NoNetwork})
}

// lookPath is name's path on the PATH, else name.
func lookPath(name string) string {
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	return name
}
